"""Exercise the host cadence, durable admission and health projection in isolation."""

import asyncio
import json
import sqlite3
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest
from test_runtime import ConversationModel, until

from roami_agent.app import Runtime
from roami_agent.context.swarm_coordination import project
from roami_agent.dispatch import goal_reconciler
from roami_agent.dispatch.swarm_delegations import SwarmDelegations
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.spi import ScheduleTrigger
from roami_agent.storage import database, migrations, swarm_schedule_trigger
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage.database import Database, row, rows
from roami_agent.storage.swarm_coordination import admitted_batch, enqueue
from roami_agent.storage.swarm_goal_checkpoint import save_checkpoint

OWNER = "alice"
GOAL = "Keep reviewing the team's release checks."
DAY = 86_400_000


async def claim(runtime, turn_id):
    job = await runtime.db.call(
        lambda db: row(
            db, "SELECT * FROM jobs WHERE kind='turn.run' AND aggregate_id=?", (turn_id,)
        )
    )
    return await runtime.mailbox.claim(job)


async def finish(runtime, turn, *, question=None):
    mid = await runtime.journal.start(turn)
    await runtime.journal.finish(
        turn, mid, "Goal recorded.", [], None, 1, final=True, completion=None, question=question
    )


async def create_goal(
    runtime, *, with_work=False, names=("Verifier",), name="Release", target=None
):
    conversation = await runtime.conversations.create(OWNER)
    cid = conversation["id"]
    source = await runtime.conversations.accept(OWNER, cid, "original-" + name, GOAL)
    turn = await claim(runtime, source["turnId"])
    binding = {"conversation": cid, "turnId": turn["id"], "leaseEpoch": turn["lease_epoch"]}
    team = await runtime.swarms.create(
        OWNER,
        {
            "commandKey": "create-" + name,
            "name": name,
            "goal": GOAL,
            "mainConversationId": cid,
            **({"target": target} if target else {}),
        },
        binding=binding,
    )
    sid = team["id"]
    members = await runtime.swarms.register_members(
        OWNER,
        sid,
        {
            "commandKey": "members-" + name,
            "expectedRevision": 1,
            "members": [
                {"name": role, "executor": "codex", "duty": "Check the release."} for role in names
            ],
        },
    )
    member_ids = [member["id"] for member in members["members"]]
    enabled = await SwarmDelegations(runtime.db).enable(
        OWNER,
        sid,
        {
            "commandKey": "delegate-" + name,
            "expectedDelegationRevision": 0,
            "sourceQuote": GOAL,
            "memberIds": member_ids,
        },
        binding=binding,
    )
    work = None
    if with_work:
        await runtime.swarms.plan(
            OWNER,
            sid,
            {
                "commandKey": "plan-" + name,
                "expectedRevision": 2,
                "items": [
                    {
                        "memberId": member["id"],
                        "member": member["name"],
                        "executor": "codex",
                        "title": "Verify",
                        "goal": "Verify release files",
                        "acceptance": "Record checks",
                    }
                    for member in members["members"]
                ],
            },
        )
        await runtime.swarms.advance({"id": "seed", "aggregate_id": sid})
        work = (await runtime.swarms.snapshot(OWNER, sid, include_memory=False))["work"][0]
    await finish(runtime, turn)
    return SimpleNamespace(
        runtime=runtime,
        sid=sid,
        cid=cid,
        gid=enabled["delegationId"],
        source=source["messageId"],
        work=work,
    )


@pytest.fixture
async def goal(store):
    runtime = Runtime(store, ConversationModel())
    try:
        yield await create_goal(runtime, with_work=True)
    finally:
        await runtime.close()


async def post(goal, key="handoff", **details):
    work = goal.work
    return await goal.runtime.swarms.post(
        OWNER,
        goal.sid,
        {"commandKey": key, "kind": "question", "text": "Check pending work.", **details},
        binding={"taskId": work["task_id"], "runId": work["attempt"]["runId"], "taskRevision": 1},
    )


async def write(goal, fn):
    return await goal.runtime.db.call(fn, write=True)


async def ledger(goal):
    return await goal.runtime.db.call(
        lambda db: row(db, "SELECT * FROM swarm_goal_pulse WHERE id=?", (goal.gid,))
    )


async def configure(goal, stamp=900, interval=900):
    await write(goal, lambda db: pulse.configure(db, goal.sid, goal.gid, interval, stamp=stamp))


def jobs(db):
    return rows(db, "SELECT * FROM jobs WHERE kind=? ORDER BY rowid", (pulse.KIND,))


async def due(goal, stamp):
    assert await write(goal, lambda db: pulse.queue_due(db, stamp)) == 1
    return (await goal.runtime.db.call(jobs))[-1]


async def complete(goal, job, stamp, monkeypatch):
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: stamp)
    return await write(goal, lambda db: goal_reconciler.advance(db, job["id"]))


async def test_core_monitor_processes_three_independent_pulses_and_continues_across_midnight(
    store,
    monkeypatch,
):
    runtime = Runtime(store, ConversationModel())
    runtime.preflight.route_check = AsyncMock(
        return_value=[
            {"layer": "configuration", "status": "ok"},
            {"layer": "cache", "status": "miss"},
            {"layer": "admission", "status": "ok"},
        ]
    )
    goal = await create_goal(runtime)
    assert runtime.plugin.control_jobs is None
    assert (await ledger(goal))["pulse_interval_ms"] == 900_000
    clock = DAY - 3600
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock)
    monkeypatch.setattr("roami_agent.dispatch.scheduler.now_ms", lambda: clock)
    monkeypatch.setattr("roami_agent.app.SCAN_INTERVAL_SECONDS", 0.02)
    try:
        await configure(goal, clock)
        await runtime.start()
        for index in range(1, 6):
            clock += 900
            await until(
                store,
                lambda db, index=index: len([j for j in jobs(db) if j["state"] == "done"]) == index,
            )
            assert await write(goal, lambda db, clock=clock: pulse.queue_due(db, clock)) == 0
        scheduled = await store.call(jobs)
        assert [j["dedupe_key"] for j in scheduled] == [
            f"swarm.goal.pulse:{goal.gid}:1:{timestamp // 900}"
            for timestamp in range(DAY - 2700, DAY + 901, 900)
        ]
        assert (
            await store.call(lambda db: rows(db, "SELECT outcome FROM swarm_pulse_events"))
            == [{"outcome": "observed"}] * 5
        )
        assert not await store.call(lambda db: rows(db, "SELECT * FROM swarm_pulse_admissions"))
        assert not await store.call(lambda db: rows(db, "SELECT * FROM swarm_coordination_batches"))
    finally:
        await runtime.close()
    assert runtime.goal_pulse_monitor.done()


async def test_recovery_queues_one_due_pulse_and_reuses_claimed_occurrence(tmp_path, monkeypatch):
    async def open_runtime():
        db = Database(tmp_path / "runtime.db", tmp_path, managed=False)
        await db.open()
        return Runtime(db, ConversationModel())

    runtime = await open_runtime()
    goal = await create_goal(runtime, with_work=True)
    await configure(goal)
    trigger = ScheduleTrigger(goal.gid, {"slot": "original"})
    wake = await write(
        goal, lambda db: swarm_schedule_trigger.queue(db, OWNER, goal.sid, goal.gid, trigger)
    )
    wake_result = await write(goal, lambda db: swarm_schedule_trigger.advance(db, wake["jobId"]))
    await finish(runtime, await claim(runtime, wake_result["turnId"]))
    await post(goal)
    await runtime.close()
    await runtime.db.close()

    runtime = goal.runtime = await open_runtime()
    monkeypatch.setattr("roami_agent.dispatch.scheduler.now_ms", lambda: 1800)
    try:
        await runtime.scheduler.recover_leases()
        await runtime.scheduler.recover_leases()
        [job] = await runtime.db.call(jobs)
        await write(
            goal,
            lambda db: db.execute(
                "UPDATE jobs SET state='running',lease_owner='dead-host',lease_epoch=1,lease_until_ms=99999 WHERE id=?",
                (job["id"],),
            ),
        )
    finally:
        await runtime.close()
        await runtime.db.close()

    runtime = goal.runtime = await open_runtime()
    try:
        monkeypatch.setattr("roami_agent.dispatch.scheduler.now_ms", lambda: 10800)
        await runtime.scheduler.recover_leases()
        [recovered] = await runtime.db.call(jobs)
        assert (
            recovered["id"],
            recovered["payload_json"],
            recovered["state"],
            recovered["lease_owner"],
        ) == (
            job["id"],
            job["payload_json"],
            "queued",
            None,
        )
        outcome = await complete(goal, recovered, 10800, monkeypatch)
        assert outcome["outcome"] == "advanced" and outcome["occurrenceWindow"] == 2
        assert (
            outcome["batchId"] != wake_result["batchId"]
            and outcome["turnId"] != wake_result["turnId"]
        )
        replay = await write(
            goal, lambda db: swarm_schedule_trigger.queue(db, OWNER, goal.sid, goal.gid, trigger)
        )
        assert replay["jobId"] == wake["jobId"]
        assert (await ledger(goal))["next_due_ms"] == 11700
        assert len(await runtime.db.call(jobs)) == 1
    finally:
        await runtime.close()
        await runtime.db.close()


async def test_window_progress_catchup_interval_switch_old_epoch_replay_and_clock_rollback(
    goal, monkeypatch
):
    await configure(goal)
    first = await due(goal, 1800)
    result = await complete(goal, first, 4500, monkeypatch)
    assert (result["occurrenceWindow"], result["completionWindow"]) == (2, 5)
    current = await ledger(goal)
    assert (current["last_consumed_window"], current["next_due_ms"]) == (5, 5400)
    assert await complete(goal, first, 9000, monkeypatch) == result
    assert await ledger(goal) == current

    compensated = await due(goal, 5400 + 9 * 900)
    assert json.loads(compensated["payload_json"])["occurrenceWindow"] == 15
    assert await write(goal, lambda db: pulse.queue_due(db, 14400)) == 0
    await complete(goal, compensated, 1000, monkeypatch)
    current = await ledger(goal)
    assert (current["last_consumed_window"], current["next_due_ms"], current["last_pulse_ms"]) == (
        15,
        14400,
        4500,
    )
    assert await write(goal, lambda db: pulse.queue_due(db, 9000)) == 0

    stale = await due(goal, 14400)
    await configure(goal, stamp=14400, interval=1800)
    current = await ledger(goal)
    assert (current["config_epoch"], current["last_consumed_window"], current["next_due_ms"]) == (
        2,
        8,
        16200,
    )
    assert (await complete(goal, stale, 60000, monkeypatch))["reason"] == "SWARM_PULSE_NOT_CURRENT"
    assert await ledger(goal) == current
    assert (await due(goal, 16200))["dedupe_key"] == f"swarm.goal.pulse:{goal.gid}:2:9"
    await configure(goal, stamp=17000, interval=1800)
    assert await ledger(goal) == current


async def test_interval_switch_reuses_window_number_without_hitting_old_done_key(goal, monkeypatch):
    await configure(goal)
    old = await due(goal, 1800)
    await complete(goal, old, 1800, monkeypatch)
    await configure(goal, stamp=1800, interval=1800)
    new = await due(goal, 3600)
    assert old["dedupe_key"] == f"swarm.goal.pulse:{goal.gid}:1:2"
    assert new["dedupe_key"] == f"swarm.goal.pulse:{goal.gid}:2:2"
    assert (await complete(goal, new, 3600, monkeypatch))["outcome"] == "observed"


async def test_crash_after_admission_only_replays_original_batch_and_prompt(goal, monkeypatch):
    await configure(goal)
    entry = await post(goal)
    job = await due(goal, 1800)
    occurrence = pulse.occurrence_for_job(job)

    async def admit():
        return await write(
            goal, lambda db: enqueue(db, OWNER, goal.sid, pulse_occurrence=tuple(occurrence))
        )

    first, repeated = await asyncio.gather(admit(), admit())
    assert first == repeated
    assert (await ledger(goal))["next_due_ms"] == 1800
    outcome = await complete(goal, job, 4500, monkeypatch)
    assert outcome == await complete(goal, job, 9000, monkeypatch)
    assert outcome["outcome"] == "advanced" and outcome["batchId"] == first["batchId"]
    assert await admit() == first
    assert (
        len(
            await goal.runtime.db.call(
                lambda db: rows(db, "SELECT * FROM swarm_coordination_batches")
            )
        )
        == 1
    )
    [record] = await goal.runtime.db.call(
        lambda db: rows(db, "SELECT * FROM swarm_pulse_admissions")
    )
    assert (record["pulse_id"], record["occurrence_window"], record["config_epoch"]) == (
        job["id"],
        2,
        1,
    )
    assert (record["batch_id"], record["turn_id"]) == (first["batchId"], first["turnId"])
    with pytest.raises(sqlite3.IntegrityError, match="IMMUTABLE"):
        await write(
            goal, lambda db: db.execute("UPDATE swarm_pulse_admissions SET occurrence_window=5")
        )
    batch = await goal.runtime.db.call(lambda db: admitted_batch(db, OWNER, first["turnId"]))
    assert [item["postId"] for item in batch["inputs"]] == [entry["id"]]
    assert "scheduleTrigger" not in batch and "initialGoal" not in batch
    plan, prompt = {"currentTurnStart": 0}, []
    project(plan, prompt, batch)
    assert plan["coordinationEvidence"]["pulseId"] == job["id"]
    assert "runtime pulse" in prompt[0]["content"]
    assert goal.source in plan["sourceMessageIds"]


async def test_receipt_only_admission_rolls_back_as_a_unit_and_retries(goal, monkeypatch):
    await configure(goal)
    work = goal.work
    await goal.runtime.tasks.report(
        OWNER,
        work["task_id"],
        work["attempt"]["runId"],
        1,
        {"state": "succeeded", "summary": "Verified", "inputStopped": True, "outcomeKnown": True},
    )
    job = await due(goal, 1800)
    await write(
        goal,
        lambda db: db.execute(
            "CREATE TEMP TRIGGER deny_turn_job BEFORE INSERT ON jobs WHEN NEW.kind='turn.run' "
            "BEGIN SELECT RAISE(ABORT,'injected turn job failure'); END"
        ),
    )
    with pytest.raises(sqlite3.IntegrityError, match="injected turn job failure"):
        await complete(goal, job, 1800, monkeypatch)
    for table in ("swarm_pulse_events", "swarm_pulse_admissions", "swarm_coordination_batches"):
        assert (
            await goal.runtime.db.call(
                lambda db, table=table: db.execute(f"SELECT count(*) FROM {table}").fetchone()[0]
            )
            == 0
        )
    assert (await ledger(goal))["next_due_ms"] == 1800
    await write(goal, lambda db: db.execute("DROP TRIGGER deny_turn_job"))
    outcome = await complete(goal, job, 1800, monkeypatch)
    batch = await goal.runtime.db.call(lambda db: admitted_batch(db, OWNER, outcome["turnId"]))
    assert batch["inputs"] == []
    [result] = batch["results"]
    assert result["executionReceipt"]["runId"] == work["attempt"]["runId"]
    await finish(goal.runtime, await claim(goal.runtime, outcome["turnId"]))
    await complete(goal, await due(goal, 2700), 2700, monkeypatch)
    assert await goal.runtime.db.call(
        lambda db: rows(db, "SELECT state FROM swarm_pulse_admissions")
    ) == [{"state": "settled"}]


@pytest.mark.parametrize(
    "change,reason",
    [
        ("revoke", "SWARM_DELEGATION_REQUIRED"),
        ("archive", "SWARM_COORDINATION_PAUSED"),
        ("source", "SWARM_DELEGATION_SOURCE_FORGOTTEN"),
        ("completed", "SWARM_GOAL_COMPLETED"),
    ],
)
async def test_authority_changes_between_queue_and_dispatch_retire_the_goal(
    goal, change, reason, monkeypatch
):
    await configure(goal)
    job = await due(goal, 1800)
    if change == "revoke":
        await write(
            goal,
            lambda db: db.execute(
                "UPDATE swarm_goal_delegations SET revoked_ms=1,revoked_by_message_id=? WHERE id=?",
                (goal.source, goal.gid),
            ),
        )
    elif change == "archive":
        await write(
            goal,
            lambda db: db.execute("UPDATE swarm_groups SET archived=1 WHERE id=?", (goal.sid,)),
        )
    elif change == "source":
        await write(
            goal,
            lambda db: db.execute(
                "UPDATE messages SET content_json=? WHERE id=?",
                (encoded({"text": GOAL + " Changed."}), goal.source),
            ),
        )
    else:
        batch = await write(goal, lambda db: enqueue(db, OWNER, goal.sid, initial_goal_id=goal.gid))
        turn = await claim(goal.runtime, batch["turnId"])
        await write(
            goal,
            lambda db: save_checkpoint(
                db,
                {
                    "owner": OWNER,
                    "conversation": goal.cid,
                    "turnId": turn["id"],
                    "leaseEpoch": turn["lease_epoch"],
                    "role": "main",
                },
                {"kind": "reviewed_no_next_step", "policyFingerprint": "reviewed"},
            ),
        )
        await finish(goal.runtime, turn)
    outcome = await complete(goal, job, 1800, monkeypatch)
    assert (outcome["outcome"], outcome["reason"]) == ("skipped", reason)
    assert (await ledger(goal))["next_due_ms"] is None
    assert not await goal.runtime.db.call(
        lambda db: rows(db, "SELECT * FROM swarm_pulse_admissions")
    )


async def test_twelve_consecutive_busy_pulses_open_breaker_and_pause_outranks_it(goal, monkeypatch):
    await configure(goal)
    busy = await goal.runtime.conversations.accept(OWNER, goal.cid, "busy", "Check the calendar.")
    for attempt in range(1, 13):
        stamp = (attempt + 1) * 900
        outcome = await complete(goal, await due(goal, stamp), stamp, monkeypatch)
        current = await ledger(goal)
        assert outcome["reason"] == "MAIN_BUSY"
        assert current["breaker_attempts"] == attempt
        assert current["state"] == ("degraded" if attempt < 12 else "stalled")
    assert (current["breaker_opened_ms"], current["stall_reason"]) == (11700, "MAIN_BUSY")
    await finish(goal.runtime, await claim(goal.runtime, busy["turnId"]))
    await post(goal)
    outcome = await complete(goal, await due(goal, 12600), 12600, monkeypatch)
    assert outcome["outcome"] == "observed"
    assert (await ledger(goal))["breaker_attempts"] == 12
    assert not await goal.runtime.db.call(
        lambda db: rows(db, "SELECT * FROM swarm_pulse_admissions")
    )

    paused = await goal.runtime.swarms.control(
        OWNER,
        goal.sid,
        {"commandKey": "pause", "expectedRevision": 3, "action": "pause_work"},
    )
    await complete(goal, await due(goal, 13500), 13500, monkeypatch)
    assert (await ledger(goal))["state"] == "paused"
    await goal.runtime.swarms.control(
        OWNER,
        goal.sid,
        {"commandKey": "resume", "expectedRevision": paused["revision"], "action": "resume_work"},
    )
    await complete(goal, await due(goal, 14400), 14400, monkeypatch)
    assert (await ledger(goal))["state"] == "stalled"


async def test_observation_breaks_the_busy_streak(goal, monkeypatch):
    await configure(goal)
    first = await goal.runtime.conversations.accept(OWNER, goal.cid, "first", "First check.")
    await complete(goal, await due(goal, 1800), 1800, monkeypatch)
    assert (await ledger(goal))["breaker_attempts"] == 1
    await finish(goal.runtime, await claim(goal.runtime, first["turnId"]))
    await complete(goal, await due(goal, 2700), 2700, monkeypatch)
    assert (await ledger(goal))["state"] == "healthy"
    assert (await ledger(goal))["breaker_attempts"] == 0
    await goal.runtime.conversations.accept(OWNER, goal.cid, "next", "Next check.")
    await complete(goal, await due(goal, 3600), 3600, monkeypatch)
    assert (await ledger(goal))["breaker_attempts"] == 1


@pytest.mark.parametrize(
    "signals,state",
    [
        (0b0000, "healthy"),
        (0b0001, "degraded"),
        (0b0010, "waiting_approval"),
        (0b0011, "waiting_approval"),
        *[(signals, "stalled") for signals in range(0b0100, 0b1000)],
        *[(signals, "paused") for signals in range(0b1000, 0b10000)],
    ],
)
def test_five_state_priority_matrix(signals, state):
    assert (
        pulse.health_state(
            paused=bool(signals & 8),
            breaker_open=bool(signals & 4),
            waiting=bool(signals & 2),
            degraded=bool(signals & 1),
        )
        == state
    )


async def test_waiting_projection_and_only_host_writes_state(goal, monkeypatch):
    await configure(goal)
    before = await ledger(goal)
    await post(goal, kind="progress", state="stalled")
    with pytest.raises(DomainError):
        await goal.runtime.swarms.control(
            OWNER,
            goal.sid,
            {"commandKey": "forged", "expectedRevision": 3, "action": "stalled"},
        )
    assert await ledger(goal) == before
    request = await goal.runtime.conversations.accept(
        OWNER, goal.cid, "approval", "Ask me before proceeding."
    )
    await finish(
        goal.runtime,
        await claim(goal.runtime, request["turnId"]),
        question={"text": "Approve this step?"},
    )
    result = await complete(goal, await due(goal, 1800), 1800, monkeypatch)
    assert result["outcome"] == "handoff" and result["state"] == "waiting_approval"
    reply = await goal.runtime.conversations.accept(OWNER, goal.cid, "response", "Skip that step.")
    await finish(goal.runtime, await claim(goal.runtime, reply["turnId"]))
    result = await complete(goal, await due(goal, 2700), 2700, monkeypatch)
    assert result["outcome"] == "observed" and result["state"] == "healthy"


async def test_v42_upgrade_backfills_existing_delegations_and_keeps_source(tmp_path, monkeypatch):
    path = tmp_path / "database/agents/runtime.db"
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", 42)
        old.setattr(database, "SCHEMA_VERSION", 42)
        old.setattr(
            "roami_agent.dispatch.swarm_delegations.configure_pulse", lambda *args, **kwargs: None
        )
        previous = Database(path, tmp_path, managed=False)
        await previous.open()
        runtime = Runtime(previous, ConversationModel())
        try:
            goal = await create_goal(runtime)
            assert (
                await previous.call(
                    lambda db: db.execute("SELECT max(version) FROM schema_meta").fetchone()[0]
                )
                == 42
            )
        finally:
            await runtime.close()
            await previous.close()
    upgraded = Database(path, tmp_path, managed=False)
    await upgraded.open()
    try:
        assert (
            await upgraded.call(
                lambda db: db.execute("SELECT max(version) FROM schema_meta").fetchone()[0]
            )
            == migrations.SCHEMA_VERSION
        )
        value = await upgraded.call(
            lambda db: row(db, "SELECT * FROM swarm_goal_pulse WHERE id=?", (goal.gid,))
        )
        assert (
            value["swarm_id"],
            value["delegation_id"],
            value["state"],
            value["config_epoch"],
        ) == (goal.sid, goal.gid, "healthy", 0)
        assert (
            value["next_due_ms"] == (value["last_consumed_window"] + 1) * value["pulse_interval_ms"]
        )
        assert (await SwarmDelegations(upgraded).current(OWNER, goal.sid))[
            "source_message_id"
        ] == goal.source
        assert not await upgraded.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall())
    finally:
        await upgraded.close()
