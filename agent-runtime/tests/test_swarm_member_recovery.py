import copy
import json

import httpx
import pytest
from swarm_socket_fixtures import host_transport
from test_swarm_member_model_selection import member_with_review
from test_swarm_provider_generations import prepared

from roami_agent.app import create_app
from roami_agent.dispatch.swarm_provider_generations import bind_prepared_member
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.storage.database import row

pytest_plugins = ["test_swarm_delegations"]


@pytest.mark.parametrize("variant", ["current", "unsubmitted", "prepared-successor"])
async def test_original_member_recovery_preserves_a_stopped_run_and_continues_its_task(
    delegated_team, monkeypatch, variant
):
    unsubmitted = variant == "unsubmitted"
    prepared_successor = variant == "prepared-successor"
    runtime, team, member, selection = await member_with_review(delegated_team, monkeypatch)
    spec = {**selection, "commandKey": "recover-role", "preparedLaunchKey": "recovered-role"}
    tid, rid = spec["taskId"], spec["expectedRunId"]

    def original(db):
        prior = row(db, "SELECT binding_json FROM swarm_member_provider_generations")
        binding = {
            **json.loads(prior["binding_json"]),
            "providerHome": "/project/claude",
            "providerHomeProof": "same-home",
        }
        db.execute(
            "UPDATE swarm_member_provider_generations SET binding_json=?", (json.dumps(binding),)
        )
        run = row(db, "SELECT * FROM task_attempts WHERE id=?", (rid,))
        if unsubmitted:
            db.execute(
                "UPDATE tasks SET revision=2,state='failed',"
                "intent_json=json_set(intent_json,'$.continuation.providerRunId',?) WHERE id=?",
                (rid, tid),
            )
            db.execute(
                "INSERT INTO task_attempts(id,task_id,task_revision,attempt_no,executor_kind,"
                "launch_id,state,result_json,lease_epoch,finished_ms) "
                "VALUES('unsubmitted',?,2,?,'cli','unsubmitted-launch','failed',?,1,2)",
                (
                    tid,
                    run["attempt_no"] + 1,
                    json.dumps({"state": "failed", "summary": "CODING_EXECUTOR_NOT_STARTED"}),
                ),
            )
        return binding, run

    old_binding, old_run = await runtime.db.call(original, write=True)
    source_key = old_run["launch_id"]
    source_session = old_run["session_id"]
    if prepared_successor:
        successor = prepared(
            "prepared-successor", session="successor-session", model=spec["expectedModel"]
        )
        successor["sessionBinding"].update(
            providerHome=old_binding["providerHome"],
            providerHomeProof=old_binding["providerHomeProof"],
        )

        def bind_successor(db):
            db.execute(
                "UPDATE swarm_members SET execution_generation=3 WHERE id=?", (member["id"],)
            )
            bind_prepared_member(db, {"owner_id": "alice", "id": team["id"]}, member, 3, successor)
            db.execute("UPDATE swarm_work_items SET execution_generation=3 WHERE task_id=?", (tid,))

        await runtime.db.call(bind_successor, write=True)
        source_key, source_session = successor["launchKey"], successor["sessionId"]
        old_binding = successor["sessionBinding"]
        spec["expectedGeneration"] = 3
    if unsubmitted:
        spec.update(expectedRunId="unsubmitted", expectedTaskRevision=2)
    later = {"state": "not_started"}
    recovery = prepared("recovered-role", session="replacement-session", model=spec["model"])
    recovery.update(recoveredFrom=source_key)
    recovery["sessionBinding"].update(
        providerHome=old_binding["providerHome"], providerHomeProof=old_binding["providerHomeProof"]
    )
    status = {
        "session": source_session,
        "sessionBinding": old_binding,
        "state": old_run["state"],
        "result": json.loads(old_run["result_json"]),
    }
    reads = []

    async def command(self, verb, *args):
        reads.append((verb, *args))
        if verb == "prepared":
            assert args == ("--key", recovery["launchKey"])
            return copy.deepcopy(recovery)
        if unsubmitted and verb == "status" and args == ("--key", "unsubmitted-launch"):
            return copy.deepcopy(later)
        assert verb == "status" and args == ("--key", source_key)
        return copy.deepcopy(status)

    monkeypatch.setattr(CodingExecutor, "command", command)
    path = f"/v1/swarms/{team['id']}/members/{member['id']}/execution"
    async with httpx.AsyncClient(
        transport=host_transport(create_app, runtime),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        assert (
            await client.put(path, json=spec, headers={"X-Roami-Owner": "bob"})
        ).status_code == 404
        assert (await client.put(path, json={**spec, "expectedRunId": "stale"})).status_code == 409
        assert not reads
        if prepared_successor:
            await runtime.db.call(
                lambda db: db.execute(
                    "UPDATE task_attempts SET agent_conversation_id='other-provider' WHERE id=?",
                    (rid,),
                ),
                write=True,
            )
            assert (await client.put(path, json=spec)).status_code == 409
            assert not reads
            await runtime.db.call(
                lambda db: db.execute(
                    "UPDATE task_attempts SET agent_conversation_id=? WHERE id=?",
                    (old_run["agent_conversation_id"], rid),
                ),
                write=True,
            )
        expected_provider = recovery["sessionBinding"]["providerConversationId"]
        recovery["sessionBinding"]["providerConversationId"] = "another-provider"
        assert (await client.put(path, json=spec)).status_code == 409
        recovery["sessionBinding"]["providerConversationId"] = expected_provider
        status["result"]["outcomeKnown"] = False
        assert (await client.put(path, json=spec)).status_code == 409
        status["result"]["outcomeKnown"] = True
        if unsubmitted:
            later["state"] = "running"
            assert (await client.put(path, json=spec)).status_code == 409
            later["state"] = "not_started"
        updated = await client.put(path, json=spec)
        assert updated.status_code == 200, updated.text
        assert updated.json()["data"]["sessionId"] == "replacement-session"
        assert updated.json()["data"]["generation"] == spec["expectedGeneration"] + 1
        count = len(reads)
        assert (await client.put(path, json=spec)).json() == updated.json()
        assert len(reads) == count

    current = await runtime.swarms.snapshot("alice", team["id"], include_memory=False)
    assert current["paused"] is False
    assert current["members"][0]["provider"]["generation"] == spec["expectedGeneration"] + 1
    assert current["work"][0]["task_id"] == tid
    assert (
        await runtime.db.call(lambda db: row(db, "SELECT * FROM task_attempts WHERE id=?", (rid,)))
        == old_run
    )
    revision = spec["expectedTaskRevision"]
    await runtime.tasks.revisions.request(
        "alice", tid, "Finish existing work", revision, "continue"
    )
    await runtime.tasks.revisions.advance()
    next_task = await runtime.db.call(lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (tid,)))
    assert next_task["revision"] == revision + 1
    intent = json.loads(next_task["intent_json"])
    assert intent["target"] == {
        "kind": "session",
        "sessionId": "replacement-session",
        "nodeId": "local",
        "providerLaunchKey": "recovered-role",
    }
    assert intent["model"] == spec["model"]
