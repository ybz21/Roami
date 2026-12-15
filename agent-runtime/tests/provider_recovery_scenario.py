"""Recover the exact provider, including a proven preinput failure, on disposable servers."""

import asyncio
import hashlib
import json
import os
import sqlite3
import subprocess
import sys
from pathlib import Path
from types import SimpleNamespace

from test_runtime import ConversationModel, until

from roami_agent.conversation.transcript import Conversations
from roami_agent.coordinator.main import open_main
from roami_agent.coordinator.main_execution import main_binding
from roami_agent.dispatch.runner import TaskDispatcher
from roami_agent.dispatch.swarm_delegations import SwarmDelegations
from roami_agent.dispatch.swarm_provider_generations import bind_prepared_member
from roami_agent.dispatch.tasks import Tasks
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.protocol.serialization import encoded
from roami_agent.server.configuration import Settings
from roami_agent.storage.database import Database, row, rows
from roami_agent.storage.swarm_schedule_trigger import queue
from roami_okr.date_trigger import date_slot, trigger
from roami_okr.runtime import Runtime


async def main():
    binary, root = sys.argv[1], Path(sys.argv[2])
    bins = root / "bin"
    bins.mkdir()
    fixture = Path(__file__).with_name("persistent_provider.py")
    for kind in ["codex", "claude"]:
        script = bins / kind
        script.write_text(f"#!{sys.executable}\n" + fixture.read_text())
        script.chmod(0o700)
    transcripts = root / "provider-transcripts"
    os.environ.update(
        PATH=str(bins) + os.pathsep + os.environ["PATH"],
        CODEX_HOME=str(transcripts / "codex"),
        CLAUDE_CONFIG_DIR=str(transcripts / "claude"),
    )
    database = Database(root / "python/runtime.db", root / "python", managed=False)
    await database.open()
    tasks = Tasks(database, Conversations(database))
    executor = CodingExecutor(database, Settings(cli_bin=binary))
    dispatcher = TaskDispatcher(database, tasks, executor, None, None, asyncio.Event(), {})

    def cli(*args, spec=None):
        response = subprocess.run(
            [binary, *args],
            input=json.dumps(spec) if spec else None,
            text=True,
            capture_output=True,
            check=False,
        )
        if response.returncode:
            raise RuntimeError(response.stderr)
        return json.loads(response.stdout)

    async def observed(run, expected):
        async with asyncio.timeout(30):
            while True:
                status = cli("agent", "execution", "status", "--key", run["launch_id"])
                if status.get("result"):
                    assert status["state"] == expected, status
                    return status
                await asyncio.sleep(0.03)

    async def settle(task, run, status):
        await executor.record(task, run, status)
        await tasks.report(
            "alice", task["id"], run["id"], run["task_revision"], executor.result(status)
        )
        job = await database.call(
            lambda db: row(
                db,
                "SELECT * FROM jobs WHERE kind='task.verify' AND aggregate_id=? AND json_extract(payload_json,'$.runId')=?",
                (task["id"], run["id"]),
            )
        )
        await dispatcher.verify(job)
        current = await database.call(
            lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (task["id"],))
        )
        if current["state"] == "waiting_user":
            # Explicit fixture user acceptance is separate from the provider's report.
            await dispatcher.confirm(
                "alice", task["id"], True, revision=run["task_revision"], run_id=run["id"]
            )
        else:
            assert current["state"] == "failed", current

    async def next_round(task, text, revision):
        await tasks.revisions.request(
            "alice", task["id"], text, revision, f"revision-{revision + 1}-{task['id']}"
        )
        await tasks.revisions.advance()
        task = await database.call(
            lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (task["id"],))
        )
        run = await database.call(
            lambda db: row(
                db,
                "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
                (task["id"], revision + 1),
            )
        )
        assert task["revision"] == revision + 1
        result = await executor.run(task, run)
        assert result is None, result
        return task, run

    results = []
    try:
        for provider in ["codex", "claude"]:
            work = root / provider
            work.mkdir()
            cid = (await tasks.conversations.create("alice"))["id"]
            task = await tasks.create(
                "alice",
                cid,
                "Create initial reference",
                key=provider,
                executor=provider,
                target={"kind": "new_session", "directory": str(work)},
                record_intent=True,
            )
            run = await database.call(
                lambda db, task=task: row(
                    db, "SELECT * FROM task_attempts WHERE task_id=?", (task["id"],)
                )
            )
            assert await executor.run(task, run) is None
            original = await observed(run, "succeeded")
            await settle(task, run, original)
            sid = original["session"]
            assert original["sessionBinding"]["nativeProcessIdentity"], original
            provider_id = original["sessionBinding"]["providerConversationId"]
            assert (
                original["result"]["outcomeKnown"] is True
                and original["result"]["inputStopped"] is True
            )
            cli("session", "resolve", sid, "--strict", "--json")
            await asyncio.to_thread(
                subprocess.run,
                [binary, "session", "kill", sid, "--yes"],
                check=True,
                capture_output=True,
            )
            (work / "deny-restore.txt").touch()
            task, failed_run = await next_round(task, "Continue the original reference", 1)
            failed = await observed(failed_run, "failed")
            assert failed["result"]["executionStarted"] is False
            assert (
                failed["result"]["inputStopped"] is True
                and failed["result"]["outcomeKnown"] is True
            )
            await settle(task, failed_run, failed)
            (work / "deny-restore.txt").unlink()
            task, resumed_run = await next_round(
                task, "Retry after the temporary provider failure is resolved", 2
            )
            restored = await observed(resumed_run, "succeeded")
            assert restored["session"] != sid
            assert restored["sessionBinding"]["providerConversationId"] == provider_id
            assert restored["workspace"] == original["workspace"]
            with sqlite3.connect(f"file:{root}/database/meta.db?mode=ro", uri=True) as metadata:
                assert (
                    metadata.execute(
                        "SELECT restored_from FROM sessions WHERE id=?", (restored["session"],)
                    ).fetchone()[0]
                    == sid
                )
                assert (
                    metadata.execute("SELECT status FROM sessions WHERE id=?", (sid,)).fetchone()[0]
                    == "dead"
                )
            assert restored["result"]["summary"] == f"{provider}: retained context turn 2"
            await settle(task, resumed_run, restored)
            launch_dir = Path(os.environ["ROAMI_DATA"]) / "agents/executions"
            spec = json.loads(
                (
                    launch_dir
                    / hashlib.sha256(resumed_run["launch_id"].encode()).hexdigest()
                    / "spec.json"
                ).read_text()
            )
            replay = cli("agent", "execution", "launch", "--file", "-", spec=spec)
            assert replay["session"] == restored["session"]
            assert (work / "turn-count.txt").read_text() == "2"
            task, final_run = await next_round(task, "Review the preserved reference context", 3)
            final = await observed(final_run, "succeeded")
            assert final["session"] == restored["session"]
            assert final["sessionBinding"]["providerConversationId"] == provider_id
            assert final["workspace"] == original["workspace"]
            assert final["result"]["summary"] == f"{provider}: retained context turn 3"
            await settle(task, final_run, final)
            cli("agent", "execution", "close", "--key", final_run["launch_id"])
            results.append(
                {
                    "provider": provider,
                    "originalContext": provider_id,
                    "physicalSessionChangedOnce": True,
                    "providerTurns": 3,
                    "taskRevisions": 4,
                    "preinputFailureRetainedContext": True,
                    "sameWorkspace": True,
                    "replayDidNotExecute": True,
                }
            )
        await restore_scheduled_team(database, executor, root)
        print(json.dumps(results), flush=True)
        print("provider recovery scenario passed", flush=True)
    finally:
        await database.close()


async def restore_scheduled_team(database, executor, root):
    runtime = Runtime(database, ConversationModel(), executor=executor)
    runtime.settings.workers = 0
    # This part of the fixture exercises legacy in-turn recovery at its original entry point.
    runtime.scheduler.preflight = None
    runtime.goal_reconciler.preflight = None
    runtime.memory_jobs.model = SimpleNamespace(model="")
    runtime.memory_jobs.fallback_models = tuple
    owner = "team-owner"

    async def prepare(role, kind):
        workdir = root / f"team-{role}"
        workdir.mkdir()
        await executor.command(
            "launch",
            "--file",
            "-",
            spec={
                "key": role,
                "executor": kind,
                "directory": str(workdir),
                "persistent": True,
                "model": "fixture-model",
                "permission": "auto",
                "prompt": "Prepare fixture",
            },
        )
        async with asyncio.timeout(20):
            while not (await executor.command("status", "--key", role)).get("result"):
                await asyncio.sleep(0.03)
        proof = await executor.command("prepared", "--key", role)
        return workdir, proof

    async def kill(session):
        await asyncio.to_thread(
            subprocess.run,
            [executor.settings.cli_bin, "session", "kill", session, "--yes"],
            check=True,
            capture_output=True,
        )

    try:
        main_dir, main_proof = await prepare("main-original", "codex")
        member_dir, member_proof = await prepare("member-original", "claude")
        main = await open_main(runtime.conversations, owner, "team-project")
        cid = main["id"]
        literal = "Continue the established work each day and retain the team's original state."
        accepted = await runtime.conversations.accept(owner, cid, "team-goal-source", literal)
        source_job = await database.call(
            lambda db: row(
                db,
                "SELECT * FROM jobs WHERE kind='turn.run' AND aggregate_id=?",
                (accepted["turnId"],),
            )
        )
        source_turn = await runtime.mailbox.claim(source_job)
        binding = {"conversation": cid, "turnId": source_turn["id"]}
        team = await runtime.swarms.create(
            owner,
            {
                "name": "Provider recovery team",
                "goal": literal,
                "mainConversationId": cid,
                "target": {"kind": "project", "projectId": "team-project"},
                "commandKey": "create",
            },
            binding=binding,
        )
        await runtime.swarms.register_members(
            owner,
            team["id"],
            {
                "commandKey": "register",
                "expectedRevision": 1,
                "members": [
                    {
                        "name": "Research",
                        "executor": "claude",
                        "model": "fixture-model",
                        "duty": "Research facts",
                    }
                ],
            },
        )
        member = (await runtime.swarms.snapshot(owner, team["id"], include_memory=False))[
            "members"
        ][0]
        goal = await SwarmDelegations(database).enable(
            owner,
            team["id"],
            {
                "commandKey": "goal",
                "expectedDelegationRevision": 0,
                "sourceQuote": literal,
                "memberIds": [member["id"]],
            },
            binding=binding,
        )

        def bind_initial(db):
            proof = main_proof["sessionBinding"]
            db.execute(
                "INSERT INTO coordinator_providers VALUES(?,?,?,?,?,?,?,?,?,?)",
                (
                    owner,
                    cid,
                    1,
                    "codex",
                    "fixture-model",
                    "main-original",
                    main_proof["sessionId"],
                    proof["providerConversationId"],
                    encoded(proof),
                    1,
                ),
            )
            team_row = row(db, "SELECT * FROM swarm_groups WHERE id=?", (team["id"],))
            db.execute(
                "UPDATE swarm_members SET model=? WHERE id=?", ("fixture-model", member["id"])
            )
            bind_prepared_member(db, team_row, member, 1, member_proof)

        await database.call(bind_initial, write=True)
        started = await runtime.journal.start(source_turn)
        await runtime.journal.finish(
            source_turn, started, "Goal recorded", [], None, 1, final=True, completion=None
        )
        await database.call(
            lambda db: db.execute("UPDATE jobs SET state='done' WHERE id=?", (source_job["id"],)),
            write=True,
        )
        original_provider = main_proof["sessionBinding"]["providerConversationId"]
        last_key = "main-settled-continuation"
        await executor.command(
            "launch",
            "--file",
            "-",
            spec={
                "key": last_key,
                "executor": "codex",
                "persistent": True,
                "sessionId": main_proof["sessionId"],
                "preparedFrom": "main-original",
                "prompt": "Retain these additional facts",
            },
        )
        async with asyncio.timeout(20):
            while not (await executor.command("status", "--key", last_key)).get("result"):
                await asyncio.sleep(0.03)
        assert (await executor.command("status", "--key", last_key))["state"] == "succeeded"
        await kill(main_proof["sessionId"])

        async def wait_for_exit(session_id):
            async with asyncio.timeout(10):
                while True:
                    live = await asyncio.to_thread(
                        subprocess.run,
                        [executor.settings.cli_bin, "session", "ls", "--live", "--json"],
                        check=True,
                        capture_output=True,
                    )
                    if not any(item["id"] == session_id for item in json.loads(live.stdout)):
                        return
                    await asyncio.sleep(0.03)

        async def wait_result(key):
            async with asyncio.timeout(20):
                while True:
                    receipt = await executor.command("status", "--key", key)
                    if receipt.get("result"):
                        return receipt
                    await asyncio.sleep(0.03)

        stale_key = "previous-operator-recovery"
        manual = {
            "key": stale_key,
            "executor": "codex",
            "persistent": True,
            "sessionId": main_proof["sessionId"],
            "resumeProviderId": original_provider,
            "resumeFrom": last_key,
            "restoreBinding": True,
            "title": "Previous recovery",
            "model": "fixture-model",
            "prompt": "Confirm the resumed session is ready",
            "timeoutSeconds": 60,
        }
        (main_dir / "deny-restore.txt").touch()
        await executor.command("launch", "--file", "-", spec=manual)
        stale = await wait_result(stale_key)
        assert stale["result"]["executionStarted"] is False
        await wait_for_exit(stale["session"])
        await runtime.start()

        async def wake(slot, expected):
            job = await database.call(
                lambda db: queue(
                    db,
                    owner,
                    team["id"],
                    goal["delegationId"],
                    trigger(date_slot(goal["delegationId"], timezone="UTC", slot=slot)),
                ),
                write=True,
            )
            runtime.wakeup.set()

            def finished(db):
                return row(
                    db,
                    "SELECT t.id,t.state FROM jobs j JOIN turns t ON t.id=json_extract(j.payload_json,'$.turnId') "
                    "WHERE j.id=? AND t.state IN ('completed','failed','interrupted')",
                    (job["jobId"],),
                )

            await until(database, finished, timeout=35)
            turn = await database.call(finished)
            if turn["state"] != expected:
                trace = await database.call(
                    lambda db: rows(
                        db,
                        "SELECT kind,payload_json FROM events WHERE turn_id=? ORDER BY id",
                        (turn["id"],),
                    )
                )
                raise AssertionError((turn, trace))
            return turn["id"]

        await wake("preinput-failure", "failed")
        retry_key = "native-restore:" + hashlib.sha256(stale_key.encode()).hexdigest()
        refused = await wait_result(retry_key)
        assert refused["state"] == "failed"
        result = refused["result"]
        assert result["executionStarted"] is False
        assert result["inputStopped"] is True and result["outcomeKnown"] is True
        assert result["exitCodeSource"] == "not_started"
        assert not refused.get("sessionBinding")
        assert (main_dir / "turn-count.txt").read_text() == "2"
        await wait_for_exit(refused["session"])
        (main_dir / "deny-restore.txt").unlink()

        prepared_key = "previous-operator-recovery-completed"
        launched = await executor.command(
            "launch", "--file", "-", spec={**manual, "key": prepared_key}
        )
        prepared_key = launched["recoveryLaunchKey"]
        prepared = await wait_result(prepared_key)
        assert prepared["state"] == "succeeded"
        assert (main_dir / "turn-count.txt").read_text() == "3"

        done = await wake("morning", "completed")
        recovered = await database.call(lambda db: main_binding(db, owner, cid))
        assert recovered["generation"] == 2
        assert recovered["launch_key"] == prepared_key
        assert recovered["session_id"] == prepared["session"]
        assert recovered["provider_id"] == main_proof["sessionBinding"]["providerConversationId"]
        assert recovered["session_id"] != main_proof["sessionId"]
        assert (main_dir / "turn-count.txt").read_text() == "4"
        assert (await runtime.conversations.messages(owner, cid))["messages"][-1]["content"][
            "text"
        ].endswith("turn 4")
        print(
            "scheduled recovery advanced a proven preinput claim and adopted the prior ready session without replay",
            flush=True,
        )

        async def memory(*args):
            return {"content": "Source memory"}

        runtime.swarms.memory_read = memory
        revision = (await runtime.swarms.snapshot(owner, team["id"], include_memory=False))[
            "revision"
        ]
        await runtime.swarms.plan(
            owner,
            team["id"],
            {
                "commandKey": "member-work",
                "expectedRevision": revision,
                "items": [
                    {
                        "memberId": member["id"],
                        "member": "Research",
                        "executor": "claude",
                        "title": "Review evidence",
                        "goal": "Read the original facts",
                        "acceptance": "Report evidence",
                    }
                ],
            },
        )
        await kill(member_proof["sessionId"])

        async def probe_fixture(route):
            assert route["model"] == "fixture-model"
            return [
                {"layer": "configuration", "status": "ok"},
                {"layer": "cache", "status": "miss"},
                {"layer": "admission", "status": "ok"},
            ]

        runtime.preflight.route_check = probe_fixture
        observation = await executor.command("recovery-status", "--key", "member-original")
        assert observation["state"] == "missing", observation
        writer = (
            root
            / "agents"
            / "workspace-leases"
            / hashlib.sha256(str(member_dir).encode()).hexdigest()
            / "writer.json"
        )
        previous = writer.read_bytes()
        writer.write_text('{"key":"unverified-writer"}')
        blocked = await runtime.preflight.recover(owner, team["id"])
        assert (
            blocked["status"] == "blocked"
            and blocked["steps"][-1]["code"] == "WORKSPACE_OUTCOME_UNKNOWN"
        ), blocked
        assert writer.read_text() == '{"key":"unverified-writer"}'
        writer.write_bytes(previous)
        healed = await runtime.preflight.recover(owner, team["id"])
        assert healed["status"] == "ok", healed
        assert healed["fenceToken"] == blocked["fenceToken"]
        assert any(step["step"] == "recovery_claim" for step in healed["steps"])
        runtime.settings.workers = 1
        runtime.wakeup.set()

        def member_turn(db):
            return row(
                db,
                "SELECT a.*,p.generation,p.provider_id AS bound_provider FROM task_attempts a "
                "JOIN swarm_work_items w ON w.task_id=a.task_id "
                "JOIN swarm_member_provider_generations p ON p.session_id=a.session_id WHERE w.swarm_id=?",
                (team["id"],),
            )

        await until(database, member_turn, timeout=30)
        member_run = await database.call(member_turn)
        assert member_run["generation"] == 2
        assert (
            member_run["bound_provider"] == member_proof["sessionBinding"]["providerConversationId"]
        )
        async with asyncio.timeout(20):
            while (member_dir / "last-completed.txt").read_text() != "3":
                await asyncio.sleep(0.03)
        runtime.settings.workers = 0
        await kill(recovered["session_id"])

        def external_fence(db):
            message = row(
                db, "SELECT id FROM messages WHERE turn_id=? AND role='assistant'", (done,)
            )
            db.execute(
                "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,effect,state,idempotency_key,created_ms,updated_ms) "
                "VALUES('unresolved-external',?,?,'external_action','{}','write','unknown','unresolved-external',1,1)",
                (done, message["id"]),
            )

        await database.call(external_fence, write=True)
        await wake("afternoon", "failed")
        assert not await database.call(
            lambda db: row(
                db,
                "SELECT 1 FROM events WHERE conversation_id=? "
                "AND json_extract(payload_json,'$.source')='background_health'",
                (cid,),
            )
        )
        await wake("evening", "failed")
        assert await database.call(lambda db: main_binding(db, owner, cid)) == recovered
        assert (main_dir / "turn-count.txt").read_text() == "4"
        failures = await database.call(
            lambda db: rows(
                db,
                "SELECT source,priority FROM (SELECT json_extract(payload_json,'$.source') AS source,"
                "json_extract(payload_json,'$.priority') AS priority FROM events WHERE conversation_id=? "
                "AND kind='notification.system' AND message_id IS NULL) "
                "WHERE source IN ('native_session_recovery','background_health') ORDER BY source",
                (cid,),
            )
        )
        assert failures == [
            {"source": "background_health", "priority": "attention"},
            {"source": "native_session_recovery", "priority": "attention"},
            {"source": "native_session_recovery", "priority": "attention"},
        ], failures
        print(
            "scheduled Main retried a proven preinput failure and retained context; member revived in roami-term; unresolved external action stayed fenced",
            flush=True,
        )
    finally:
        await runtime.close()


if __name__ == "__main__":
    asyncio.run(main())
