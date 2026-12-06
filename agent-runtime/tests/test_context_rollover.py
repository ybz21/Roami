import json
import sqlite3

import httpx
import pytest
from test_runtime import ConversationModel
from test_swarm_goal_pulse import create_goal

from roami_agent.app import Runtime
from roami_agent.context.checkpoint_compaction import usable_source
from roami_agent.context.projection import context_history, fingerprint
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage import migrations
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage.context_rollover import (
    branch_version,
    digest,
    save_checkpoint,
)
from roami_agent.storage.database import Database, event, row
from roami_agent.storage.runtime_retention import (
    BATCH_SIZE,
    RETENTION_MS,
    archived_record,
    collect_runtime_history,
    reconciliation_evidence,
)
from roami_agent.storage.swarm_memory import write_memory
from roami_agent.storage.transcript_repository import message


class FailingCompactor:
    def __init__(self):
        self.calls = 0

    async def stream(self, messages, tools):
        self.calls += 1
        raise httpx.ConnectError("injected compaction failure")
        yield  # pragma: no cover


async def member_context(runtime):
    main = await runtime.conversations.create("alice", "Release team")
    team = await runtime.swarms.create(
        "alice",
        {
            "commandKey": "team",
            "name": "Rollover",
            "goal": "Verify",
            "mainConversationId": main["id"],
        },
    )
    result = await runtime.swarms.register_members(
        "alice",
        team["id"],
        {
            "commandKey": "member",
            "expectedRevision": 1,
            "members": [{"name": "Verifier", "executor": "native", "duty": "Verify release"}],
        },
    )
    member = result["members"][0]
    instance = await runtime.db.call(
        lambda db: row(
            db, "SELECT * FROM swarm_member_instances WHERE member_id=?", (member["id"],)
        )
    )
    accepted = await runtime.conversations.accept(
        "alice", instance["conversation_id"], "request", "Review release safely. " * 80
    )

    def finish(db):
        mid = message(
            db,
            instance["conversation_id"],
            instance["branch_id"],
            "assistant",
            {"text": "Reviewed test evidence. Pending authorization for release. " * 80},
            turn_id=accepted["turnId"],
        )
        db.execute(
            "UPDATE turns SET state='completed',finished_ms=? WHERE id=?",
            (now_ms(), accepted["turnId"]),
        )
        db.execute("UPDATE jobs SET state='done' WHERE aggregate_id=?", (accepted["turnId"],))
        return mid

    assistant = await runtime.db.call(finish, write=True)
    return main, team, instance, assistant, accepted


@pytest.mark.parametrize("change", ["rewrite", "forget", "branch"])
async def test_two_compaction_failures_replay_and_invalidate_source(store, change):
    runtime = Runtime(store, ConversationModel())
    try:
        main, _, instance, assistant, accepted = await member_context(runtime)
        model = FailingCompactor()
        runtime.context.model = model
        cid = instance["conversation_id"]
        for index in range(2):
            job = await runtime.context.request("alice", cid, f"compact-{index}", automatic=True)
            await runtime.context.run(job["id"])
        assert model.calls == 2
        job = await runtime.context.compaction("alice", cid, job["id"])
        assert job["state"] == "completed"
        checkpoint = await store.call(
            lambda db: row(db, "SELECT * FROM context_rollover_checkpoints")
        )
        snapshot = await runtime.context.snapshot("alice", cid, job["snapshotId"])
        assert checkpoint["failures"] == 2
        assert checkpoint["summary_digest"] == digest(
            checkpoint["source_sha256"], snapshot["summary"]["text"]
        )
        projected = await runtime.context.project("alice", cid)
        assert projected["snapshotId"] == snapshot["id"]
        assert "Historical excerpts" in projected["messages"][0]["content"]
        assert projected["historyTokens"] < 1500

        page = await runtime.notifications.page("alice", conversation_id=main["id"])
        (notice,) = page["items"]
        assert notice["notice_code"] == "CONTEXT_COMPACT_STALLED"
        assert notice["notice_args"] == {"member": "Verifier"}
        policy = await runtime.notification_policy.get("alice")
        await runtime.notification_policy.replace("alice", {**policy, "hidePreview": False})
        claimed = await runtime.deliveries.claim("alice")
        assert claimed["noticeCode"] == notice["notice_code"]
        assert claimed["noticeArgs"] == notice["notice_args"]
        assert claimed["body"] == notice["summary"] and "团队成员" in claimed["body"]

        if change == "branch":
            await runtime.conversations.fork("alice", cid, assistant)
        elif change == "rewrite":
            await store.call(
                lambda db: db.execute(
                    "UPDATE messages SET content_json=? WHERE id=?",
                    (encoded({"text": "Source changed"}), assistant),
                ),
                write=True,
            )
        else:
            await store.call(
                lambda db: db.execute(
                    "INSERT INTO context_omissions(owner_id,message_id,reason,created_ms) VALUES('alice',?,'forgotten',?)",
                    (accepted["messageId"], now_ms()),
                ),
                write=True,
            )
        assert await store.call(lambda db: usable_source(db, "alice", checkpoint)) is None
        assert (await runtime.context.project("alice", cid))["snapshotId"] is None
    finally:
        await runtime.close()


async def test_retention_batches_actual_pulses_and_checkpoints_with_cold_dedupe(store):
    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime)
        _, _, instance, _, _ = await member_context(runtime)

        def seed(db):
            goal_row = row(db, "SELECT * FROM swarm_goal_pulse")
            db.execute("UPDATE swarm_goal_pulse SET last_consumed_window=0,next_due_ms=1")
            for i in range(1, BATCH_SIZE + 73):
                stamp = i * 900_000
                assert pulse.queue_due(db, stamp) == 1
                job = row(db, "SELECT * FROM jobs WHERE kind=? AND state='queued'", (pulse.KIND,))
                pulse.complete(db, job, goal_row, stamp, "observed")
            member = row(db, "SELECT * FROM swarm_members WHERE id=?", (instance["member_id"],))
            branch = branch_version(db, "alice", instance["branch_id"])
            source = context_history(db, branch["id"])
            for _ in range(BATCH_SIZE + 72):
                checkpoint = save_checkpoint(
                    db, member, branch, source, fingerprint(source), "runtime_transcript"
                )
                db.execute(
                    "UPDATE context_rollover_checkpoints SET invalidated_ms=1,updated_ms=1 WHERE id=?",
                    (checkpoint["id"],),
                )
            current = save_checkpoint(
                db, member, branch, source, fingerprint(source), "runtime_transcript"
            )
            db.execute(
                "UPDATE context_rollover_checkpoints SET updated_ms=1 WHERE id=?", (current["id"],)
            )
            return job["id"], goal_row["id"], current["id"]

        last, goal_id, active = await store.call(seed, write=True)
        stamp = max(now_ms(), (BATCH_SIZE + 72) * 900_000) + RETENTION_MS + 2
        assert await collect_runtime_history(store, stamp=stamp) == BATCH_SIZE * 3
        assert await collect_runtime_history(store, stamp=stamp) == 72 * 3
        assert await collect_runtime_history(store, stamp=stamp) == 0

        def check(db):
            from roami_agent.dispatch.goal_reconciler import advance

            assert db.execute("SELECT id FROM context_rollover_checkpoints").fetchone()[0] == active
            assert db.execute("SELECT count(*) FROM swarm_pulse_events").fetchone()[0] == 0
            assert (
                db.execute("SELECT count(*) FROM jobs WHERE kind=?", (pulse.KIND,)).fetchone()[0]
                == 0
            )
            assert archived_record(db, "jobs", last)["aggregate_id"] == goal_id
            assert advance(db, last)["outcome"] == "observed"
            db.execute(
                "UPDATE swarm_goal_pulse SET last_consumed_window=0,next_due_ms=1 WHERE id=?",
                (goal_id,),
            )
            assert pulse.queue_due(db, (BATCH_SIZE + 72) * 900_000) == 0

        await store.call(check, write=True)
        assert goal.sid
    finally:
        await runtime.close()


@pytest.mark.parametrize("with_reconciliation", [False, True])
async def test_retention_protects_approval_and_reconciliation_evidence(store, with_reconciliation):
    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime)
        followup = await runtime.conversations.accept(
            "alice", goal.cid, "pending-action", "Check the pending action."
        )

        def seed(db):
            bound = row(db, "SELECT * FROM swarm_goal_delegations WHERE swarm_id=?", (goal.sid,))
            turn = row(db, "SELECT * FROM turns WHERE conversation_id=?", (goal.cid,))
            db.execute("UPDATE turns SET state='running' WHERE id=?", (turn["id"],))
            db.execute(
                "INSERT INTO action_intents(id,owner_id,scope_kind,scope_id,swarm_id,delegation_id,member_id,business_key,action_kind,created_turn_id,created_ms) VALUES('approval','alice','','',?,?,?,'original-key','write',?,1)",
                (goal.sid, bound["id"], json.loads(bound["member_ids_json"])[0], turn["id"]),
            )
            db.execute("UPDATE turns SET state='completed' WHERE id=?", (turn["id"],))
            protected = event(
                db, goal.cid, "message.delta", {"text": "Pending decision"}, turn_id=turn["id"]
            )
            event(db, goal.cid, "message.completed", {})
            db.execute("UPDATE events SET created_ms=1 WHERE id=?", (protected,))
            pending_turn = followup["turnId"]
            db.execute("UPDATE turns SET state='completed' WHERE id=?", (pending_turn,))
            pending_event = event(
                db, goal.cid, "message.delta", {"text": "Unresolved action"}, turn_id=pending_turn
            )
            event(db, goal.cid, "message.completed", {})
            db.execute("UPDATE events SET created_ms=1 WHERE id=?", (pending_event,))
            if with_reconciliation:
                db.executemany(
                    "INSERT INTO tool_call_reconciliations "
                    "(id,owner_id,tool_call_id,lease_epoch,turn_id,prompt_id,intent_id,task_revision,outcome,evidence_key,decided_ms) "
                    "VALUES(?,'alice',?,1,?,'prompt',?,1,?,?,1)",
                    [
                        ("unknown", "u", pending_turn, "u", "needs_human", "unknown-proof"),
                        (
                            "action",
                            "a",
                            "other-turn",
                            "original-key",
                            "confirmed_done",
                            "action-proof",
                        ),
                        (
                            "receipt",
                            "r",
                            "other-turn",
                            "replay-key",
                            "confirmed_done",
                            "receipt-proof",
                        ),
                        (
                            "evidence",
                            "e",
                            "other-turn",
                            "other",
                            "confirmed_done",
                            "retained-proof",
                        ),
                        ("old", "o", "other-turn", "old", "confirmed_done", "old-proof"),
                    ],
                )
                db.execute(
                    "INSERT INTO swarm_commands(owner_id,command_key,digest,receipt_json) VALUES"
                    "('alice','replay-key','digest',?)",
                    (encoded({"proof": "retained-proof"}),),
                )
            return protected, pending_event

        protected, pending_event = await store.call(seed, write=True)
        await collect_runtime_history(store, stamp=RETENTION_MS + 20)

        def check(db):
            assert row(db, "SELECT id FROM events WHERE id=?", (protected,))
            assert reconciliation_evidence(db, "alice", "missing", 1) == {"outcome": "needs_human"}
            assert (
                bool(row(db, "SELECT id FROM events WHERE id=?", (pending_event,)))
                == with_reconciliation
            )
            if with_reconciliation:
                assert {r[0] for r in db.execute("SELECT id FROM tool_call_reconciliations")} == {
                    "unknown",
                    "action",
                    "receipt",
                    "evidence",
                }
                assert reconciliation_evidence(db, "alice", "o", 1)["outcome"] == "confirmed_done"
                assert reconciliation_evidence(db, "other", "o", 1) == {"outcome": "needs_human"}
                db.execute("DELETE FROM runtime_history WHERE source='tool_call_reconciliations'")
                assert reconciliation_evidence(db, "alice", "o", 1) == {"outcome": "needs_human"}

        await store.call(check, write=True)
    finally:
        await runtime.close()


async def test_host_schedules_atomic_memory_archive_at_utf8_threshold(store):
    runtime = Runtime(store, ConversationModel())
    calls = []

    class Memory:
        rollover_threshold_bytes = 10

        async def read(self, *_):
            return {"content": "团队"}

        async def write(self, _swarms, _owner, _team, spec):
            calls.append(("write", spec))
            return {"available": True}

        async def archive(self, _swarms, _owner, _team, spec):
            calls.append(("archive", spec))
            return {"available": True}

    try:
        _, team, _, _, _ = await member_context(runtime)
        runtime.swarms.memory_backend = Memory()
        replace = {"content": "短", "expectedSha256": "current"}
        append = {**replace, "mode": "append", "operationKey": "same-key"}
        await write_memory(runtime.swarms, "alice", team["id"], replace)
        await write_memory(runtime.swarms, "alice", team["id"], append)
        assert calls == [("write", replace), ("archive", append)]
    finally:
        await runtime.close()


async def test_upgrade_v45_to_v46_preserves_cold_and_pending_evidence(tmp_path, monkeypatch):
    path = tmp_path / "runtime.db"
    target_version = migrations.SCHEMA_VERSION
    cold = {
        "id": "cold",
        "owner_id": "alice",
        "tool_call_id": "done-call",
        "lease_epoch": 7,
        "outcome": "confirmed_done",
    }
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", 45)
        with sqlite3.connect(path) as db:
            db.executescript(migrations.initial_schema())
            migrations.upgrade_schema(db, 1)
            assert db.execute("SELECT max(version) FROM schema_meta").fetchone() == (45,)
            db.execute(
                "INSERT INTO tool_call_reconciliations "
                "(id,tool_call_id,turn_id,lease_epoch,owner_id,prompt_id,intent_id,task_revision,outcome,evidence_key,decided_ms) "
                "VALUES('pending','pending-call','turn',7,'alice','prompt','intent',3,'needs_human','proof',1)"
            )
            db.execute(
                "INSERT INTO runtime_history VALUES('tool_call_reconciliations','cold',1,?)",
                (encoded(cold),),
            )
            db.execute(
                "INSERT INTO runtime_history VALUES('jobs','history',1,?)",
                (encoded({"id": "history", "dedupe_key": "historical-key"}),),
            )
    db = Database(path, tmp_path, managed=False)
    await db.open()
    try:
        await collect_runtime_history(db, stamp=RETENTION_MS + 10)

        def check(conn):
            assert target_version >= 46
            assert row(conn, "SELECT max(version) AS version FROM schema_meta") == {
                "version": target_version
            }
            assert [
                r[0]
                for r in conn.execute(
                    "SELECT version FROM schema_meta WHERE version IN (45,46) ORDER BY version"
                )
            ] == [45, 46]
            assert conn.execute("PRAGMA table_info(context_rollover_checkpoints)").fetchall()
            assert archived_record(conn, "jobs", "history") == {
                "id": "history",
                "dedupe_key": "historical-key",
            }
            assert reconciliation_evidence(conn, "alice", "done-call", 7) == cold
            pending = reconciliation_evidence(conn, "alice", "pending-call", 7)
            assert (pending["outcome"], pending["prompt_id"], pending["task_revision"]) == (
                "needs_human",
                "prompt",
                3,
            )
            assert not conn.execute("PRAGMA foreign_key_check").fetchall()

        await db.call(check)
    finally:
        await db.close()
