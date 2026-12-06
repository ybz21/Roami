"""Run the scheduler and durable watchdogs on a temporary agent database."""

import asyncio
import hashlib
import json

import pytest
from test_runtime import ConversationModel, until

from roami_agent.app import Runtime
from roami_agent.coordinator.native_main import NativeMain
from roami_agent.dispatch import turn_watchdog
from roami_agent.dispatch.scheduled_health import scheduled_admission_blocked
from roami_agent.dispatch.swarm_delegations import SwarmDelegations
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.models import ModelEvent
from roami_agent.replies.notification_pages import SYSTEM_NOTICE_EVENT
from roami_agent.spi import ScheduleTrigger
from roami_agent.storage import swarm_schedule_trigger
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_recovery_watchdog import TASK_QUEUE_SLA_MS


async def status(store, aggregate):
    return await store.call(
        lambda db: row(db, "SELECT * FROM jobs WHERE aggregate_id=? ORDER BY rowid", (aggregate,))
    )


async def diagnostic(store, kind):
    found = await store.call(
        lambda db: rows(db, "SELECT payload_json FROM events WHERE kind=?", (kind,))
    )
    return [json.loads(item["payload_json"]) for item in found]


def watchdog_limits(monkeypatch, *, idle=0.45, wall=2, grace=0.08):
    monkeypatch.setattr(turn_watchdog, "NO_PROGRESS_SECONDS", idle)
    monkeypatch.setattr(turn_watchdog, "WALL_CLOCK_SECONDS", wall)
    monkeypatch.setattr(turn_watchdog, "CHECK_SECONDS", 0.01)
    monkeypatch.setattr(turn_watchdog, "STOP_GRACE_SECONDS", grace)


@pytest.mark.parametrize("input_stopped", [True, False])
async def test_renewed_native_turn_releases_scheduler_and_aged_workers_get_first_claim(
    store, tmp_path, monkeypatch, input_stopped
):
    watchdog_limits(monkeypatch)
    runtime = Runtime(store, ConversationModel())
    workdir = str(tmp_path)
    cid = (await runtime.conversations.create("alice"))["id"]
    initial = await runtime.conversations.accept("alice", cid, "turn", "Begin coordination")
    turn_id = initial["turnId"]
    native_binding = {"id": "original-session", "directory": workdir}
    binding = {
        "conversation_id": cid,
        "owner_id": "alice",
        "session_id": native_binding["id"],
        "binding": native_binding,
        "executor": "claude",
        "model": "fixture",
        "provider_id": "provider",
        "launch_key": "prepared",
    }
    entered = asyncio.Event()
    commands = []

    async def command(sub, *args, **kwargs):
        commands.append(sub)
        receipt = {
            "session": binding["session_id"],
            "sessionBinding": native_binding,
            "state": "unknown",
            "observationErrorCode": "SESSION_PROMPT_MISMATCH",
            "nativeToolActivity": {"lastToolResultMs": 1000},
        }
        if sub == "cancel" and input_stopped:
            receipt["state"] = "cancelled"
            receipt["result"] = {"state": "cancelled", "inputStopped": True, "outcomeKnown": True}
        if sub == "launch":
            entered.set()
        return receipt

    async def run(turn, role, *, completion):
        assert turn["id"] == turn_id, "fresh Main occupied the directory before aged workers"
        model = NativeMain(binding, turn, command, sleep=lambda _: asyncio.sleep(0.005))
        async for _ in model.stream([], []):
            pytest.fail("unknown native launch produced a result")

    runtime.scheduler.run_turn = run
    try:
        await store.call(
            lambda db: db.execute(
                "INSERT INTO coordinator_providers VALUES(?,?,1,'claude','fixture','prepared',"
                "'original-session','provider',?,?)",
                ("alice", cid, json.dumps(native_binding), now_ms()),
            ),
            write=True,
        )
        await runtime.scheduler._scan()
        await asyncio.wait_for(entered.wait(), 2)
        live = await status(store, turn_id)
        worker_ids = []
        for index in range(4):
            task = await runtime.tasks.create(
                "alice",
                cid,
                f"Worker {index}",
                key=f"work-{index}",
                record_intent=True,
                target={"kind": "new_session", "directory": workdir},
            )
            worker_ids.append(task["id"])
        stamp = now_ms()
        await store.call(
            lambda db: db.execute(
                "UPDATE jobs SET available_ms=? WHERE kind='task.run'",
                (stamp - TASK_QUEUE_SLA_MS - 1000,),
            ),
            write=True,
        )
        runtime.scheduler.queue_check_after_ms = 0
        await runtime.scheduler._scan()
        for task in worker_ids:
            job = await status(store, task)
            assert (job["state"], job["attempts"], job["lease_owner"]) == ("queued", 0, None)
        overdue = await diagnostic(store, "swarm.recovery.overdue")
        assert len(overdue) == 4
        assert all(
            item["reason"] == "workspace_occupied"
            and item["directoryDigest"] == hashlib.sha256(f"local\0{workdir}".encode()).hexdigest()
            and item["blockers"]
            == [{"jobId": live["id"], "kind": "turn.run", "aggregateId": turn_id}]
            for item in overdue
        )

        runtime.scheduler.renew_after_ms = 0
        await store.call(
            lambda db: db.execute("UPDATE jobs SET lease_until_ms=1 WHERE id=?", (live["id"],)),
            write=True,
        )
        await runtime.scheduler._renew_leases()
        assert (await status(store, turn_id))["lease_until_ms"] > stamp
        await until(
            store,
            lambda db: row(
                db,
                "SELECT 1 FROM jobs WHERE id=? AND state='failed' AND lease_owner IS NULL",
                (live["id"],),
            ),
        )
        watchdog = (await diagnostic(store, "turn.watchdog"))[0]
        assert watchdog["error"] == "TURN_NO_PROGRESS"
        assert watchdog["nativeObservationError"] == "SESSION_PROMPT_MISMATCH"
        assert commands.count("cancel") == 1
        stop = (await diagnostic(store, "turn.watchdog.stop"))[0]
        assert stop["nativeStop"] == ("confirmed" if input_stopped else "unconfirmed")
        assert stop["hostAwaitFinished"] is True
        assert (
            await store.call(lambda db: row(db, "SELECT state FROM turns WHERE id=?", (turn_id,)))
        )["state"] == "interrupted"
        notices = (await runtime.notifications.page("alice", conversation_id=cid))["items"]
        assert sorted(item["notice_code"] for item in notices) == [
            "TASK_QUEUE_STARVATION",
            "TASK_QUEUE_STARVATION",
            "TASK_QUEUE_STARVATION",
            "TASK_QUEUE_STARVATION",
            "TURN_WATCHDOG_TIMEOUT",
        ]
        assert all(item["summary"] for item in notices)

        later = await runtime.conversations.accept("alice", cid, "later", "Next coordinator input")
        await runtime.scheduler._scan()
        assert (await status(store, later["turnId"]))["attempts"] == 0
        await until(
            store,
            lambda db: row(
                db, "SELECT 1 FROM jobs WHERE aggregate_id=? AND attempts=1", (worker_ids[0],)
            ),
        )
    finally:
        await runtime.close()


async def test_wall_clock_bound_survives_stream_progress(store, monkeypatch):
    watchdog_limits(monkeypatch, idle=0.25, wall=0.7)

    class ActiveModel:
        model = "active"

        async def stream(self, messages, tools):
            while True:
                yield ModelEvent("text", "streaming ")
                await asyncio.sleep(0.02)

    runtime = Runtime(store, ActiveModel())
    try:
        await runtime.start()
        cid = (await runtime.conversations.create("alice"))["id"]
        accepted = await runtime.conversations.accept("alice", cid, "busy", "Keep streaming")
        await until(
            store,
            lambda db: row(
                db,
                "SELECT 1 FROM events WHERE turn_id=? AND kind='turn.watchdog.stop'",
                (accepted["turnId"],),
            ),
        )
        alert = (await diagnostic(store, "turn.watchdog"))[0]
        assert alert["error"] == "TURN_WALL_CLOCK_LIMIT"
        assert alert["idleMs"] < 250
        assert await diagnostic(store, "message.delta")
    finally:
        await runtime.close()


async def test_stubborn_host_await_cannot_keep_the_slot_or_admit_new_tools(store, monkeypatch):
    watchdog_limits(monkeypatch, idle=0.15)
    runtime = Runtime(store, ConversationModel())
    release = asyncio.Event()
    rejected = asyncio.Event()
    cid = (await runtime.conversations.create("alice"))["id"]
    accepted = await runtime.conversations.accept("alice", cid, "stubborn", "Stubborn host await")
    turn_id = accepted["turnId"]

    async def run(turn, role, *, completion):
        mid = await runtime.journal.start(turn)
        await store.call(
            lambda db: db.execute(
                "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,"
                "effect,state,idempotency_key,created_ms,updated_ms) "
                "VALUES('write',?,?,'write','{}','write','running','write',1,1)",
                (turn_id, mid),
            ),
            write=True,
        )
        try:
            await asyncio.Event().wait()
        except asyncio.CancelledError:
            await release.wait()
            with pytest.raises(DomainError, match="TURN_INTERRUPTED"):
                await store.call(lambda db: assert_context_admitted(db, turn))
            rejected.set()

    runtime.scheduler.run_turn = run
    try:
        await runtime.scheduler._scan()
        job = await status(store, turn_id)
        await until(
            store,
            lambda db: row(
                db,
                "SELECT 1 FROM jobs WHERE id=? AND state='failed' AND lease_owner IS NULL",
                (job["id"],),
            ),
        )
        assert job["id"] not in runtime.active
        assert (await diagnostic(store, "turn.watchdog.stop"))[0]["hostAwaitFinished"] is False
        assert await store.call(
            lambda db: row(db, "SELECT state FROM tool_calls WHERE id='write'")
        ) == {"state": "unknown"}
        release.set()
        await asyncio.wait_for(rejected.wait(), 2)
    finally:
        release.set()
        await runtime.close()


@pytest.mark.parametrize("legacy_attempts", [0, 338])
async def test_scheduled_wakeup_with_running_main_backs_off_then_opens_once(
    store, monkeypatch, legacy_attempts
):
    runtime = Runtime(store, ConversationModel())
    try:
        goal = "Review and record the recurring engineering checks."
        cid = (await runtime.conversations.create("alice"))["id"]
        accepted = await runtime.conversations.accept("alice", cid, "source", goal)
        source = await runtime.mailbox.claim(await status(store, accepted["turnId"]))
        binding = {"conversation": cid, "turnId": source["id"], "leaseEpoch": source["lease_epoch"]}
        team = await runtime.swarms.create(
            "alice",
            {"commandKey": "create", "name": "Checks", "goal": goal, "mainConversationId": cid},
            binding=binding,
        )
        member = await runtime.swarms.register_members(
            "alice",
            team["id"],
            {
                "commandKey": "register",
                "expectedRevision": 1,
                "members": [{"name": "Verifier", "executor": "codex", "duty": "Check validation."}],
            },
        )
        delegation = await SwarmDelegations(store).enable(
            "alice",
            team["id"],
            {
                "commandKey": "delegate",
                "expectedDelegationRevision": 0,
                "sourceQuote": goal,
                "memberIds": [member["members"][0]["id"]],
            },
            binding=binding,
        )
        delegation_id = delegation["delegationId"]
        schedule = ScheduleTrigger(delegation_id, {"key": "daily"})
        queued = await store.call(
            lambda db: swarm_schedule_trigger.queue(
                db, "alice", team["id"], delegation_id, schedule
            ),
            write=True,
        )
        key = queued["jobId"]
        stamp = now_ms()

        def set_attempts(db):
            db.execute("UPDATE jobs SET attempts=? WHERE id=?", (legacy_attempts, key))

        await store.call(set_attempts, write=True)

        def advance(db):
            return swarm_schedule_trigger.advance(db, key, on_blocked=scheduled_admission_blocked)

        delays = []
        for _ in range(max(1, swarm_schedule_trigger.MAX_BLOCKED_ATTEMPTS - legacy_attempts)):
            monkeypatch.setattr(swarm_schedule_trigger, "now_ms", lambda stamp=stamp: stamp)
            result = await store.call(advance, write=True)
            if result.get("circuit") == "open":
                break
            assert result["waiting"] == "MAIN_BUSY"
            ready = (await status(store, team["id"]))["available_ms"]
            delays.append(ready - stamp)
            stamp = ready

        assert delays == (
            []
            if legacy_attempts
            else [1000, 2000, 4000, 8000, 16000, 32000, 64000, 128000, 256000, 300000, 300000]
        )
        settled = await store.call(advance, write=True)
        assert settled == result
        assert (await status(store, team["id"]))["state"] == "done"
        assert len(await diagnostic(store, "swarm.goal.wake.blocked")) == 1
        assert [item["noticeCode"] for item in await diagnostic(store, SYSTEM_NOTICE_EVENT)] == [
            "SCHEDULED_WAKE_BLOCKED"
        ]
    finally:
        await runtime.close()
