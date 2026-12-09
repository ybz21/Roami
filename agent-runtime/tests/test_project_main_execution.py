import asyncio
import copy
import json
import sqlite3
from types import SimpleNamespace

import httpx
import pytest
from test_native_main import fixture_binding, stopped
from test_runtime import until
from test_swarm_provider_generations import prepared

from roami_agent.coordinator.main import open_main
from roami_agent.coordinator.main_execution import main_binding
from roami_agent.executors.targets import TargetDirectory
from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import event, row
from roami_agent.storage.external_action_reconciliation import DONE, reconcile_tool
from roami_agent.storage.migrations import schema_file
from roami_agent.storage.runtime_retention import RETENTION_MS, collect_runtime_history
from roami_agent.storage.transcript_repository import message
from roami_okr.intake import wake_project
from roami_okr.runtime import create_app

pytest_plugins = ["test_project_main_wakeup"]


async def setup_main(fixture, monkeypatch):
    runtime, main = fixture
    calls = []
    proof = prepared("prepared-main", session="native-session")
    proof["sessionBinding"]["providerConversationId"] = "native-provider"

    async def workspace(self, project):
        assert project == "project"
        return {"directory": "/project"}

    async def command(sub, *args, **kwargs):
        calls.append((sub, args, kwargs))
        if sub == "prepared":
            return copy.deepcopy(proof)
        if sub == "launch":
            binding = {**fixture_binding(), "binding": proof["sessionBinding"]}
            return stopped(binding)
        raise AssertionError(sub)

    monkeypatch.setattr(TargetDirectory, "project_workspace", workspace)
    runtime.main_executions.executor = SimpleNamespace(command=command)
    spec = {
        "commandKey": "bind-main",
        "projectId": "project",
        "expectedGeneration": 0,
        "executor": "claude",
        "model": "free",
        "preparedLaunchKey": "prepared-main",
    }
    return runtime, main, spec, proof, calls


async def test_project_main_switch_keeps_original_identity_and_replays_receipt(
    wake_runtime, store, monkeypatch
):
    runtime, main, spec, _, calls = await setup_main(wake_runtime, monkeypatch)
    home = await runtime.conversations.main("alice")
    before = await runtime.conversations.messages("alice", main["id"])
    result = await runtime.main_executions.configure("alice", main["id"], spec)
    assert result == {
        "generation": 1,
        "executor": "claude",
        "model": "free",
        "conversationId": main["id"],
        "sessionId": "native-session",
        "projectId": "project",
    }
    assert await runtime.main_executions.configure("alice", main["id"], spec) == result
    assert len(calls) == 1
    assert (await runtime.conversations.messages("alice", main["id"]))["messages"] == before[
        "messages"
    ]
    assert (await runtime.conversations.main("alice"))["id"] == home["id"] != main["id"]
    binding = await store.call(lambda db: main_binding(db, "alice", main["id"]))
    assert binding["generation"] == 1 and binding["conversation_id"] == main["id"]
    with pytest.raises(DomainError, match="REQUEST_KEY_CONFLICT"):
        await runtime.main_executions.configure("alice", main["id"], {**spec, "model": "paid"})
    for turn in [
        {"owner_id": "alice", "conversation_id": home["id"]},
        {"owner_id": "bob", "conversation_id": main["id"]},
    ]:
        assert await runtime.main_executions.loop_for(runtime.loop, turn) is runtime.loop
    selected = await runtime.main_executions.loop_for(
        runtime.loop, {"owner_id": "alice", "conversation_id": main["id"], "id": "test"}
    )
    assert selected is not runtime.loop and selected.model.model == "free"
    assert (
        selected.preemptible is runtime.loop.preemptible
        and selected.turn_tasks is runtime.loop.turn_tasks
    )


async def test_actual_main_turn_uses_native_provider_and_original_reply_pipeline(
    wake_runtime, store, monkeypatch
):
    runtime, main, spec, _, calls = await setup_main(wake_runtime, monkeypatch)
    await runtime.main_executions.configure("alice", main["id"], spec)
    runtime.loop.require_final_tool = True
    await runtime.start()
    turn = await runtime.chat.submit(
        "alice", main["id"], "ask-main", "Coordinate the original team"
    )
    await until(
        store,
        lambda db: row(
            db, "SELECT id FROM turns WHERE id=? AND state='completed'", (turn["turnId"],)
        ),
    )
    messages = (await runtime.conversations.messages("alice", main["id"]))["messages"]
    assert messages[-1]["content"]["text"] == "Actual native answer"
    launches = [c for c in calls if c[0] == "launch"]
    assert len(launches) == 1
    assert launches[0][2]["spec"]["sessionId"] == "native-session"
    prompt = launches[0][2]["spec"]["prompt"]
    assert main["id"] in prompt
    assert "Image input follows this session's bound native executor and model route" in prompt
    assert "Image input availability (saved runtime configuration)" not in prompt
    assert runtime.loop.model.model == "injected-model"


async def test_bound_main_reports_pending_native_submission_until_provider_acknowledges(
    wake_runtime, store, monkeypatch
):
    runtime, main, spec, proof, calls = await setup_main(wake_runtime, monkeypatch)
    await runtime.main_executions.configure("alice", main["id"], spec)
    reply = await runtime.chat.submit("alice", main["id"], "typed-once", "Perform existing work")
    team = await runtime.swarms.create(
        "alice",
        {
            "commandKey": "delivery-team",
            "name": "Original team",
            "goal": "Coordinate the existing work",
            "mainConversationId": main["id"],
            "target": {"kind": "project", "projectId": "project"},
        },
        binding={"conversation": main["id"], "turnId": reply["turnId"]},
    )
    acknowledgement = asyncio.Event()
    finish = asyncio.Event()
    pending = {
        "session": proof["sessionId"],
        "sessionBinding": proof["sessionBinding"],
        "state": "unknown",
        "observationErrorCode": "SESSION_SUBMISSION_UNCONFIRMED",
    }
    polls = 0

    async def command(sub, *args, **kwargs):
        nonlocal polls
        calls.append((sub, args, kwargs))
        if sub == "launch":
            return pending
        binding = {**fixture_binding(), "binding": proof["sessionBinding"]}
        if sub == "cancel":
            return stopped(binding, state="cancelled")
        assert sub == "status"
        polls += 1
        if polls == 1:
            await acknowledgement.wait()
            return {**pending, "state": "running", "observationErrorCode": ""}
        await finish.wait()
        return stopped(binding)

    runtime.main_executions.executor.command = command
    await runtime.start()

    def delivery(db, state):
        return row(
            db,
            "SELECT id FROM events WHERE turn_id=? AND kind='turn.native_delivery' "
            "AND json_extract(payload_json,'$.state')=?",
            (reply["turnId"], state),
        )

    await until(store, lambda db: delivery(db, "awaiting_native"))
    snapshot = await runtime.swarms.snapshot("alice", team["id"], include_memory=False)
    assert snapshot["mainState"] == "running"
    assert snapshot["mainSubmission"]["state"] == "awaiting_native"
    assert snapshot["mainModelWait"] is None
    acknowledgement.set()
    await until(store, lambda db: delivery(db, "closed"))
    snapshot = await runtime.swarms.snapshot("alice", team["id"], include_memory=False)
    assert snapshot["mainSubmission"] is None and snapshot["mainState"] == "running"
    finish.set()
    await until(
        store,
        lambda db: row(
            db, "SELECT id FROM turns WHERE id=? AND state='completed'", (reply["turnId"],)
        ),
    )
    assert sum(sub == "launch" for sub, _, _ in calls) == 1


@pytest.mark.parametrize(
    "change", ["home", "other project", "busy", "generation", "wrong model", "wrong directory"]
)
async def test_main_binding_rejects_scope_and_unready_changes(wake_runtime, monkeypatch, change):
    runtime, main, spec, proof, _ = await setup_main(wake_runtime, monkeypatch)
    cid = main["id"]
    if change == "home":
        cid = (await runtime.conversations.main("alice"))["id"]
    elif change == "other project":
        spec["projectId"] = "other"
    elif change == "busy":
        await runtime.chat.submit("alice", cid, "pending", "Do work")
    elif change == "generation":
        spec["expectedGeneration"] = 1
    elif change == "wrong model":
        proof["configuredModel"] = "paid"
    elif change == "wrong directory":
        proof["workspace"]["directory"] = "/other"
    with pytest.raises(DomainError):
        await runtime.main_executions.configure("alice", cid, spec)
    assert await runtime.db.call(lambda db: main_binding(db, "alice", cid)) is None


async def test_main_execution_http_keeps_owner_and_project_boundaries(wake_runtime, monkeypatch):
    runtime, main, spec, _, _ = await setup_main(wake_runtime, monkeypatch)
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        url = f"/v1/conversations/{main['id']}/execution"
        assert (await client.get(url)).json()["data"]["executor"] == "roami"
        response = await client.put(url, json=spec)
        assert response.status_code == 200, response.text
        assert response.json()["data"]["executor"] == "claude"
        assert (await client.put(url, json={**spec, "executor": "shell"})).status_code == 422
        assert (await client.get(url, headers={"X-Roami-Owner": "bob"})).status_code == 404


async def record_stopped_main_turn(runtime, store, cid, request_key, created_ms):
    turn = await runtime.chat.submit("alice", cid, request_key, "Continue Main work")
    turn_id = turn["turnId"]
    await store.call(
        lambda db: (
            db.execute(
                "UPDATE turns SET state='completed',created_ms=?,finished_ms=? WHERE id=?",
                (created_ms, created_ms, turn_id),
            ),
            db.execute("UPDATE jobs SET state='done' WHERE aggregate_id=?", (turn_id,)),
        ),
        write=True,
    )
    return turn_id


def record_main_prompt_manifest(db, turn_id, parts):
    db.execute(
        "INSERT INTO prompt_manifests(id,turn_id,attempt_no,provider_key,model_key,"
        "serializer_version,prefix_sha256,memory_epoch,parts_json,created_ms) "
        "SELECT id,id,1,'claude','free','v1','digest',0,?,created_ms FROM turns WHERE id=?",
        (json.dumps(parts), turn_id),
    )


def record_main_reconciliation(db, cid, turn_id):
    branch = row(db, "SELECT branch_id FROM turns WHERE id=?", (turn_id,))["branch_id"]
    assistant = message(db, cid, branch, "assistant", {"text": ""}, turn_id=turn_id)
    result = message(
        db,
        cid,
        branch,
        "tool",
        {"text": '{"ok":true}', "tool_call_id": "call"},
        turn_id=turn_id,
    )
    db.execute(
        "INSERT INTO tool_calls(id,turn_id,assistant_message_id,result_message_id,tool_name,"
        "arguments_json,effect,state,idempotency_key,created_ms,updated_ms) "
        "VALUES('call',?,?,?,'write_file','{}','write','succeeded',?,1,1)",
        (turn_id, assistant, result, turn_id + ":call"),
    )
    saved = reconcile_tool(db, "call", uncertain=True)
    assert saved["outcome"] == DONE
    # Leave the reconciliation as the only evidence that work reached execution.
    db.execute("DELETE FROM tool_calls WHERE id='call'")
    db.execute("DELETE FROM messages WHERE id IN (?,?)", (assistant, result))
    return saved["decided_ms"]


async def setup_stopped_replacement(wake_runtime, store, monkeypatch, *, latest_turn):
    runtime, main, spec, original, _ = await setup_main(wake_runtime, monkeypatch)
    cid = main["id"]
    await runtime.main_executions.configure("alice", cid, spec)
    previous = await store.call(lambda db: main_binding(db, "alice", cid))
    origin_key = original["launchKey"]
    turn_id = None
    if latest_turn:
        turn_id = await record_stopped_main_turn(
            runtime, store, cid, "last-main-turn", previous["created_ms"] + 1
        )
    latest_key = f"project-main:{turn_id}:{'a' * 24}:retry-1" if turn_id else origin_key
    original_binding = {"session_id": original["sessionId"], "binding": original["sessionBinding"]}
    status = {
        origin_key: {
            **stopped(original_binding),
            "state": "succeeded",
            "sessionClosed": True,
            "closedCompletedKey": latest_key,
        }
    }
    if turn_id:
        status[latest_key] = {**stopped(original_binding, state="cancelled"), "state": "cancelled"}
    proof = prepared("replacement-main", session="replacement-session")
    proof["sessionBinding"]["directoryProof"] = "replacement-inode"
    launches = []

    async def command(sub, *args, **kwargs):
        if sub == "prepared":
            assert args == ("--key", proof["launchKey"])
            return copy.deepcopy(proof)
        if sub == "status":
            assert args[0] == "--key"
            return copy.deepcopy(status[args[1]])
        assert sub == "launch"
        launches.append(kwargs["spec"])
        return stopped({"session_id": proof["sessionId"], "binding": proof["sessionBinding"]})

    runtime.main_executions.executor.command = command
    return SimpleNamespace(
        runtime=runtime,
        cid=cid,
        previous=previous,
        proof=proof,
        origin_status=status[origin_key],
        latest_status=status[latest_key],
        turn_id=turn_id,
        launches=launches,
        request={
            **spec,
            "commandKey": "replace-stopped-main",
            "expectedGeneration": 1,
            "preparedLaunchKey": proof["launchKey"],
            "replaceStoppedLaunchKey": latest_key,
        },
    )


async def create_main_swarm(runtime, cid, monkeypatch):
    with monkeypatch.context() as patch:
        patch.setattr(runtime.swarms, "chat", None)
        return await runtime.swarms.create(
            "alice",
            {
                "commandKey": "replacement-team",
                "name": "Original team",
                "goal": "Coordinate the project",
                "mainConversationId": cid,
                "target": {"kind": "project", "projectId": "project"},
            },
        )


@pytest.mark.parametrize("seal", ["prepared", "latest-turn", "legacy"])
async def test_main_replaces_stopped_session_after_workspace_replacement(
    wake_runtime, store, monkeypatch, seal
):
    case = await setup_stopped_replacement(
        wake_runtime, store, monkeypatch, latest_turn=seal == "latest-turn"
    )
    runtime, cid = case.runtime, case.cid
    if seal == "legacy":
        del case.origin_status["closedCompletedKey"]
    swarm = await create_main_swarm(runtime, cid, monkeypatch)
    await runtime.swarms.control(
        "alice",
        swarm["id"],
        {
            "commandKey": "pause-replacement",
            "expectedRevision": swarm["revision"],
            "action": "pause",
        },
    )
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        url = f"/v1/conversations/{cid}/execution"
        configure = client.patch if seal == "latest-turn" else client.put
        response = await configure(url, json=case.request)
        assert response.status_code == 200, response.text
        assert response.json()["data"] == {
            "conversationId": cid,
            "projectId": "project",
            "generation": 2,
            "executor": "claude",
            "model": "free",
            "sessionId": case.proof["sessionId"],
        }
        assert (await configure(url, json=case.request)).json() == response.json()
    binding, events = await store.call(
        lambda db: (
            main_binding(db, "alice", cid),
            [
                json.loads(item[0])
                for item in db.execute(
                    "SELECT payload_json FROM events WHERE conversation_id=? "
                    "AND kind='project.main.execution.changed' ORDER BY id",
                    (cid,),
                )
            ],
        )
    )
    assert json.loads(binding["binding_json"])["directoryProof"] == "replacement-inode"
    assert [event["generation"] for event in events] == [1, 2]
    assert events[-1]["replacedFrom"] == case.request["replaceStoppedLaunchKey"]
    await runtime.start()
    follow = await runtime.chat.submit("alice", cid, "after-replacement", "Continue the project")
    await until(
        store,
        lambda db: row(
            db, "SELECT id FROM turns WHERE id=? AND state='completed'", (follow["turnId"],)
        ),
    )
    [sent] = case.launches
    assert follow["turnId"] in sent["key"]
    assert sent["sessionId"] == case.proof["sessionId"]
    assert sent["preparedFrom"] == case.proof["launchKey"]


@pytest.mark.parametrize("latest_turn", [False, True], ids=["prepared", "latest-turn"])
async def test_main_replaces_stopped_session_after_unlaunched_failures(
    wake_runtime, store, monkeypatch, latest_turn
):
    case = await setup_stopped_replacement(
        wake_runtime, store, monkeypatch, latest_turn=latest_turn
    )
    runtime, cid = case.runtime, case.cid
    command = runtime.main_executions.executor.command

    async def command_with_broken_session(sub, *args, **kwargs):
        if sub == "launch":
            assert kwargs["spec"]["sessionId"] == case.previous["session_id"]
            raise DomainError("CODING_EXECUTOR_UNAVAILABLE", 503)
        return await command(sub, *args, **kwargs)

    runtime.main_executions.executor.command = command_with_broken_session
    await runtime.start()
    for key in ("failed-scheduled-1", "failed-scheduled-2"):
        reply = await wake_project(runtime.chat, "alice", cid, "project", key, "Continue Main work")
        turn_id = reply["turnId"]
        await until(
            store,
            lambda db, turn_id=turn_id: row(
                db,
                "SELECT 1 FROM turns t JOIN events e ON e.turn_id=t.id WHERE t.id=? "
                "AND t.state='failed' AND t.finished_ms IS NOT NULL AND e.kind='turn.failed' "
                "AND json_extract(e.payload_json,'$.error')='CODING_EXECUTOR_UNAVAILABLE'",
                (turn_id,),
            ),
        )
        # Give the failed turns the same timestamp as the sealed turn to exercise rowid ordering.
        await store.call(
            lambda db, turn_id=turn_id: db.execute(
                "UPDATE turns SET created_ms=? WHERE id=?",
                (case.previous["created_ms"] + 1, turn_id),
            ),
            write=True,
        )
        assert not await store.call(
            lambda db, turn_id=turn_id: row(
                db,
                "SELECT 1 FROM events WHERE turn_id=? AND kind='turn.native_delivery' "
                "UNION ALL SELECT 1 FROM tool_calls WHERE turn_id=? "
                "UNION ALL SELECT 1 FROM session_dispatches WHERE turn_id=?",
                (turn_id, turn_id, turn_id),
            )
        )

    result = await runtime.main_executions.configure("alice", cid, case.request)
    assert result["generation"] == 2 and result["sessionId"] == case.proof["sessionId"]
    assert not case.launches


@pytest.mark.parametrize("seal", ["prepared", "latest-turn", "legacy"])
@pytest.mark.parametrize(
    ("error_code", "is_prelaunch"),
    [
        ("CODING_EXECUTOR_UNAVAILABLE", True),
        ("SESSION_RECOVERY_EXPLICITLY_CLOSED", True),
        ("SESSION_BINDING_UNAVAILABLE", True),
        (None, False),
        ("SESSION_PROVIDER_BINDING_CHANGED", False),
        ("TURN_TIMEOUT", False),
        ("PROJECT_MAIN_EXECUTION_FAILED", False),
    ],
)
async def test_main_replacement_requires_seal_and_proven_prelaunch_failure(
    wake_runtime, store, monkeypatch, seal, error_code, is_prelaunch
):
    case = await setup_stopped_replacement(
        wake_runtime, store, monkeypatch, latest_turn=seal == "latest-turn"
    )
    if seal == "legacy":
        del case.origin_status["closedCompletedKey"]
    turn_id = await record_stopped_main_turn(
        case.runtime, store, case.cid, "later-work", case.previous["created_ms"] + 1
    )

    def record(db):
        db.execute("UPDATE turns SET state='failed' WHERE id=?", (turn_id,))
        branch = row(db, "SELECT branch_id FROM turns WHERE id=?", (turn_id,))
        message(db, case.cid, branch["branch_id"], "assistant", {"text": ""}, turn_id=turn_id)
        record_main_prompt_manifest(
            db,
            turn_id,
            {"timing": {"providerEvents": [], "firstTextMs": None}, "responseMessageId": None},
        )
        if error_code is not None:
            event(db, case.cid, "turn.failed", {"error": error_code}, turn_id=turn_id)

    await store.call(record, write=True)
    if is_prelaunch and seal != "legacy":
        result = await case.runtime.main_executions.configure("alice", case.cid, case.request)
        assert result["generation"] == 2 and result["sessionId"] == case.proof["sessionId"]
    else:
        with pytest.raises(DomainError, match="PROJECT_MAIN_REPLACEMENT_REQUIRES_STOP"):
            await case.runtime.main_executions.configure("alice", case.cid, case.request)
        assert await store.call(lambda db: main_binding(db, "alice", case.cid)) == case.previous


@pytest.mark.parametrize(
    "change",
    [
        "missing seal",
        "false seal",
        "stale key",
        "origin identity",
        "origin result state",
        "latest identity",
        "latest input running",
        "latest outcome unknown",
        "invalid latest key",
        "old session",
        "old provider",
        "recovered proof",
        "context recovery flag",
        "provider recovery flag",
        "both recovery flags",
    ],
)
async def test_main_replacement_requires_the_latest_closed_launch(
    wake_runtime, store, monkeypatch, change
):
    case = await setup_stopped_replacement(wake_runtime, store, monkeypatch, latest_turn=True)
    if change == "missing seal":
        del case.origin_status["sessionClosed"]
    elif change == "false seal":
        case.origin_status["sessionClosed"] = False
    elif change == "stale key":
        case.request["replaceStoppedLaunchKey"] = case.previous["launch_key"]
    elif change == "origin identity":
        case.origin_status["session"] = "other-session"
    elif change == "origin result state":
        case.origin_status["state"] = "failed"
    elif change == "latest identity":
        case.latest_status["sessionBinding"] = {
            **case.latest_status["sessionBinding"],
            "directoryProof": "other-inode",
        }
    elif change == "latest input running":
        case.latest_status["result"]["inputStopped"] = False
    elif change == "latest outcome unknown":
        del case.latest_status["result"]["outcomeKnown"]
    elif change == "invalid latest key":
        case.origin_status["closedCompletedKey"] = case.request["replaceStoppedLaunchKey"] = "other"
    elif change == "old session":
        session = case.previous["session_id"]
        case.proof["sessionId"] = session
        case.proof["sessionBinding"].update(id=session, name=session)
    elif change == "old provider":
        case.proof["sessionBinding"]["providerConversationId"] = case.previous["provider_id"]
    elif change == "recovered proof":
        case.proof["recoveredFrom"] = case.previous["launch_key"]
    elif change == "context recovery flag":
        case.request["recoverFromLaunchKey"] = case.previous["launch_key"]
    elif change == "provider recovery flag":
        case.request["recoverProviderFromLaunchKey"] = case.previous["launch_key"]
    elif change == "both recovery flags":
        case.request["recoverFromLaunchKey"] = case.previous["launch_key"]
        case.request["recoverProviderFromLaunchKey"] = case.previous["launch_key"]
    with pytest.raises(DomainError, match="PROJECT_MAIN_REPLACEMENT_REQUIRES_STOP"):
        await case.runtime.main_executions.configure("alice", case.cid, case.request)
    assert await store.call(lambda db: main_binding(db, "alice", case.cid)) == case.previous


@pytest.mark.parametrize(
    ("blocker", "error"),
    [
        ("unpaused", "SWARM_MIGRATION_REQUIRES_PAUSE"),
        ("queued", "MAIN_BUSY"),
        ("dispatch", "SESSION_RECOVERY_OUTCOME_UNRESOLVED"),
        ("running write", "SESSION_RECOVERY_OUTCOME_UNRESOLVED"),
    ],
)
async def test_stopped_main_replacement_checks_conversation_at_commit(
    wake_runtime, store, monkeypatch, blocker, error
):
    case = await setup_stopped_replacement(wake_runtime, store, monkeypatch, latest_turn=True)
    runtime, cid, turn_id = case.runtime, case.cid, case.turn_id
    if blocker == "unpaused":
        await create_main_swarm(runtime, cid, monkeypatch)
    elif blocker == "queued":
        waiting = await runtime.chat.submit("alice", cid, "queued-work", "Wait for Main")
        await store.call(
            lambda db: db.execute(
                "UPDATE turns SET created_ms=? WHERE id=?",
                (case.previous["created_ms"], waiting["turnId"]),
            ),
            write=True,
        )
    elif blocker == "dispatch":
        await store.call(
            lambda db: db.execute(
                "INSERT INTO session_dispatches(id,owner_id,request_key,request_digest,conversation_id,"
                "branch_id,turn_id,origin_message_id,session_id,prompt,created_ms,updated_ms) "
                "SELECT 'dispatch','alice','dispatch','digest',t.conversation_id,t.branch_id,"
                "t.id,m.id,?,'do work',1,1 FROM turns t JOIN messages m ON m.turn_id=t.id "
                "WHERE t.id=? AND m.role='user'",
                (case.previous["session_id"], turn_id),
            ),
            write=True,
        )
    elif blocker == "running write":
        await store.call(
            lambda db: db.execute(
                "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,"
                "effect,state,idempotency_key,created_ms,updated_ms) "
                "SELECT 'write',turn_id,id,'write_file','{}','write','running','write',1,1 "
                "FROM messages WHERE turn_id=? AND role='user'",
                (turn_id,),
            ),
            write=True,
        )
    with pytest.raises(DomainError, match=error):
        await runtime.main_executions.configure("alice", cid, case.request)
    assert await store.call(lambda db: main_binding(db, "alice", cid)) == case.previous


@pytest.mark.parametrize("latest_turn", [False, True], ids=["prepared", "latest-turn"])
@pytest.mark.parametrize(
    ("state", "evidence"),
    [
        ("completed", None),
        ("interrupted", None),
        ("queued", None),
        ("running", None),
        ("failed", "unfinished"),
        ("failed", "turn.native_delivery"),
        ("failed", "capability.started"),
        ("failed", "capability.completed"),
        ("failed", "turn.deferred"),
        ("failed", "turn.completed"),
        ("failed", "turn.interrupted"),
        ("failed", "second failure"),
        ("failed", "failure without code"),
        ("failed", "assistant message"),
        ("failed", "tool message"),
        ("failed", "system message"),
        ("failed", "firstTextMs"),
        ("failed", "responseMessageId"),
        ("failed", "providerEvents"),
        ("failed", "tool call"),
        ("failed", "dispatch"),
        ("failed", "reconciliation"),
        ("failed", "archived reconciliation"),
    ],
)
async def test_main_replacement_rejects_newer_turns_with_possible_execution(
    wake_runtime, store, monkeypatch, latest_turn, state, evidence
):
    case = await setup_stopped_replacement(
        wake_runtime, store, monkeypatch, latest_turn=latest_turn
    )
    # Use the sealed turn's timestamp to exercise the rowid tie-breaker as well.
    created = case.previous["created_ms"] + 1
    turn_id = await record_stopped_main_turn(case.runtime, store, case.cid, "later-work", created)

    def record(db):
        finished = None if evidence == "unfinished" or state in {"queued", "running"} else created
        db.execute("UPDATE turns SET state=?,finished_ms=? WHERE id=?", (state, finished, turn_id))
        event(
            db, case.cid, "turn.failed", {"error": "CODING_EXECUTOR_UNAVAILABLE"}, turn_id=turn_id
        )
        messages = {
            "assistant message": ("assistant", {"text": "Work started"}),
            "tool message": ("tool", {"text": ""}),
            "system message": ("system", {"text": ""}),
        }
        manifests = {
            "firstTextMs": {"timing": {"firstTextMs": 0}},
            "responseMessageId": {"responseMessageId": "response"},
            "providerEvents": {"timing": {"providerEvents": [{"kind": "started"}]}},
        }
        if evidence and evidence.startswith(("turn.", "capability.")):
            event(db, case.cid, evidence, {}, turn_id=turn_id)
        elif evidence in {"second failure", "failure without code"}:
            payload = {"error": "TURN_TIMEOUT"} if evidence == "second failure" else {}
            event(db, case.cid, "turn.failed", payload, turn_id=turn_id)
        elif evidence in messages:
            role, content = messages[evidence]
            branch = row(db, "SELECT branch_id FROM turns WHERE id=?", (turn_id,))
            message(db, case.cid, branch["branch_id"], role, content, turn_id=turn_id)
        elif evidence in manifests:
            record_main_prompt_manifest(db, turn_id, manifests[evidence])
        elif evidence == "tool call":
            db.execute(
                "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,"
                "effect,state,idempotency_key,created_ms,updated_ms) "
                "SELECT 'call',turn_id,id,'read_file','{}','read','succeeded','call',1,1 "
                "FROM messages WHERE turn_id=? AND role='user'",
                (turn_id,),
            )
        elif evidence == "dispatch":
            db.execute(
                "INSERT INTO session_dispatches(id,owner_id,request_key,request_digest,conversation_id,"
                "branch_id,turn_id,origin_message_id,session_id,prompt,delivery_state,final_status,"
                "created_ms,updated_ms) SELECT 'dispatch','alice','dispatch','digest',t.conversation_id,"
                "t.branch_id,t.id,m.id,?,'do work','delivered','completed',1,1 "
                "FROM turns t JOIN messages m ON m.turn_id=t.id WHERE t.id=? AND m.role='user'",
                (case.previous["session_id"], turn_id),
            )
        elif evidence in {"reconciliation", "archived reconciliation"}:
            return record_main_reconciliation(db, case.cid, turn_id)

    decided_ms = await store.call(record, write=True)
    if evidence == "archived reconciliation":
        assert await collect_runtime_history(store, stamp=decided_ms + RETENTION_MS + 1) == 1
    with pytest.raises(DomainError, match="PROJECT_MAIN_REPLACEMENT_REQUIRES_STOP"):
        await case.runtime.main_executions.configure("alice", case.cid, case.request)
    assert await store.call(lambda db: main_binding(db, "alice", case.cid)) == case.previous


@pytest.mark.parametrize("state", ["queued", "running"])
async def test_stopped_main_replacement_rejects_busy_inactive_branch(
    wake_runtime, store, monkeypatch, state
):
    case = await setup_stopped_replacement(wake_runtime, store, monkeypatch, latest_turn=True)
    runtime, cid = case.runtime, case.cid
    created_ms = case.previous["created_ms"]
    turn_id = await record_stopped_main_turn(runtime, store, cid, "inactive-work", created_ms)

    def move_to_inactive_branch(db):
        db.execute(
            "INSERT INTO branches(id,conversation_id,created_ms) VALUES('inactive',?,?)",
            (cid, created_ms),
        )
        db.execute("UPDATE messages SET branch_id='inactive' WHERE turn_id=?", (turn_id,))
        db.execute(
            "UPDATE turns SET branch_id='inactive',state=?,finished_ms=NULL WHERE id=?",
            (state, turn_id),
        )

    await store.call(move_to_inactive_branch, write=True)
    with pytest.raises(DomainError, match="MAIN_BUSY"):
        await runtime.main_executions.configure("alice", cid, case.request)
    assert await store.call(lambda db: main_binding(db, "alice", cid)) == case.previous


@pytest.mark.parametrize("proof_change", [None, "unrelated", "route", "digest", "provider", "time"])
async def test_project_main_recovers_only_its_proven_context_rejection(
    wake_runtime, store, monkeypatch, proof_change
):
    runtime, main, spec, original, _ = await setup_main(wake_runtime, monkeypatch)
    cid = main["id"]
    await runtime.main_executions.configure("alice", cid, spec)
    replacement = prepared("fresh-main", session="fresh-session")
    launches = []
    refusal = {"code": "CLAUDE_COMPACTION_INPUT_REJECTED", "stopEvidenceSha256": "c" * 64}

    async def command(sub, *args, **kwargs):
        if sub == "prepared" and args == ("--key", original["launchKey"]):
            proof = {**copy.deepcopy(original), "contextRejection": refusal}
            if proof_change == "provider":
                proof["sessionBinding"]["providerConversationId"] = "different"
            return proof
        if sub == "prepared" and args == ("--key", replacement["launchKey"]):
            return copy.deepcopy(replacement)
        assert sub == "launch"
        sent = kwargs["spec"]
        launches.append(sent)
        old = sent["sessionId"] == original["sessionId"]
        proof = original if old else replacement
        result = stopped(
            {"session_id": proof["sessionId"], "binding": proof["sessionBinding"]},
            state="failed" if old else "succeeded",
        )
        if old:
            result["result"]["errorCode"] = refusal["code"]
            refusal["launchKey"] = sent["key"]
        return result

    runtime.main_executions.executor.command = command
    await runtime.start()
    first = await runtime.chat.submit("alice", cid, "context-too-large", "Keep coordinating")

    def failed_turn(db):
        return row(
            db, "SELECT finished_ms FROM turns WHERE id=? AND state='failed'", (first["turnId"],)
        )

    await until(store, failed_turn)
    failed = await store.call(failed_turn)
    request = {
        **spec,
        "commandKey": "recover-main",
        "expectedGeneration": 1,
        "preparedLaunchKey": replacement["launchKey"],
        "recoverFromLaunchKey": refusal["launchKey"],
    }
    refusal["finishedMs"] = failed["finished_ms"]
    if proof_change == "time":
        refusal["finishedMs"] += 1
    elif proof_change == "unrelated":
        refusal["launchKey"] = f"project-main:{'a' * 32}:{'b' * 24}"
    elif proof_change == "route":
        refusal["code"] = "CLAUDE_COMPACTION_FAILED"
    elif proof_change == "digest":
        refusal["stopEvidenceSha256"] = "invalid"

    if proof_change is None:
        runtime.settings.updating = True
        following = await runtime.chat.submit(
            "alice", cid, "resume-main", "Continue the original team"
        )
        assert await store.call(
            lambda db: row(db, "SELECT state FROM turns WHERE id=?", (following["turnId"],))
        ) == {"state": "queued"}
    before = (await runtime.conversations.messages("alice", cid))["messages"]
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        url = f"/v1/conversations/{cid}/execution"
        response = await client.put(url, json=request)
        if proof_change is not None:
            assert response.status_code == 409, response.text
            assert (await client.get(url)).json()["data"]["generation"] == 1
            assert len(launches) == 1
            return
        assert response.status_code == 200, response.text
        assert response.json()["data"] == {
            "conversationId": cid,
            "projectId": "project",
            "generation": 2,
            "executor": "claude",
            "model": "free",
            "sessionId": replacement["sessionId"],
        }
        assert (await client.put(url, json=request)).json() == response.json()
    assert (await runtime.conversations.messages("alice", cid))["messages"] == before
    assert await store.call(
        lambda db: [
            tuple(record)
            for record in db.execute(
                "SELECT generation,session_id FROM coordinator_providers "
                "WHERE conversation_id=? ORDER BY generation",
                (cid,),
            )
        ]
    ) == [(1, original["sessionId"]), (2, replacement["sessionId"])]
    assert len(launches) == 1
    runtime.settings.updating = False
    runtime.wakeup.set()
    await until(
        store,
        lambda db: row(
            db, "SELECT id FROM turns WHERE id=? AND state='completed'", (following["turnId"],)
        ),
    )
    assert [sent["sessionId"] for sent in launches] == [
        original["sessionId"],
        replacement["sessionId"],
    ]


async def test_group_chat_reaches_same_bound_main_and_native_provider(
    wake_runtime, store, monkeypatch
):
    runtime, main, spec, _, calls = await setup_main(wake_runtime, monkeypatch)
    await runtime.main_executions.configure("alice", main["id"], spec)
    group = await runtime.swarms.create(
        "alice",
        {
            "commandKey": "group",
            "name": "Original team",
            "goal": "Coordinate original members",
            "mainConversationId": main["id"],
            "target": {"kind": "project", "projectId": "project"},
        },
    )
    await runtime.swarms.control(
        "alice",
        group["id"],
        {"commandKey": "pause", "expectedRevision": group["revision"], "action": "pause"},
    )
    runtime.loop.require_final_tool = True
    await runtime.start()
    delivery = await runtime.swarms.send(
        "alice",
        group["id"],
        {"commandKey": "group-message", "text": "@main Review our existing team"},
    )
    await until(
        store,
        lambda db: row(
            db,
            "SELECT id FROM turns WHERE id=? AND conversation_id=? AND state='completed'",
            (delivery["turnId"], main["id"]),
        ),
    )
    launches = [
        c
        for c in calls
        if c[0] == "launch"
        and c[2]["spec"]["key"].startswith("project-main:" + delivery["turnId"] + ":")
    ]
    assert len(launches) == 1 and launches[0][2]["spec"]["sessionId"] == "native-session"
    assert "@main Review our existing team" in launches[0][2]["spec"]["prompt"]
    assert (await runtime.swarms.snapshot("alice", group["id"], include_memory=False))[
        "mainConversationId"
    ] == main["id"]


@pytest.mark.parametrize("change", [None, "profile", "source", "unknown", "wrong-turn"])
async def test_main_adopts_same_provider_after_proven_recovery(
    wake_runtime, store, monkeypatch, change
):
    runtime, main, spec, original, _ = await setup_main(wake_runtime, monkeypatch)
    cid = main["id"]
    original["sessionBinding"].update(
        providerHome="/profile", providerHomeProof="profile-proof", providerHomeExplicit=False
    )
    await runtime.main_executions.configure("alice", cid, spec)
    source = await runtime.chat.submit("alice", cid, "failed-input", "Continue yesterday's review")
    turn_id = source["turnId"]
    await store.call(
        lambda db: (
            db.execute("UPDATE turns SET state='failed' WHERE id=?", (turn_id,)),
            db.execute("UPDATE jobs SET state='failed' WHERE aggregate_id=?", (turn_id,)),
        ),
        write=True,
    )
    group = await runtime.swarms.create(
        "alice",
        {
            "commandKey": "original-team",
            "name": "Original team",
            "goal": "Coordinate original members",
            "mainConversationId": cid,
            "target": {"kind": "project", "projectId": "project"},
        },
    )
    recovery_source = f"project-main:{'f' * 32 if change == 'wrong-turn' else turn_id}:{'b' * 24}"
    recovered = prepared("recovered-main", session="recovered-session", model="gateway-vision")
    recovered["recoveredFrom"] = "unrelated-turn" if change == "source" else recovery_source
    recovered["sessionBinding"].update(
        providerConversationId=original["sessionBinding"]["providerConversationId"],
        providerHome="/other-profile" if change == "profile" else "/profile",
        providerHomeProof="profile-proof",
        providerHomeExplicit=False,
    )
    launches = []

    async def command(sub, *args, **kwargs):
        if sub == "prepared":
            assert args == ("--key", recovered["launchKey"])
            return copy.deepcopy(recovered)
        if sub == "status":
            assert args == ("--key", recovery_source)
            return {
                "state": "failed",
                **stopped(
                    {"session_id": original["sessionId"], "binding": original["sessionBinding"]},
                    state="failed",
                    known=change != "unknown",
                ),
            }
        assert sub == "launch"
        launches.append(kwargs["spec"])
        return stopped(
            {"session_id": recovered["sessionId"], "binding": recovered["sessionBinding"]}
        )

    runtime.main_executions.executor.command = command
    request = {
        **spec,
        "commandKey": "adopt-recovered-main",
        "expectedGeneration": 1,
        "model": recovered["configuredModel"],
        "preparedLaunchKey": recovered["launchKey"],
        "recoverProviderFromLaunchKey": recovery_source,
    }
    before = (await runtime.conversations.messages("alice", cid))["messages"]
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        url = f"/v1/conversations/{cid}/execution"
        response = await client.put(url, json=request)
        if change is not None:
            assert response.status_code == 409, response.text
            assert (await client.get(url)).json()["data"]["generation"] == 1
            assert not launches
            return
        assert response.status_code == 200, response.text
        assert response.json()["data"] == {
            "conversationId": cid,
            "projectId": "project",
            "generation": 2,
            "executor": "claude",
            "model": recovered["configuredModel"],
            "sessionId": recovered["sessionId"],
        }
        assert (await client.put(url, json=request)).json() == response.json()
    assert (await runtime.conversations.messages("alice", cid))["messages"] == before
    assert not (await runtime.swarms.snapshot("alice", group["id"], include_memory=False))["paused"]
    assert await store.call(
        lambda db: [
            tuple(item)
            for item in db.execute(
                "SELECT generation,session_id,provider_id FROM coordinator_providers "
                "WHERE conversation_id=? ORDER BY generation",
                (cid,),
            )
        ]
    ) == [
        (1, original["sessionId"], original["sessionBinding"]["providerConversationId"]),
        (2, recovered["sessionId"], original["sessionBinding"]["providerConversationId"]),
    ]
    await runtime.start()
    follow = await runtime.swarms.send(
        "alice", group["id"], {"commandKey": "follow-recovery", "text": "@main Confirm the history"}
    )
    await until(
        store,
        lambda db: row(
            db, "SELECT id FROM turns WHERE id=? AND state='completed'", (follow["turnId"],)
        ),
    )
    sent = next(item for item in launches if follow["turnId"] in item["key"])
    assert (
        sent["sessionId"] == recovered["sessionId"]
        and sent["preparedFrom"] == recovered["launchKey"]
    )
    [listed] = await runtime.swarms.list("alice")
    assert listed["id"] == group["id"]
    assert set(listed["sessionIds"]) == {original["sessionId"], recovered["sessionId"]}
    assert not await runtime.swarms.list("bob")


def test_provider_recovery_schema_preserves_existing_bindings_and_exclusive_ownership():
    with sqlite3.connect(":memory:") as db:
        db.execute("PRAGMA foreign_keys=ON")
        db.executescript(
            "CREATE TABLE project_okr_mains (owner_id TEXT,project_id TEXT,conversation_id TEXT);"
            "INSERT INTO project_okr_mains VALUES ('alice','project','main'),('bob','other','another');"
            + schema_file("0032_project_main_providers.sql")
        )
        insert = "INSERT INTO project_okr_main_providers VALUES (?,?,?,?,?,?,?,?,?,?,?)"
        original = (
            "alice",
            "project",
            "main",
            1,
            "claude",
            "free",
            "old",
            "old",
            "provider",
            "{}",
            1,
        )
        db.execute(insert, original)
        db.executescript(schema_file("0034_project_main_provider_recovery.sql"))
        assert db.execute("SELECT * FROM project_okr_main_providers").fetchone() == original
        db.execute(insert, (*original[:3], 2, "claude", "vision", "new", "new", *original[8:]))
        with pytest.raises(
            sqlite3.IntegrityError, match="PROJECT_MAIN_PROVIDER_OWNERSHIP_CONFLICT"
        ):
            db.execute(
                insert,
                (
                    "bob",
                    "other",
                    "another",
                    1,
                    "claude",
                    "vision",
                    "foreign",
                    "foreign",
                    *original[8:],
                ),
            )
        assert db.execute("PRAGMA foreign_key_check").fetchall() == []


async def test_native_provider_cannot_be_reused_by_another_project(wake_runtime, monkeypatch):
    runtime, main, spec, _, _ = await setup_main(wake_runtime, monkeypatch)
    await runtime.main_executions.configure("alice", main["id"], spec)
    other = await open_main(runtime.conversations, "alice", "other-project")

    async def workspace(self, project):
        return {"directory": "/project"}

    monkeypatch.setattr(TargetDirectory, "project_workspace", workspace)
    with pytest.raises(DomainError, match="SWARM_PROVIDER_ALREADY_BOUND"):
        await runtime.main_executions.configure(
            "alice",
            other["id"],
            {**spec, "commandKey": "other-binding", "projectId": "other-project"},
        )


async def test_project_model_commands_never_write_home_model_settings(wake_runtime, monkeypatch):
    runtime, main, spec, _, _ = await setup_main(wake_runtime, monkeypatch)
    await runtime.main_executions.configure("alice", main["id"], spec)
    writes = []

    async def save(owner, value):
        writes.append(value)
        return {"main": value["main"]}

    monkeypatch.setattr(runtime.model_settings, "save", save)
    for command in ["/model", "/model free", "/model roami-claude/free"]:
        result = await runtime.chat.submit("alice", main["id"], command, command)
        assert result == {
            "kind": "model",
            "model": "free",
            "executor": "claude",
            "conversationId": main["id"],
        }
    with pytest.raises(DomainError, match="PROJECT_MAIN_MODEL_CONFLICT"):
        await runtime.chat.submit("alice", main["id"], "other-model", "/model paid")
    with pytest.raises(DomainError, match="PROJECT_MAIN_NATIVE_COMMAND_REQUIRED"):
        await runtime.chat.submit("alice", main["id"], "compact", "/compact")
    status = await runtime.chat.status("alice", main["id"])
    assert status["model"] == "free" and status["executor"] == "claude"
    assert status["sessionId"] == "native-session" and not writes
    home = await runtime.conversations.main("alice")
    with pytest.raises(DomainError, match="MODEL_SETTINGS_FORBIDDEN"):
        await runtime.chat.submit("alice", home["id"], "home-model", "/model homepage-model")
    local_home = await runtime.conversations.main("local")
    await runtime.chat.submit("local", local_home["id"], "home-model", "/model homepage-model")
    assert writes == [{"main": {"model": "homepage-model", "reasoningEffort": None}}]


@pytest.mark.parametrize("scheduled", [False, True])
async def test_bound_main_admission_does_not_require_home_model(
    wake_runtime, monkeypatch, scheduled
):
    runtime, main, spec, _, _ = await setup_main(wake_runtime, monkeypatch)
    await runtime.main_executions.configure("alice", main["id"], spec)
    runtime.chat.model.model = ""
    result = (
        await wake_project(
            runtime.chat, "alice", main["id"], "project", "wake", "Continue the team"
        )
        if scheduled
        else await runtime.chat.submit("alice", main["id"], "direct", "Continue the team")
    )
    assert result["kind"] == "message"
