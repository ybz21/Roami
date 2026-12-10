"""Group chat pages, scoped tools, and Main's final reply use the same posts."""

import json

import httpx
import pytest
from test_runtime import ConversationModel, until
from test_swarm_collaboration import advance, item, plan

from roami_agent.app import Runtime
from roami_agent.protocol.errors import DomainError
from roami_agent.server.http import create_app
from roami_agent.storage.database import row
from roami_agent.storage.swarm_group_replies import bridge


@pytest.fixture
async def group_chat(store):
    runtime = Runtime(store, ConversationModel())
    team = await runtime.swarms.create(
        "alice", {"name": "Launch", "goal": "Check the launch", "commandKey": "launch"}
    )
    try:
        yield runtime, team
    finally:
        await runtime.close()


def chat_call(sid, **args):
    return {
        "function": {
            "name": "swarm_chat_read",
            "arguments": json.dumps({"swarmId": sid, **args}),
        },
    }


async def test_posts_endpoint_pages_forward_and_backward_with_private_isolation(group_chat, store):
    runtime, team = group_chat
    sid = team["id"]
    first = (await runtime.swarms.posts("alice", sid))["latestId"]
    member = await runtime.swarms.register_members(
        "alice",
        sid,
        {
            "commandKey": "plan",
            "expectedRevision": 1,
            "members": [{"name": "reviewer", "executor": "native", "duty": "Review the launch"}],
        },
    )

    def insert_private(db):
        db.execute(
            "INSERT INTO swarm_posts(swarm_id,author,text,created_ms,private_member_id) "
            "VALUES(?,'human','Private delivery',1,?)",
            (sid, member["members"][0]["id"]),
        )

    await store.call(insert_private, write=True)
    for index, text in enumerate(("Check 1", "Check 2", "Check 3")):
        await runtime.swarms.send("alice", sid, {"commandKey": f"group-{index}", "text": text})

    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(runtime, manage_lifecycle=False)),
        base_url="http://test",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        path = f"/v1/swarms/{sid}/posts"
        response = await client.get(path, params={"after": first, "limit": 2})
        assert response.status_code == 200
        page = response.json()["data"]
        assert page["swarmId"] == sid and page["hasMore"] is True
        assert [post["text"] for post in page["posts"]] == ["Check 1", "Check 2"]
        assert page["oldestId"] == page["posts"][0]["id"]
        assert page["latestId"] == page["posts"][1]["id"]
        next_page = (await client.get(path, params={"after": page["latestId"]})).json()["data"]
        assert [post["text"] for post in next_page["posts"]] == ["Check 3"]
        assert next_page["oldestId"] == next_page["latestId"] and not next_page["hasMore"]
        older = (await client.get(path, params={"before": page["oldestId"]})).json()["data"]
        assert [post["id"] for post in older["posts"]] == [first]
        empty = (await client.get(path, params={"after": next_page["latestId"]})).json()["data"]
        assert empty == {
            "swarmId": sid,
            "posts": [],
            "hasMore": False,
            "oldestId": None,
            "latestId": None,
        }
        invalid = await client.get(path, params={"after": 1, "before": 2})
        assert (
            invalid.status_code == 400 and invalid.json()["error"]["code"] == "INVALID_SWARM_QUERY"
        )
        assert (await client.get(path, params={"after": 0})).status_code == 422
        assert (await client.get(path, headers={"X-Roami-Owner": "bob"})).status_code == 404


async def test_native_main_and_member_chat_reads_use_inbox_scope_without_receipts(
    group_chat, store
):
    runtime, team = group_chat
    sid, cid = team["id"], team["mainConversationId"]
    await plan(runtime.swarms, team, [item("reader", executor="native")])
    await advance(runtime.swarms, team)
    work = (await runtime.swarms.snapshot("alice", sid))["work"][0]
    main = {"owner": "alice", "conversation": cid}
    member = {
        "owner": "alice",
        "conversation": "member",
        "taskId": work["task_id"],
        "runId": work["attempt"]["runId"],
        "taskRevision": work["revision"],
    }

    public = await runtime.swarms.post(
        "alice", sid, {"commandKey": "public", "text": "Public status"}
    )
    private_member = (await runtime.swarms.snapshot("alice", sid))["members"][0]["id"]
    await store.call(
        lambda db: db.execute(
            "INSERT INTO swarm_posts(swarm_id,author,text,created_ms,private_member_id) "
            "VALUES(?,'human','Private status',1,?)",
            (sid, private_member),
        ),
        write=True,
    )
    for role, binding in (("main", main), ("worker", member)):
        page = await runtime.tools.invoke(chat_call(sid, limit=2), role, binding)
        assert page["posts"][-1]["id"] == public["id"]
        assert "Private status" not in json.dumps(page)
        assert runtime.tools.registry.get("swarm_chat_read").effect == "read"
        with pytest.raises(DomainError, match="INVALID_SWARM_QUERY"):
            await runtime.tools.invoke(chat_call(sid, after=1, before=2), role, binding)
    other = await runtime.swarms.create(
        "alice", {"name": "Another team", "goal": "Different Main", "commandKey": "another"}
    )
    for role, binding, code in (
        ("main", main, "SWARM_MAIN_REQUIRED"),
        ("worker", member, "SWARM_MEMBER_REQUIRED"),
    ):
        with pytest.raises(DomainError, match=code):
            await runtime.tools.invoke(chat_call(other["id"]), role, binding)
    with pytest.raises(DomainError, match="TASK_RESULT_SUPERSEDED"):
        await runtime.tools.invoke(chat_call(sid), "worker", {**member, "runId": "old-run"})
    with pytest.raises(DomainError, match="SWARM_NOT_FOUND"):
        await runtime.tools.invoke(chat_call(sid), "main", {**main, "owner": "bob"})


async def test_group_send_completes_and_bridges_the_final_main_reply_once(group_chat, store):
    runtime, team = group_chat
    sid = team["id"]
    sent = await runtime.swarms.send(
        "alice", sid, {"commandKey": "request", "text": "How is the launch?"}
    )
    original = (await runtime.swarms.posts("alice", sid))["posts"][-1]
    await runtime.start()
    await until(
        store,
        lambda db: row(
            db, "SELECT 1 FROM turns WHERE id=? AND state='completed'", (sent["turnId"],)
        ),
    )
    page = await runtime.swarms.posts("alice", sid, after=original["id"])
    (answer,) = [post for post in page["posts"] if post["replyTo"] == original["id"]]
    assert answer["text"] == "Answer: How is the launch?"
    assert (answer["kind"], answer["authorKind"], answer["author"]) == ("reply", "main", "main")

    def replay(db):
        turn = row(db, "SELECT * FROM turns WHERE id=?", (sent["turnId"],))
        bridge(db, {**turn, "owner_id": "alice"}, answer["text"])

    await store.call(replay, write=True)
    assert await runtime.swarms.posts("alice", sid, after=original["id"]) == page
    saved = await store.call(
        lambda db: row(
            db, "SELECT turn_id,private_member_id FROM swarm_posts WHERE id=?", (answer["id"],)
        )
    )
    assert saved == {"turn_id": sent["turnId"], "private_member_id": None}


async def test_externalized_chat_page_keeps_paging_cursors(group_chat):
    runtime, team = group_chat
    sid = team["id"]
    ids = []
    for index in range(6):
        result = await runtime.swarms.post(
            "alice", sid, {"commandKey": f"long-{index}", "text": "文" * 8000}
        )
        ids.append(result["id"])
    page = await runtime.tools.invoke(
        chat_call(sid, limit=6),
        "main",
        {"owner": "alice", "conversation": team["mainConversationId"]},
    )
    assert page["outputExternalized"] and page["artifactRefs"]
    assert (page["swarmId"], page["oldestId"], page["latestId"], page["hasMore"]) == (
        sid,
        ids[0],
        ids[-1],
        True,
    )


@pytest.mark.parametrize(
    "case", ["explicit reply", "explicit post", "failed", "interrupted", "empty", "private"]
)
async def test_group_bridge_respects_explicit_posts_and_terminal_states(group_chat, store, case):
    runtime, team = group_chat
    sid, cid = team["id"], team["mainConversationId"]
    accepted = await runtime.swarms.send("alice", sid, {"commandKey": "case", "text": "Check"})
    if case == "private":
        member = await runtime.swarms.register_members(
            "alice",
            sid,
            {
                "commandKey": "plan",
                "expectedRevision": 1,
                "members": [
                    {"name": "reviewer", "executor": "native", "duty": "Review the launch"}
                ],
            },
        )

    def claim(db):
        db.execute("UPDATE turns SET state='running' WHERE id=?", (accepted["turnId"],))
        turn = row(db, "SELECT * FROM turns WHERE id=?", (accepted["turnId"],))
        if case == "private":
            db.execute(
                "UPDATE swarm_posts SET private_member_id=? WHERE turn_id=?",
                (member["members"][0]["id"], turn["id"]),
            )
        return {**turn, "owner_id": "alice"}

    turn = await store.call(claim, write=True)
    post_id = original = (await runtime.swarms.posts("alice", sid))["latestId"]
    if case.startswith("explicit"):
        spec = {"commandKey": "explicit", "text": "Posted by Main"}
        if case == "explicit reply":
            spec.update(kind="reply", replyTo=original)
        post_id = (
            await runtime.swarms.post(
                "alice", sid, spec, binding={"conversation": cid, "turnId": turn["id"]}
            )
        )["id"]
    mid = await runtime.journal.start(turn)
    if case in {"failed", "interrupted"}:
        await runtime.journal.delta(turn, mid, "Partial answer", "Partial answer")
        await runtime.journal.fail(turn, case, "FAKE_TERMINAL_FAILURE")
    else:
        await runtime.journal.finish(
            turn,
            mid,
            "  " if case == "empty" else "Final answer",
            [],
            None,
            1,
            final=True,
            completion=None,
        )
    assert (await runtime.swarms.posts("alice", sid))["latestId"] == post_id
