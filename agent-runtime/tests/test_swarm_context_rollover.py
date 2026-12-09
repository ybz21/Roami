import copy
import json

import httpx
import pytest
from swarm_socket_fixtures import host_transport
from test_swarm_delegations import finish
from test_swarm_member_model_selection import member_with_review
from test_swarm_provider_generations import prepared

from roami_agent.app import create_app
from roami_agent.dispatch.swarm_context_rollover import with_handoff
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row

pytest_plugins = ["test_swarm_delegations"]


@pytest.mark.parametrize(
    "executor", ["claude", "codex", "antigravity", "pi", "opencode", "custom-cli"]
)
async def test_handoff_rejects_inflight_fenced_and_stale_bindings_then_cas(
    delegated_team, monkeypatch, executor
):
    runtime, team, member, selection = await member_with_review(delegated_team, monkeypatch)
    await finish(runtime, delegated_team[4])
    spec = {key: value for key, value in selection.items() if key != "model"}
    spec.update(commandKey="rollover-role", preparedLaunchKey="fresh-role")
    task_id, run_id = spec["taskId"], spec["expectedRunId"]

    def fixture(db):
        db.execute("UPDATE swarm_members SET executor=? WHERE id=?", (executor, member["id"]))
        db.execute("UPDATE swarm_work_items SET executor=? WHERE task_id=?", (executor, task_id))
        db.execute(
            "UPDATE swarm_member_provider_generations SET executor=? WHERE member_id=?",
            (executor, member["id"]),
        )
        db.execute(
            "UPDATE tasks SET intent_json=json_set(intent_json,'$.executor',?) WHERE id=?",
            (executor, task_id),
        )
        run = row(db, "SELECT * FROM task_attempts WHERE id=?", (run_id,))
        original = row(
            db, "SELECT * FROM swarm_member_provider_generations WHERE member_id=?", (member["id"],)
        )
        return run, original

    run, original = await runtime.db.call(fixture, write=True)
    native = executor != "custom-cli"
    fresh = prepared("fresh-role", session="new-session")
    fresh.update(completedLaunchKey="fresh-role", executor=executor)
    fresh["sessionBinding"]["providerConversationId"] = "new-provider"
    before = {
        "session": original["session_id"],
        "sessionBinding": json.loads(original["binding_json"]),
        "state": run["state"],
        "result": json.loads(run["result_json"]),
    }
    tail = {"start": 100, "end": 320, "sha256": "a" * 64, "text": "Provider tail excerpt"}
    if native:
        before["contextTail"] = tail
    reads = []
    busy, race = False, False

    async def command(self, verb, *args):
        reads.append((verb, *args))
        if verb == "prepared" and args[1] == original["launch_key"]:
            return {"completedLaunchKey": run["launch_id"], "sessionId": original["session_id"]}
        if verb == "prepared":
            assert args == ("--key", "fresh-role", "--require-free-workspace")
            if busy:
                raise DomainError("WORKSPACE_OUTCOME_UNKNOWN", 409)
            if race:
                await runtime.db.call(
                    lambda db: db.execute(
                        "UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (team["id"],)
                    ),
                    write=True,
                )
            return copy.deepcopy(fresh)
        assert verb == "status" and args == (
            "--key",
            run["launch_id"],
            *(("--context-tail",) if native else ()),
        )
        return copy.deepcopy(before)

    monkeypatch.setattr(CodingExecutor, "command", command)
    path = f"/v1/swarms/{team['id']}/members/{member['id']}/context-rollover"
    async with httpx.AsyncClient(
        transport=host_transport(create_app, runtime),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        assert (
            await client.post(path, json=spec, headers={"X-Roami-Owner": "bob"})
        ).status_code == 404
        await runtime.db.call(
            lambda db: db.execute("UPDATE tasks SET state='running' WHERE id=?", (task_id,)),
            write=True,
        )
        stopped = await client.post(path, json=spec)
        assert stopped.status_code == 409 and not reads
        await runtime.db.call(
            lambda db: db.execute("UPDATE tasks SET state='waiting_user' WHERE id=?", (task_id,)),
            write=True,
        )

        before["result"]["inputStopped"] = False
        stop = await client.post(path, json=spec)
        assert stop.status_code == 409 and "ROLLOVER_STOP_UNCONFIRMED" in stop.text
        before["result"]["inputStopped"] = True
        busy = True
        assert "WORKSPACE_OUTCOME_UNKNOWN" in (await client.post(path, json=spec)).text
        busy, race = False, True
        stale = await client.post(path, json=spec)
        assert stale.status_code == 409 and "ROLLOVER_BINDING_CHANGED" in stale.text
        race = False

        data = await client.post(path, json=spec)
        assert data.status_code == 200, data.text
        result = data.json()["data"]
        assert result["generation"] == 3 and result["sessionId"] == "new-session"
        assert result["evidenceLevel"] == ("provider_transcript_tail" if native else "summary_only")
        observed = len(reads)
        assert (await client.post(path, json=spec)).json() == data.json() and len(reads) == observed

    async def read(statement, *values):
        return await runtime.db.call(lambda db: row(db, statement, values))

    assert await read("SELECT * FROM task_attempts WHERE id=?", run_id) == run
    assert await read(
        "SELECT rollover_generations FROM swarm_member_health WHERE member_id=?", member["id"]
    ) == {"rollover_generations": 1}
    checkpoint = await read(
        "SELECT * FROM context_rollover_checkpoints WHERE member_id=?", member["id"]
    )
    assert checkpoint["evidence_level"] == result["evidenceLevel"]

    await runtime.tasks.revisions.request("alice", task_id, "Continue the verification", 1, "next")
    await runtime.tasks.revisions.advance()
    task = await read("SELECT * FROM tasks WHERE id=?", task_id)
    assert json.loads(task["intent_json"])["target"]["sessionId"] == "new-session"
    launch = {"sessionId": "new-session", "prompt": "Current request"}
    observer = CodingExecutor(runtime.db, runtime.swarms.settings)
    seeded = await with_handoff(observer, task, launch)
    assert ("Provider tail excerpt" if native else "Retained result") in seeded["prompt"]
    assert result["evidenceLevel"] in seeded["prompt"]

    if native:
        tail["sha256"] = "b" * 64
        with pytest.raises(DomainError, match="ROLLOVER_SOURCE_CHANGED"):
            await with_handoff(observer, task, launch)
        tail["sha256"] = "a" * 64
    source = json.loads(checkpoint["source_range"])["first"]
    await runtime.db.call(
        lambda db: db.execute(
            "UPDATE messages SET content_json=? WHERE id=?",
            (encoded({"text": "rewritten"}), source),
        ),
        write=True,
    )
    with pytest.raises(DomainError, match="ROLLOVER_SOURCE_CHANGED"):
        await with_handoff(observer, task, launch)
    await runtime.db.call(
        lambda db: db.execute(
            "DELETE FROM context_rollover_checkpoints WHERE id=?", (checkpoint["id"],)
        ),
        write=True,
    )
    with pytest.raises(DomainError, match="ROLLOVER_SOURCE_CHANGED"):
        await with_handoff(observer, task, launch)
