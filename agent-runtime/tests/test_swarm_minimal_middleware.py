"""Targeted tests for the minimal Swarm group-chat middleware architecture."""

import asyncio
import json
import time

import httpx
import pytest
from test_runtime import ConversationModel
from test_swarm_collaboration import advance

from roami_agent.app import Runtime
from roami_agent.server.configuration import Settings
from roami_agent.server.http import create_app
from roami_agent.server.swarm_socket_auth import (
    CONNECTION_ID,
    MEMBER_CREDENTIAL_HEADER,
    PEER_PID,
    SwarmSocketAuth,
)
from roami_agent.storage.database import row
from roami_agent.storage.swarm_mentions import extract_mentions


@pytest.fixture
async def minimal_swarm(store):
    runtime = Runtime(store, ConversationModel(), settings=Settings())
    created = await runtime.swarms.create(
        "alice",
        {
            "name": "Minimal IM",
            "goal": "Coordinate quickly in group chat",
            "commandKey": "create-minimal",
        },
    )
    try:
        yield runtime, created
    finally:
        await runtime.close()


async def register_member(
    runtime,
    sid,
    name,
    *,
    executor="codex",
    model=None,
    duty="Ship tasks cleanly",
    key=None,
):
    snap = await runtime.swarms.snapshot("alice", sid)
    spec = {
        "commandKey": key or f"reg-{name}",
        "expectedRevision": snap["revision"],
        "members": [
            {
                "name": name,
                "executor": executor,
                "duty": duty,
                **({"model": model} if model is not None else {}),
            }
        ],
    }
    res = await runtime.swarms.register_members("alice", sid, spec)
    return res["members"][0]


async def test_unassigned_member_wakes_immediately_on_group_mention_and_private_chat(
    minimal_swarm, store
):
    runtime, created = minimal_swarm
    sid = created["id"]
    backend = await register_member(
        runtime,
        sid,
        "backend",
        executor="codex",
        model="gpt-5.4",
        duty="Own backend API",
        key="reg-backend",
    )
    reviewer = await register_member(
        runtime,
        sid,
        "reviewer",
        executor="claude",
        model="claude-sonnet-4-6",
        duty="Review PRs",
        key="reg-reviewer",
    )

    # 1. Group @mention wakes brand-new member without pre-existing work_id / task_revision
    group_res = await runtime.swarms.send(
        "alice",
        sid,
        {"commandKey": "mention-new", "text": "请帮忙核对 @backend 的接口契约"},
    )
    assert group_res["kind"] == "assigned"
    assert group_res["memberId"] == backend["id"]
    assert group_res["workId"]
    work_row = await store.call(
        lambda db: row(db, "SELECT * FROM swarm_work_items WHERE id=?", (group_res["workId"],))
    )
    assert work_row["executor"] == "codex"
    assert work_row["model"] == "gpt-5.4"
    assert "Own backend API" in work_row["goal"]
    inbox_items = (await runtime.swarms.inbox("alice", sid, {"memberId": backend["id"]}))["items"]
    assert len(inbox_items) == 1 and "@backend" in inbox_items[0]["text"]
    queued_advance = await store.call(
        lambda db: row(
            db,
            "SELECT id FROM jobs WHERE kind='swarm.advance' AND aggregate_id=? AND state='queued'",
            (sid,),
        )
    )
    assert queued_advance is not None

    # 2. Private chat (audience="member") wakes brand-new member without work_id / task_revision
    private_res = await runtime.swarms.send(
        "alice",
        sid,
        {
            "commandKey": "private-new",
            "audience": "member",
            "recipientMemberId": reviewer["id"],
            "text": "私聊同步一下评审重点",
        },
    )
    assert private_res["kind"] == "assigned"
    assert private_res["memberId"] == reviewer["id"]
    # Private message stays isolated from public group posts and public group inbox
    public_posts = (await runtime.swarms.posts("alice", sid))["posts"]
    assert all("私聊同步一下评审重点" not in post["text"] for post in public_posts)
    assert (await runtime.swarms.inbox("alice", sid, {"memberId": reviewer["id"]}))["items"] == []
    private_history = (await runtime.swarms.member_messages("alice", sid, reviewer["id"]))["items"]
    assert any(item["text"] == "私聊同步一下评审重点" for item in private_history)


async def test_mid_sentence_multi_mention_and_main_fallback_routing(minimal_swarm, store):
    runtime, created = minimal_swarm
    sid = created["id"]
    fe = await register_member(runtime, sid, "frontend", executor="codex", duty="Frontend UI")
    be = await register_member(runtime, sid, "backend", executor="claude", duty="Backend API")
    snap = await runtime.swarms.snapshot("alice", sid)

    # Pure extraction checks: mid-sentence, multi-mention, email immunity, CJK boundaries
    parsed = extract_mentions("请 @frontend 和 @backend 一起确认接口，联系 ops@backend.io", snap)
    assert parsed["main"] is False
    assert [target["member"]["id"] for target in parsed["targets"]] == [fe["id"], be["id"]]

    email_only = extract_mentions("有事请发邮件到 ops@backend.io 处理", snap)
    assert email_only == {"main": False, "targets": []}

    # Multi-mention in one group post wakes ALL mentioned members and puts the post in each inbox
    multi_res = await runtime.swarms.send(
        "alice",
        sid,
        {"commandKey": "multi-1", "text": "麻烦 @frontend 和 @backend 一起对账"},
    )
    assert multi_res["kind"] == "multicast"
    assert [r["memberId"] for r in multi_res["recipients"]] == [fe["id"], be["id"]]
    assert all(r["action"] == "assigned" for r in multi_res["recipients"])
    fe_inbox = (await runtime.swarms.inbox("alice", sid, {"memberId": fe["id"]}))["items"]
    be_inbox = (await runtime.swarms.inbox("alice", sid, {"memberId": be["id"]}))["items"]
    assert len(fe_inbox) == 1 and len(be_inbox) == 1
    assert fe_inbox[0]["postId"] == be_inbox[0]["postId"] == multi_res["postId"]

    # Unmentioned group message routes to Main by default
    main_res = await runtime.swarms.send(
        "alice",
        sid,
        {"commandKey": "to-main", "text": "整体进度目前怎么样？"},
    )
    assert main_res["kind"] == "message"
    assert main_res["turnId"]


async def test_post_messages_fast_async_and_incremental_sse_push(minimal_swarm):
    runtime, created = minimal_swarm
    sid = created["id"]
    await register_member(runtime, sid, "ops", executor="codex", duty="Ops duties")
    app = create_app(runtime, manage_lifecycle=False, socket_auth=SwarmSocketAuth(parent_pid=100))

    async def as_host(scope, receive, send):
        scope[PEER_PID] = 100
        scope[CONNECTION_ID] = "host-conn-1"
        await app(scope, receive, send)

    initial_snap = await runtime.swarms.snapshot("alice", sid)
    sse_started = asyncio.Event()
    sse_disconnect = asyncio.Event()
    chunks = asyncio.Queue()

    async def sse_receive():
        await sse_disconnect.wait()
        return {"type": "http.disconnect"}

    async def sse_send(message):
        if message["type"] == "http.response.start":
            assert message["status"] == 200
            sse_started.set()
        elif message["type"] == "http.response.body":
            body = message.get("body") or b""
            if body:
                await chunks.put(body.decode("utf-8"))

    sse_scope = {
        "type": "http",
        "asgi": {"version": "3.0"},
        "http_version": "1.1",
        "method": "GET",
        "scheme": "http",
        "path": f"/v1/swarms/{sid}/events",
        "raw_path": f"/v1/swarms/{sid}/events".encode(),
        "query_string": f"format=delta&after={initial_snap['sequence']}".encode(),
        "headers": [(b"x-roami-owner", b"alice")],
        "client": ("127.0.0.1", 0),
        "server": ("test", 80),
    }
    sse_task = asyncio.create_task(as_host(sse_scope, sse_receive, sse_send))
    try:
        await asyncio.wait_for(sse_started.wait(), timeout=3)
        await asyncio.sleep(0.05)

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=as_host),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            start = time.monotonic()
            resp = await client.post(
                f"/v1/swarms/{sid}/messages",
                json={"commandKey": "fast-msg", "text": "请 @ops 看一下日志"},
            )
            elapsed_ms = (time.monotonic() - start) * 1000
            assert resp.status_code == 200
            assert elapsed_ms < 500

        # Lightweight incremental `event: swarm.message` arrives immediately without 250ms snapshot debounce
        got_payload = None
        buf = ""
        deadline = time.monotonic() + 3.0
        while time.monotonic() < deadline and got_payload is None:
            chunk = await asyncio.wait_for(
                chunks.get(), timeout=max(0.1, deadline - time.monotonic())
            )
            buf += chunk
            while "\n\n" in buf:
                block, buf = buf.split("\n\n", 1)
                for line in block.splitlines():
                    if line.startswith("data: "):
                        parsed = json.loads(line.removeprefix("data: "))
                        if parsed.get("kind") == "swarm.message":
                            got_payload = parsed
                            break
                if got_payload is not None:
                    break

        assert got_payload is not None
        assert got_payload["kind"] == "swarm.message"
        msg = got_payload["payload"]
        assert msg["swarmId"] == sid
        assert msg["sequence"] > initial_snap["sequence"]
        assert msg["post"]["text"] == "请 @ops 看一下日志"
        assert msg["post"]["author"] == "human"
    finally:
        sse_disconnect.set()
        sse_task.cancel()
        with pytest.raises((asyncio.CancelledError, Exception)):
            await sse_task


async def test_chat_state_four_states_and_auto_wake_paused_snapshot(minimal_swarm, store):
    runtime, created = minimal_swarm
    sid = created["id"]
    m_idle = await register_member(runtime, sid, "alpha", executor="codex", duty="Alpha work")
    m_work = await register_member(runtime, sid, "beta", executor="codex", duty="Beta work")
    m_off = await register_member(runtime, sid, "gamma", executor="codex", duty="Gamma work")
    m_ret = await register_member(runtime, sid, "delta", executor="codex", duty="Delta work")

    # Assign work & advance beta to create an active task
    await runtime.swarms.send("alice", sid, {"commandKey": "wake-beta", "text": "@beta start now"})
    await advance(runtime.swarms, created, key="adv-beta")
    beta_work = await store.call(
        lambda db: row(
            db,
            "SELECT id,task_id FROM swarm_work_items WHERE swarm_id=? AND member_name='beta'",
            (sid,),
        )
    )
    await store.call(
        lambda db: db.execute(
            "UPDATE tasks SET state='running' WHERE id=?", (beta_work["task_id"],)
        ),
        write=True,
    )

    # Mark gamma as dispatch failed -> offline
    await runtime.swarms.send(
        "alice", sid, {"commandKey": "wake-gamma", "text": "@gamma check offline"}
    )
    await store.call(
        lambda db: db.execute(
            "UPDATE swarm_work_items SET dispatch_error='CLI_UNAVAILABLE' WHERE swarm_id=? AND member_name='gamma'",
            (sid,),
        ),
        write=True,
    )

    # Retire delta
    snap = await runtime.swarms.snapshot("alice", sid)
    await runtime.swarms.change_members(
        "alice",
        sid,
        {
            "commandKey": "retire-delta",
            "expectedRevision": snap["revision"],
            "action": "retire",
            "memberIds": [m_ret["id"]],
            "removeFromDelegation": True,
        },
    )

    snap = await runtime.swarms.snapshot("alice", sid)
    assert snap["autoWakePaused"] is False
    by_id = {m["id"]: m for m in snap["members"] + snap["retiredMembers"]}
    assert by_id[m_idle["id"]]["chatState"] == "idle"
    assert by_id[m_work["id"]]["chatState"] == "working"
    assert by_id[m_off["id"]]["chatState"] == "offline"
    assert by_id[m_ret["id"]]["chatState"] == "retired"

    # Pause team -> autoWakePaused becomes True
    await runtime.swarms.control(
        "alice",
        sid,
        {"commandKey": "pause-team", "expectedRevision": snap["revision"], "action": "pause"},
    )
    paused_snap = await runtime.swarms.snapshot("alice", sid)
    assert paused_snap["autoWakePaused"] is True
    assert paused_snap["paused"] is True


async def test_hot_model_and_cross_engine_switch_preserves_history_without_pausing(
    minimal_swarm, store
):
    runtime, created = minimal_swarm
    sid = created["id"]
    coder = await register_member(
        runtime, sid, "coder", executor="codex", model="gpt-5.4", duty="Write code"
    )
    # Send group + private messages and create initial task
    await runtime.swarms.send(
        "alice", sid, {"commandKey": "g1", "text": "@coder initial group task"}
    )
    await advance(runtime.swarms, created, key="adv-coder-1")
    first_work = await store.call(
        lambda db: row(
            db,
            "SELECT id,task_id FROM swarm_work_items WHERE swarm_id=? AND member_name='coder'",
            (sid,),
        )
    )
    assert first_work["task_id"]

    # Simulate a settled CLI session attempt so hot-switching exercises real session closure
    def settle_coder_attempt(db):
        db.execute("UPDATE tasks SET state='succeeded' WHERE id=?", (first_work["task_id"],))
        existing = row(
            db,
            "SELECT id FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
            (first_work["task_id"],),
        )
        result_json = json.dumps({"state": "succeeded", "inputStopped": True, "outcomeKnown": True})
        if existing:
            db.execute(
                "UPDATE task_attempts SET executor_kind='cli',state='succeeded',session_id='sess-coder',"
                "launch_id='launch-coder',finished_ms=10,result_json=? WHERE id=?",
                (result_json, existing["id"]),
            )
        else:
            db.execute(
                "INSERT INTO task_attempts(id,task_id,task_revision,attempt_no,executor_kind,state,"
                "session_id,launch_id,started_ms,finished_ms,result_json) "
                "VALUES('run-coder-1',?,1,1,'cli','succeeded','sess-coder','launch-coder',1,10,?)",
                (first_work["task_id"], result_json),
            )

    await store.call(settle_coder_attempt, write=True)
    await runtime.swarms.send(
        "alice",
        sid,
        {
            "commandKey": "p1",
            "audience": "member",
            "recipientMemberId": coder["id"],
            "text": "private note before switch",
        },
    )
    # Mark the queued steer turn completed before hot-switching model/engine
    await store.call(
        lambda db: db.execute(
            "UPDATE jobs SET state='done' WHERE aggregate_id=? AND state='queued'",
            (first_work["task_id"],),
        ),
        write=True,
    )

    # 1. Same-engine hot model switch without pausing the team
    snap = await runtime.swarms.snapshot("alice", sid)
    assert snap["paused"] is False
    updated_model = await runtime.swarms.update_member(
        "alice",
        sid,
        coder["id"],
        {"commandKey": "hot-model", "expectedRevision": snap["revision"], "model": "gpt-5.4-mini"},
    )
    assert updated_model["member"]["model"] == "gpt-5.4-mini"

    # 2. Cross-engine switch without pausing: schedules old session close & preserves all history
    snap = await runtime.swarms.snapshot("alice", sid)
    updated_engine = await runtime.swarms.update_member(
        "alice",
        sid,
        coder["id"],
        {
            "commandKey": "hot-engine",
            "expectedRevision": snap["revision"],
            "executor": "claude",
            "model": "claude-sonnet-4-6",
        },
    )
    assert updated_engine["member"]["executor"] == "claude"
    assert updated_engine["member"]["model"] == "claude-sonnet-4-6"
    close_job = await store.call(
        lambda db: row(
            db,
            "SELECT * FROM jobs WHERE kind='task.close_session' AND aggregate_id=?",
            (first_work["task_id"],),
        )
    )
    assert close_job is not None
    # Both group posts and private history survive the cross-engine switch
    group_posts = (await runtime.swarms.posts("alice", sid))["posts"]
    assert any("@coder initial group task" in post["text"] for post in group_posts)
    private_msgs = (await runtime.swarms.member_messages("alice", sid, coder["id"]))["items"]
    assert any(item["text"] == "private note before switch" for item in private_msgs)


async def test_one_click_remove_works_for_unassigned_idle_and_running_members(minimal_swarm, store):
    runtime, created = minimal_swarm
    sid = created["id"]
    m_unassigned = await register_member(runtime, sid, "idle0", executor="codex", duty="Unassigned")
    m_running = await register_member(runtime, sid, "busy1", executor="codex", duty="Active worker")

    await runtime.swarms.send("alice", sid, {"commandKey": "wake-busy", "text": "@busy1 run now"})
    await advance(runtime.swarms, created, key="adv-busy")
    busy_work = await store.call(
        lambda db: row(
            db,
            "SELECT id,task_id FROM swarm_work_items WHERE swarm_id=? AND member_name='busy1'",
            (sid,),
        )
    )

    def attach_running_session(db):
        db.execute("UPDATE tasks SET state='running' WHERE id=?", (busy_work["task_id"],))
        existing = row(
            db,
            "SELECT id FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
            (busy_work["task_id"],),
        )
        if existing:
            db.execute(
                "UPDATE task_attempts SET executor_kind='cli',state='running',session_id='sess-busy1',"
                "launch_id='launch-busy1' WHERE id=?",
                (existing["id"],),
            )
        else:
            db.execute(
                "INSERT INTO task_attempts(id,task_id,task_revision,attempt_no,executor_kind,state,"
                "session_id,launch_id,started_ms) "
                "VALUES('run-busy1-1',?,1,1,'cli','running','sess-busy1','launch-busy1',1)",
                (busy_work["task_id"],),
            )

    await store.call(attach_running_session, write=True)

    # One-click retire + removeFromDelegation works even while busy1 is running and idle0 has no work
    snap = await runtime.swarms.snapshot("alice", sid)
    result = await runtime.swarms.change_members(
        "alice",
        sid,
        {
            "commandKey": "remove-both",
            "expectedRevision": snap["revision"],
            "action": "retire",
            "memberIds": [m_unassigned["id"], m_running["id"]],
            "removeFromDelegation": True,
        },
    )
    assert {m["id"] for m in result["members"]} == {m_unassigned["id"], m_running["id"]}
    # Active task is cancelled AND dedicated session closure is scheduled (no zombie session)
    task_row = await store.call(
        lambda db: row(db, "SELECT state FROM tasks WHERE id=?", (busy_work["task_id"],))
    )
    assert task_row["state"] in {"cancelling", "cancelled"}
    closure = await store.call(
        lambda db: row(
            db,
            "SELECT * FROM jobs WHERE kind='task.close_session' AND aggregate_id=?",
            (busy_work["task_id"],),
        )
    )
    assert closure is not None
    after = await runtime.swarms.snapshot("alice", sid)
    assert after["members"] == []
    assert {m["id"] for m in after["retiredMembers"]} == {m_unassigned["id"], m_running["id"]}
    assert all(m["chatState"] == "retired" for m in after["retiredMembers"])


async def test_member_post_mentions_wake_teammate_and_member_session_self_discovery(
    minimal_swarm, store, monkeypatch
):
    runtime, created = minimal_swarm
    sid = created["id"]
    m_writer = await register_member(runtime, sid, "writer", executor="codex", duty="Write docs")
    m_editor = await register_member(runtime, sid, "editor", executor="claude", duty="Edit docs")

    # Give writer an active CLI run
    await runtime.swarms.send("alice", sid, {"commandKey": "wake-w", "text": "@writer draft it"})
    await advance(runtime.swarms, created, key="adv-w")
    w_work = await store.call(
        lambda db: row(
            db,
            "SELECT id,task_id FROM swarm_work_items WHERE swarm_id=? AND member_name='writer'",
            (sid,),
        )
    )
    attempt = await store.call(
        lambda db: row(
            db,
            "SELECT id,task_revision FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
            (w_work["task_id"],),
        )
    )
    run_id = attempt["id"] if attempt else "run-writer-1"
    if not attempt:
        await store.call(
            lambda db: db.execute(
                "INSERT INTO task_attempts(id,task_id,task_revision,attempt_no,executor_kind,state,"
                "session_id,launch_id,started_ms) "
                "VALUES(?,?,1,1,'cli','running','sess-writer','launch-writer',1)",
                (run_id, w_work["task_id"]),
            ),
            write=True,
        )
    else:
        await store.call(
            lambda db: db.execute(
                "UPDATE task_attempts SET executor_kind='cli',state='running',"
                "session_id='sess-writer',launch_id='launch-writer',finished_ms=NULL WHERE id=?",
                (run_id,),
            ),
            write=True,
        )
    await store.call(
        lambda db: db.execute(
            "UPDATE tasks SET state='running',target_json=? WHERE id=?",
            (
                json.dumps({"kind": "session", "sessionId": "sess-writer", "paneId": "p-writer"}),
                w_work["task_id"],
            ),
        ),
        write=True,
    )

    # 1. Writer mentions unassigned @editor -> editor is automatically assigned & receives inbox item
    binding = {
        "taskId": w_work["task_id"],
        "runId": run_id,
        "taskRevision": 1,
    }
    posted = await runtime.swarms.post(
        "alice",
        sid,
        {"commandKey": "writer-mention", "text": "草稿已完成，请 @editor 润色一下"},
        binding=binding,
    )
    all_posts = (await runtime.swarms.posts("alice", sid))["posts"]
    assert any(p["id"] == posted["id"] and p["author"] == "writer" for p in all_posts)
    editor_inbox = (await runtime.swarms.inbox("alice", sid, {"memberId": m_editor["id"]}))["items"]
    assert len(editor_inbox) == 1 and editor_inbox[0]["postId"] == posted["id"]
    editor_work = await store.call(
        lambda db: row(
            db,
            "SELECT id FROM swarm_work_items WHERE swarm_id=? AND member_name='editor'",
            (sid,),
        )
    )
    assert editor_work is not None

    # 2. Local Unix-socket POST /v1/swarms/member-session auto-identifies the CLI member
    from roami_agent.server import swarm_socket_auth

    async def fake_execute(*_args, **_kwargs):
        return {"exitCode": 0, "stdout": "", "stderr": ""}

    monkeypatch.setattr(swarm_socket_auth, "execute", fake_execute)

    app = create_app(runtime, manage_lifecycle=False)

    async def inject_peer(scope, receive, send):
        scope[PEER_PID] = 4242
        scope[CONNECTION_ID] = "conn-writer-test"
        await app(scope, receive, send)

    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=inject_peer),
        base_url="http://test",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        res = await client.post(
            "/v1/swarms/member-session",
            json={"pane": "p-writer", "sessionId": "sess-writer"},
        )
        assert res.status_code == 200
        session = res.json()["data"]
        assert session["swarmId"] == sid
        assert session["memberId"] == m_writer["id"]
        assert session["taskId"] == w_work["task_id"]
        assert session["runId"] == run_id
        assert session["credential"]

        # Signed credential works immediately on /member-inbox without human login
        inbox_res = await client.post(
            f"/v1/swarms/{sid}/member-inbox",
            headers={MEMBER_CREDENTIAL_HEADER: session["credential"]},
            json={
                "taskId": session["taskId"],
                "runId": session["runId"],
                "taskRevision": session["taskRevision"],
            },
        )
        assert inbox_res.status_code == 200
        assert inbox_res.json()["data"]["memberId"] == m_writer["id"]


def test_mention_all_targets_main_and_all_active_members():
    from roami_agent.storage.swarm_mentions import resolve_targets

    info = {
        "members": [
            {
                "id": "m1",
                "name": "运营",
                "workId": "w1",
                "retiredAtMs": None,
                "intakePaused": False,
            },
            {
                "id": "m2",
                "name": "数据分析",
                "workId": None,
                "retiredAtMs": None,
                "intakePaused": False,
            },
            {
                "id": "m3",
                "name": "暂停成员",
                "workId": None,
                "retiredAtMs": None,
                "intakePaused": True,
            },
        ],
        "retiredMembers": [
            {
                "id": "m4",
                "name": "旧成员",
                "workId": None,
                "retiredAtMs": 123456,
                "intakePaused": False,
            },
        ],
        "work": [
            {"id": "w1", "memberId": "m1", "member_name": "运营", "task_id": "t1", "revision": 2}
        ],
    }
    for text in ("@所有人 大家都在干啥", "请 @all 同步一下进展"):
        plan = resolve_targets({"text": text}, info)
        assert plan["mode"] == "members"
        assert plan["includeMain"] is True
        assert {entry["member"]["id"] for entry in plan["targets"]} == {"m1", "m2"}


@pytest.mark.asyncio
async def test_native_main_user_turn_bounds_session_not_idle_retries():
    from roami_agent.coordinator.native_main import NativeMain
    from roami_agent.protocol.errors import DomainError

    calls = 0

    async def fake_command(*args, **kwargs):
        nonlocal calls
        calls += 1
        raise DomainError("SESSION_NOT_IDLE", 409)

    async def no_sleep(_seconds):
        return None

    binding = {
        "owner_id": "alice",
        "conversation_id": "c1",
        "executor": "claude",
        "model": "test-model",
        "provider_id": "p1",
        "session_id": "exec-1",
        "launch_key": "k1",
        "binding": {},
    }
    turn = {"id": "t1", "owner_id": "alice", "conversation_id": "c1", "trigger_kind": "user"}
    model = NativeMain(binding, turn, fake_command, sleep=no_sleep)
    with pytest.raises(DomainError) as exc_info:
        async for _ in model.stream([{"role": "user", "content": "hi"}], []):
            pass
    assert exc_info.value.code == "SESSION_NOT_IDLE"
    assert calls == 8


async def test_member_private_dm_and_group_main_mention(minimal_swarm, store):
    from roami_agent.protocol.errors import DomainError

    runtime, created = minimal_swarm
    sid = created["id"]
    m_writer = await register_member(runtime, sid, "writer", executor="codex", duty="Write copy")
    m_editor = await register_member(runtime, sid, "editor", executor="claude", duty="Review copy")

    # Give writer an active run binding
    await runtime.swarms.send("alice", sid, {"commandKey": "wake-w-dm", "text": "@writer start"})
    await advance(runtime.swarms, created, key="adv-w-dm")
    w_work = await store.call(
        lambda db: row(
            db,
            "SELECT id,task_id FROM swarm_work_items WHERE swarm_id=? AND member_name='writer'",
            (sid,),
        )
    )
    attempt = await store.call(
        lambda db: row(
            db,
            "SELECT id FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
            (w_work["task_id"],),
        )
    )
    run_id = attempt["id"] if attempt else "run-writer-dm"
    if not attempt:
        await store.call(
            lambda db: db.execute(
                "INSERT INTO task_attempts(id,task_id,task_revision,attempt_no,executor_kind,state,"
                "session_id,launch_id,started_ms) VALUES(?,?,1,1,'cli','running','sess-w','launch-w',1)",
                (run_id, w_work["task_id"]),
            ),
            write=True,
        )
    binding = {"taskId": w_work["task_id"], "runId": run_id, "taskRevision": 1}

    # 1. Self-DM is rejected
    with pytest.raises(DomainError, match="INVALID_SWARM_MESSAGE"):
        await runtime.swarms.post(
            "alice",
            sid,
            {
                "commandKey": "dm-self",
                "audience": "member",
                "recipient": "writer",
                "text": "talking to myself",
            },
            binding=binding,
        )

    # 2. Writer sends private DM to unassigned editor -> hidden from group, enters editor inbox, wakes editor
    dm = await runtime.swarms.post(
        "alice",
        sid,
        {
            "commandKey": "dm-editor-1",
            "audience": "member",
            "recipient": "editor",
            "text": "私下先对齐一下标题风格",
        },
        binding=binding,
    )
    assert dm["audience"] == "member"
    assert dm["recipientMemberId"] == m_editor["id"]
    assert dm["recipientName"] == "editor"

    public_posts = (await runtime.swarms.posts("alice", sid))["posts"]
    assert all(p["id"] != dm["id"] for p in public_posts)

    editor_inbox = (await runtime.swarms.inbox("alice", sid, {"memberId": m_editor["id"]}))["items"]
    assert len(editor_inbox) == 1
    assert editor_inbox[0]["postId"] == dm["id"]
    assert editor_inbox[0]["audience"] == "member"
    assert editor_inbox[0]["author"] == "writer"

    # Editor was automatically assigned work so it wakes up
    editor_work = await store.call(
        lambda db: row(
            db,
            "SELECT id FROM swarm_work_items WHERE swarm_id=? AND member_name='editor'",
            (sid,),
        )
    )
    assert editor_work is not None

    # Human can transparently inspect the DM from either sender or recipient member history
    for member_id in (m_writer["id"], m_editor["id"]):
        history = (await runtime.swarms.member_messages("alice", sid, member_id))["items"]
        matched = [item for item in history if item["id"] == dm["id"]]
        assert len(matched) == 1
        assert matched[0]["author"] == "writer"
        assert matched[0]["authorKind"] == "member"
        assert matched[0]["authorMemberId"] == m_writer["id"]
        assert matched[0]["recipientMemberId"] == m_editor["id"]
        assert matched[0]["recipientName"] == "editor"

    # 3. Writer sends private DM to Main -> hidden from group, enters Main inbox & wakes Main
    dm_main = await runtime.swarms.post(
        "alice",
        sid,
        {
            "commandKey": "dm-main-1",
            "audience": "member",
            "recipient": "main",
            "text": "私信汇报：发现一个排期风险",
        },
        binding=binding,
    )
    assert dm_main["audience"] == "member"
    assert dm_main["recipientMemberId"] == "main"
    assert all(
        p["id"] != dm_main["id"] for p in (await runtime.swarms.posts("alice", sid))["posts"]
    )
    main_inbox = (await runtime.swarms.inbox("alice", sid, {}))["items"]
    assert any(
        item["postId"] == dm_main["id"] and item["audience"] == "member" for item in main_inbox
    )

    # 4. Writer mentions @main in public group chat -> visible in group & delivered to Main inbox
    pub_main = await runtime.swarms.post(
        "alice",
        sid,
        {"commandKey": "pub-mention-main", "text": "初稿好了，请 @main 确认方向"},
        binding=binding,
    )
    assert any(
        p["id"] == pub_main["id"] for p in (await runtime.swarms.posts("alice", sid))["posts"]
    )
    main_inbox_after = (await runtime.swarms.inbox("alice", sid, {}))["items"]
    assert any(
        item["postId"] == pub_main["id"] and item["audience"] == "group"
        for item in main_inbox_after
    )

    # 5. Snapshot exposes bounded recentDirectMessages for live 3D studio collaboration view
    snap = await runtime.swarms.snapshot("alice", sid)
    recent_dms = snap["recentDirectMessages"]
    assert any(
        item["id"] == dm["id"]
        and item["author"] == "writer"
        and item["recipientMemberId"] == m_editor["id"]
        and item["recipientName"] == "editor"
        for item in recent_dms
    )
    assert any(
        item["id"] == dm_main["id"]
        and item["author"] == "writer"
        and item["recipientMemberId"] == "main"
        and item["recipientName"] == "main"
        for item in recent_dms
    )


async def _setup_running_member(runtime, store, created, name, *, key):
    sid = created["id"]
    await runtime.swarms.send("alice", sid, {"commandKey": f"wake-{key}", "text": f"@{name} start"})
    await advance(runtime.swarms, created, key=f"adv-{key}")
    work = await store.call(
        lambda db: row(
            db,
            "SELECT id,task_id FROM swarm_work_items WHERE swarm_id=? AND member_name=?",
            (sid, name),
        )
    )
    attempt = await store.call(
        lambda db: row(
            db,
            "SELECT id,task_revision FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
            (work["task_id"],),
        )
    )
    run_id = attempt["id"]
    await store.call(
        lambda db: (
            db.execute("UPDATE tasks SET state='running' WHERE id=?", (work["task_id"],)),
            db.execute(
                "UPDATE task_attempts SET executor_kind='cli',state='running',"
                "session_id=?,launch_id=?,finished_ms=NULL WHERE id=?",
                (f"sess-{name}", f"launch-{name}", run_id),
            ),
        ),
        write=True,
    )
    return work["task_id"], run_id


async def test_member_round_completion_drains_unread_inbox_once_without_looping(
    minimal_swarm, store
):
    from roami_agent.storage.database import rows

    runtime, created = minimal_swarm
    sid = created["id"]
    await register_member(runtime, sid, "writer", executor="codex", duty="Write copy")
    m_editor = await register_member(runtime, sid, "editor", executor="claude", duty="Review copy")

    writer_task_id, writer_run_id = await _setup_running_member(
        runtime, store, created, "writer", key="w-drain"
    )
    editor_task_id, editor_run_id = await _setup_running_member(
        runtime, store, created, "editor", key="e-drain"
    )
    writer_binding = {"taskId": writer_task_id, "runId": writer_run_id, "taskRevision": 1}

    # 1. While editor is running, teammate @mentions and DMs editor -> queued in swarm_inbox without interrupting
    group_post = await runtime.swarms.post(
        "alice",
        sid,
        {"commandKey": "w-mention-e", "text": "初稿好了，请 @editor 检查格式"},
        binding=writer_binding,
    )
    dm_post = await runtime.swarms.post(
        "alice",
        sid,
        {
            "commandKey": "w-dm-e",
            "audience": "member",
            "recipient": "editor",
            "text": "私下再核对一下标题",
        },
        binding=writer_binding,
    )
    editor_task = await store.call(
        lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (editor_task_id,))
    )
    assert editor_task["state"] == "running"
    steers_before = await store.call(
        lambda db: rows(
            db, "SELECT * FROM jobs WHERE kind='task.steer' AND aggregate_id=?", (editor_task_id,)
        )
    )
    assert steers_before == []
    unread_before = await store.call(
        lambda db: rows(
            db,
            "SELECT * FROM swarm_inbox WHERE member_id=? AND post_id IN (?,?) ORDER BY id",
            (m_editor["id"], group_post["id"], dm_post["id"]),
        )
    )
    assert len(unread_before) == 2
    assert all(item["read_ms"] is None for item in unread_before)

    # 2. Settle editor's round 1 -> auto-drains unread inbox into a single task.steer and sets wakeup
    result_r1 = {
        "state": "succeeded",
        "summary": "Round 1 finished",
        "outcomeKnown": True,
        "inputStopped": True,
    }
    await runtime.tasks.report("alice", editor_task_id, editor_run_id, 1, result_r1)
    editor_task = await store.call(
        lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (editor_task_id,))
    )
    editor_run = await store.call(
        lambda db: row(db, "SELECT * FROM task_attempts WHERE id=?", (editor_run_id,))
    )
    runtime.wakeup.clear()
    await runtime.dispatch.complete(editor_task, editor_run, result_r1, "succeeded")

    assert runtime.wakeup.is_set()
    steers_after = await store.call(
        lambda db: rows(
            db, "SELECT * FROM jobs WHERE kind='task.steer' AND aggregate_id=?", (editor_task_id,)
        )
    )
    assert len(steers_after) == 1
    assert steers_after[0]["state"] == "queued"
    payload = json.loads(steers_after[0]["payload_json"])
    assert "writer" in payload["text"]
    assert "群聊" in payload["text"] and "检查格式" in payload["text"]
    assert "私信" in payload["text"] and "核对一下标题" in payload["text"]
    assert payload["privateMemberId"] == m_editor["id"]

    unread_after = await store.call(
        lambda db: rows(
            db,
            "SELECT * FROM swarm_inbox WHERE member_id=? AND post_id IN (?,?) ORDER BY id",
            (m_editor["id"], group_post["id"], dm_post["id"]),
        )
    )
    assert all(item["read_ms"] is not None for item in unread_after)

    # 3. Apply steer and finish round 2 -> must NOT re-trigger auto-drain a second time
    await runtime.tasks.revisions.advance()
    r2_task = await store.call(
        lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (editor_task_id,))
    )
    assert r2_task["revision"] == 2
    r2_run = await store.call(
        lambda db: row(
            db,
            "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=2 ORDER BY attempt_no DESC LIMIT 1",
            (editor_task_id,),
        )
    )
    result_r2 = {
        "state": "succeeded",
        "summary": "Round 2 finished",
        "outcomeKnown": True,
        "inputStopped": True,
    }
    await runtime.tasks.report("alice", editor_task_id, r2_run["id"], 2, result_r2)
    r2_task = await store.call(
        lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (editor_task_id,))
    )
    r2_run = await store.call(
        lambda db: row(db, "SELECT * FROM task_attempts WHERE id=?", (r2_run["id"],))
    )
    await runtime.dispatch.complete(r2_task, r2_run, result_r2, "succeeded")

    steers_final = await store.call(
        lambda db: rows(
            db, "SELECT * FROM jobs WHERE kind='task.steer' AND aggregate_id=?", (editor_task_id,)
        )
    )
    assert len(steers_final) == 1


@pytest.mark.parametrize("reason", ["paused", "retired"])
async def test_member_round_completion_skips_inbox_drain_when_paused_or_retired(
    minimal_swarm, store, reason
):
    from roami_agent.storage.database import rows

    runtime, created = minimal_swarm
    sid = created["id"]
    await register_member(runtime, sid, "writer", executor="codex", duty="Write copy")
    m_editor = await register_member(runtime, sid, "editor", executor="claude", duty="Review copy")

    writer_task_id, writer_run_id = await _setup_running_member(
        runtime, store, created, "writer", key=f"w-{reason}"
    )
    editor_task_id, editor_run_id = await _setup_running_member(
        runtime, store, created, "editor", key=f"e-{reason}"
    )
    writer_binding = {"taskId": writer_task_id, "runId": writer_run_id, "taskRevision": 1}

    mention = await runtime.swarms.post(
        "alice",
        sid,
        {"commandKey": f"w-mention-{reason}", "text": "请 @editor 复核一下"},
        binding=writer_binding,
    )
    if reason == "paused":
        snap = await runtime.swarms.snapshot("alice", sid)
        await runtime.swarms.control(
            "alice",
            sid,
            {
                "commandKey": "pause-before-complete",
                "expectedRevision": snap["revision"],
                "action": "pause",
            },
        )
    else:
        await store.call(
            lambda db: db.execute(
                "UPDATE swarm_members SET retired_ms=1000 WHERE id=?", (m_editor["id"],)
            ),
            write=True,
        )

    result = {
        "state": "succeeded",
        "summary": "Done",
        "outcomeKnown": True,
        "inputStopped": True,
    }
    await runtime.tasks.report("alice", editor_task_id, editor_run_id, 1, result)
    editor_task = await store.call(
        lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (editor_task_id,))
    )
    editor_run = await store.call(
        lambda db: row(db, "SELECT * FROM task_attempts WHERE id=?", (editor_run_id,))
    )
    await runtime.dispatch.complete(editor_task, editor_run, result, "succeeded")

    steers = await store.call(
        lambda db: rows(
            db, "SELECT * FROM jobs WHERE kind='task.steer' AND aggregate_id=?", (editor_task_id,)
        )
    )
    assert steers == []
    inbox_row = await store.call(
        lambda db: row(
            db,
            "SELECT read_ms FROM swarm_inbox WHERE member_id=? AND post_id=?",
            (m_editor["id"], mention["id"]),
        )
    )
    assert inbox_row is not None and inbox_row["read_ms"] is None


def test_swarm_chat_message_formatting_is_concise_and_direct():
    from roami_agent.dispatch.swarm_plans import SwarmPlans

    group_human = SwarmPlans._format_swarm_chat_message(
        "human", "@B站维护 你这几天发b站了吗", private=False
    )
    assert group_human.startswith("在群聊里，用户 找了你：\n@B站维护 你这几天发b站了吗")
    assert "roami swarm say" in group_human
    assert "# 开工准备" not in group_human

    group_peer = SwarmPlans._format_swarm_chat_message(
        "X维护", "@B站维护 同步下素材", private=False
    )
    assert group_peer.startswith("在群聊里，X维护 找了你：\n@B站维护 同步下素材")

    dm_peer = SwarmPlans._format_swarm_chat_message("X维护", "发你一张封面图", private=True)
    assert dm_peer.startswith("X维护 给你发了私信：\n发你一张封面图")
    assert "--to X维护" in dm_peer

    dm_human = SwarmPlans._format_swarm_chat_message("human", "直接聊聊今天的排期", private=True)
    assert dm_human == "直接聊聊今天的排期"


async def test_swarm_member_chat_continuation_uses_direct_chat_prompt(
    minimal_swarm, store, tmp_path
):
    from types import SimpleNamespace

    from roami_agent.executors.roami_cli import CodingExecutor

    runtime, created = minimal_swarm
    sid = created["id"]
    await register_member(runtime, sid, "B站维护", executor="claude", duty="B站内容运营")
    task_id, _ = await _setup_running_member(runtime, store, created, "B站维护", key="bili-chat")

    await store.call(
        lambda db: db.execute("UPDATE tasks SET state='succeeded' WHERE id=?", (task_id,)),
        write=True,
    )
    await runtime.swarms.send(
        "alice", sid, {"commandKey": "bili-q1", "text": "@B站维护 你这几天发b站了吗"}
    )
    steer_job = await store.call(
        lambda db: row(
            db,
            "SELECT payload_json FROM jobs WHERE kind='task.steer' AND aggregate_id=? ORDER BY rowid DESC LIMIT 1",
            (task_id,),
        )
    )
    assert steer_job is not None
    payload = json.loads(steer_job["payload_json"])
    assert payload["promptMode"] == "chat"
    assert payload["executionText"].startswith(
        "在群聊里，用户 找了你：\n@B站维护 你这几天发b站了吗"
    )

    task = await store.call(lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (task_id,)))
    intent = json.loads(task["intent_json"])
    intent["target"] = {"kind": "session", "sessionId": "sess-bili-1", "nodeId": "local"}
    intent["continuation"] = {
        "text": payload["executionText"],
        "promptMode": payload["promptMode"],
        "runId": "run-prev",
        "state": "succeeded",
    }
    await store.call(
        lambda db: db.execute(
            "UPDATE tasks SET intent_json=?,target_json=? WHERE id=?",
            (json.dumps(intent, ensure_ascii=False), json.dumps(intent["target"]), task_id),
        ),
        write=True,
    )
    task = await store.call(lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (task_id,)))

    launched = []

    class _FakeExecutor(CodingExecutor):
        async def launch(self, task_arg, run_arg, spec_arg):
            launched.append(spec_arg)
            return {"state": "running", "sessionId": "sess-bili-1"}

        async def wait(self, task_arg, run_arg, receipt_arg):
            return {"state": "succeeded", "summary": "ok"}

    executor = _FakeExecutor(
        store,
        SimpleNamespace(cli_bin="roami", coding_directory=tmp_path),
    )
    run = {"id": "run-chat-2", "launch_id": "launch-chat-2", "task_revision": 2}
    await executor.run(task, run)
    assert len(launched) == 1
    launch_spec = launched[0]
    assert launch_spec["promptFormat"] == "chat"
    assert launch_spec["shortExecutionLabel"] is False
    assert launch_spec["prompt"].startswith("在群聊里，用户 找了你：\n@B站维护 你这几天发b站了吗")
    for boilerplate in (
        "# 任务：",
        "# 开工准备",
        "# 执行约定",
        "## 产物交付",
        "# 回报通道",
        "# Roami 本机能力",
    ):
        assert boilerplate not in launch_spec["prompt"]


async def test_swarm_member_first_turn_chat_wakeup_skips_heavy_boilerplate(
    minimal_swarm, store, tmp_path
):
    from types import SimpleNamespace

    from roami_agent.executors.roami_cli import CodingExecutor

    runtime, created = minimal_swarm
    sid = created["id"]
    await register_member(runtime, sid, "X维护", executor="claude", duty="负责 X 平台发布")
    sent = await runtime.swarms.send(
        "alice", sid, {"commandKey": "x-first-1", "text": "@X维护 今天准备发什么推文？"}
    )
    assert sent["kind"] == "assigned"
    await advance(runtime.swarms, created, key="x-first-adv")
    work = await store.call(
        lambda db: row(
            db,
            "SELECT task_id FROM swarm_work_items WHERE swarm_id=? AND member_name='X维护'",
            (sid,),
        )
    )
    assert work and work["task_id"]
    task = await store.call(
        lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (work["task_id"],))
    )
    launched = []

    class _FakeExecutor(CodingExecutor):
        async def launch(self, task_arg, run_arg, spec_arg):
            launched.append(spec_arg)
            return {"state": "running", "sessionId": "sess-x-1"}

        async def wait(self, task_arg, run_arg, receipt_arg):
            return {"state": "succeeded", "summary": "ok"}

    executor = _FakeExecutor(store, SimpleNamespace(cli_bin="roami", coding_directory=tmp_path))
    run = {"id": "run-x-1", "launch_id": "launch-x-1", "task_revision": 1}
    await executor.run(task, run)
    assert len(launched) == 1
    assert launched[0]["promptFormat"] == "chat"
    assert launched[0]["shortExecutionLabel"] is False
    assert "@X维护 今天准备发什么推文？" in launched[0]["prompt"]
    for boilerplate in (
        "# 任务：",
        "# 开工准备",
        "# 执行约定",
        "## 产物交付",
        "# 回报通道",
        "# Roami 本机能力",
    ):
        assert boilerplate not in launched[0]["prompt"]


async def test_dead_session_member_auto_detaches_and_rebuilds_on_chat_mention(minimal_swarm, store):
    runtime, created = minimal_swarm
    sid = created["id"]
    member = await register_member(runtime, sid, "B站维护", executor="claude", duty="B站内容运营")
    old_task_id, old_run_id = await _setup_running_member(
        runtime, store, created, "B站维护", key="bili-dead-session"
    )
    dead_result = {
        "state": "failed",
        "summary": "SESSION_TARGET_NOT_FOUND",
        "executionStarted": False,
        "inputStopped": True,
        "outcomeKnown": True,
    }
    await store.call(
        lambda db: (
            db.execute("UPDATE tasks SET state='failed' WHERE id=?", (old_task_id,)),
            db.execute(
                "UPDATE task_attempts SET state='failed',result_json=? WHERE id=?",
                (json.dumps(dead_result), old_run_id),
            ),
        ),
        write=True,
    )

    res = await runtime.swarms.send(
        "alice", sid, {"commandKey": "bili-revive-1", "text": "@B站维护 帮看看今天的视频数据"}
    )
    assert res["kind"] == "assigned"
    assert res["memberId"] == member["id"]
    work = await store.call(
        lambda db: row(
            db,
            "SELECT task_id,execution_generation FROM swarm_work_items WHERE swarm_id=? AND member_name='B站维护'",
            (sid,),
        )
    )
    assert work["task_id"] is None
    assert work["execution_generation"] == 2
