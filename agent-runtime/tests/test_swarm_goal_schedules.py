"""Exercise calendar admission, receipts and local-date fences against isolated stores."""

import asyncio
import json
from datetime import datetime
from unittest.mock import AsyncMock
from zoneinfo import ZoneInfo

import httpx
import pytest
from test_preflight_gate import ROUTE_OK
from test_runtime import ConversationModel
from test_swarm_coordination_policy import invoke
from test_swarm_delegations import delegated_team as delegated_team_fixture
from test_swarm_goal_pulse import OWNER, claim, create_goal, finish, ledger, write
from test_swarm_goal_pulse import goal as goal_fixture

from roami_agent.app import Runtime, create_app
from roami_agent.context.swarm_coordination import load, project
from roami_agent.dispatch import goal_reconciler, swarm_delegations
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.server.swarm_socket_auth import PEER_PID, SwarmSocketAuth
from roami_agent.storage import database, migrations, swarm_schedule_trigger
from roami_agent.storage import swarm_goal_schedules as schedules
from roami_agent.storage.database import Database, row, rows
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_coordination_admission import batch_context
from roami_agent.storage.swarm_goal_checkpoint import save_checkpoint
from roami_okr.date_trigger import check_trigger as project_date_check
from roami_okr.readiness import ProjectReadiness

goal = goal_fixture
delegated_team = delegated_team_fixture
ZONE = "Asia/Shanghai"


def at(value, zone=ZONE, *, fold=0):
    return int(
        datetime.fromisoformat(value).replace(tzinfo=ZoneInfo(zone), fold=fold).timestamp() * 1000
    )


def slot(name, time, **extra):
    return {"slot": name, "dailyAt": time, **extra}


def config(*slots, **extra):
    return {"enabled": True, "timezone": ZONE, "slots": list(slots), **extra}


async def save(goal, payload, stamp=None):
    return await write(goal, lambda db: schedules.save(db, OWNER, goal.sid, payload, stamp=stamp))


async def tick(goal, stamp):
    return await write(goal, lambda db: schedules.queue_due(db, stamp))


async def view(goal):
    return await goal.runtime.db.call(lambda db: schedules.view(db, OWNER, goal.sid))


async def wake_jobs(goal):
    return await goal.runtime.db.call(
        lambda db: rows(
            db,
            "SELECT * FROM jobs WHERE kind=? AND aggregate_id=? ORDER BY rowid",
            (swarm_schedule_trigger.KIND, goal.sid),
        )
    )


def clock(monkeypatch, stamp):
    for module in (
        goal_reconciler,
        swarm_schedule_trigger,
        schedules,
        "roami_agent.storage.swarm_coordination_admission",
    ):
        if isinstance(module, str):
            monkeypatch.setattr(module + ".now_ms", lambda: stamp)
        else:
            monkeypatch.setattr(module, "now_ms", lambda: stamp)


async def test_v50_upgrade_preserves_goal_pulse_and_passes_integrity_checks(tmp_path, monkeypatch):
    path = tmp_path / "database/agents/runtime.db"
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", 50)
        old.setattr(database, "SCHEMA_VERSION", 50)
        configure = swarm_delegations.configure_pulse
        old.setattr(
            swarm_delegations,
            "configure_pulse",
            lambda db, sid, gid, *, stamp: configure(db, sid, gid, 900_000, stamp=stamp),
        )
        previous = Database(path, tmp_path, managed=False)
        await previous.open()
        runtime = Runtime(previous, ConversationModel())
        try:
            team = await create_goal(runtime)
            pulse = await ledger(team)
            assert (
                await previous.call(
                    lambda db: db.execute("SELECT max(version) FROM schema_meta").fetchone()[0]
                )
                == 50
            )
        finally:
            await runtime.close()
            await previous.close()
    upgraded = Database(path, tmp_path, managed=False)
    await upgraded.open()
    try:

        def inspect(db):
            assert (
                db.execute("SELECT max(version) FROM schema_meta").fetchone()[0]
                == migrations.SCHEMA_VERSION
            )
            assert db.execute("PRAGMA quick_check").fetchone()[0] == "ok"
            assert not db.execute("PRAGMA foreign_key_check").fetchall()
            assert row(db, "SELECT * FROM swarm_goal_pulse WHERE id=?", (team.gid,)) == pulse
            saved = schedules.view(db, OWNER, team.sid)
            assert (
                saved["enabled"],
                saved["configEpoch"],
                saved["nextDueMs"],
                saved["recent"],
            ) == (False, 0, None, [])
            assert {
                item["name"]
                for item in rows(db, "SELECT name FROM sqlite_schema WHERE type='index'")
            } >= {"swarm_goal_schedules_due", "swarm_schedule_occurrences_swarm"}

        await upgraded.call(inspect)
    finally:
        await upgraded.close()


@pytest.mark.parametrize(
    ("override",),
    [
        ({"timezone": "Asia/Nowhere"},),
        ({"pulseIntervalMs": True},),
        ({"pulseIntervalMs": 59_999},),
        ({"pulseIntervalMs": 86_400_001},),
        ({"enabled": 1},),
        ({"slots": []},),
        ({"slots": [slot("a", "09:00")] * 25},),
        ({"slots": [slot("a", "09:00"), slot("a", "10:00")]},),
        ({"slots": [slot("A", "09:00")]},),
        ({"slots": [slot("a", "9:00")]},),
        ({"slots": [slot("a", "09:00", weekdays=[True])]},),
        ({"slots": [slot("a", "09:00", weekdays=[])]},),
        ({"slots": [slot("a", "09:00", weekdays=[8])]},),
        ({"slots": [slot("a", "09:00", label="a" * 81)]},),
        ({"slots": [slot("a", "09:00", guidance="a" * 1001)]},),
        ({"quietHours": {"start": "09:00", "end": "09:00"}},),
        ({"quietHours": {"start": "08:00", "end": "10:00"}},),
    ],
)
def test_invalid_configs_raise_domain_error(override):
    with pytest.raises(DomainError, match="INVALID_SWARM_SCHEDULE") as caught:
        schedules.normalize(config(slot("a", "09:00")) | override)
    assert caught.value.status == 400


def test_weekdays_quiet_boundaries_and_stable_simultaneous_slot():
    quiet = {"start": "23:00", "end": "08:00"}
    _, zone, _, slots, _ = schedules.normalize(
        config(
            slot("late", "23:00"),
            slot("early", "07:59"),
            slot("open", "08:00", weekdays=[5, 1, 5]),
            slot("lunch", "12:00", weekdays=[5]),
        )
    )
    assert next(value for value in slots if value["slot"] == "open")["weekdays"] == [1, 5]
    upcoming = schedules.next_occurrence(slots, zone, quiet, at("2026-12-04T12:00"))
    assert upcoming == schedules.Occurrence(at("2026-12-07T08:00"), "open", "2026-12-07", "08:00")
    assert schedules.is_quiet("23:00", quiet) and schedules.is_quiet("07:59", quiet)
    assert not schedules.is_quiet("08:00", quiet)
    same_day = {"start": "12:00", "end": "14:00"}
    assert schedules.is_quiet("12:00", same_day) and not schedules.is_quiet("14:00", same_day)
    _, zone, _, tied, _ = schedules.normalize(config(slot("a", "09:00"), slot("b", "09:00")))
    assert schedules.next_occurrence(tied, zone, None, at("2026-12-04T08:00")).slot == "b"


def test_dst_uses_first_fold_and_skips_nonexistent_weekly_wall_times():
    name = "America/New_York"
    _, zone, _, slots, _ = schedules.normalize(
        config(slot("weekly", "02:30", weekdays=[7]), timezone=name)
    )
    following = schedules.next_occurrence(slots, zone, None, at("2026-03-01T02:30", name))
    assert following.scheduled_ms == at("2026-03-15T02:30", name)
    slots[0]["dailyAt"] = "01:30"
    early = at("2026-11-01T01:30", name)
    late = at("2026-11-01T01:30", name, fold=1)
    assert early < late
    assert schedules.next_occurrence(slots, zone, None, early - 1).scheduled_ms == early
    assert schedules.next_occurrence(slots, zone, None, early).local_date == "2026-11-08"
    assert [item.scheduled_ms for item in schedules.elapsed(slots, zone, early - 1, late)] == [
        early
    ]


async def test_save_starts_after_edit_and_keeps_health_interval_in_sync(goal):
    start = at("2026-12-07T13:00")
    payload = config(slot("morning", "09:00"), slot("afternoon", "15:00"), pulseIntervalMs=300_000)
    saved = await save(goal, payload | {"expectedConfigEpoch": 0}, start)
    assert saved["nextDueMs"] == at("2026-12-07T15:00") and saved["nextSlot"] == "afternoon"
    assert saved["configEpoch"] == 1
    pulse = await ledger(goal)
    assert pulse["pulse_interval_ms"] == 300_000
    assert not await tick(goal, start) and not (await view(goal))["recent"]
    with pytest.raises(DomainError, match="SWARM_SCHEDULE_REVISION_CHANGED") as caught:
        await save(goal, payload | {"expectedConfigEpoch": 0}, start)
    assert caught.value.status == 409
    disabled = await save(goal, payload | {"enabled": False, "expectedConfigEpoch": 1}, start)
    assert disabled["configEpoch"] == 2 and disabled["slots"] == saved["slots"]
    assert disabled["nextDueMs"] is None and disabled["nextSlot"] is None
    assert (await ledger(goal))["config_epoch"] == pulse["config_epoch"]


async def test_downtime_merges_to_latest_once_across_reopen(tmp_path):
    path = tmp_path / "runtime.db"
    store = Database(path, tmp_path, managed=False)
    await store.open()
    runtime = Runtime(store, ConversationModel())
    try:
        team = await create_goal(runtime)
        await save(
            team,
            config(slot("morning", "09:00"), slot("afternoon", "15:00")),
            at("2026-12-07T08:00"),
        )
        stamp = at("2026-12-07T16:00")
        assert await tick(team, stamp) == 1
        assert await tick(team, stamp) == 0
    finally:
        await runtime.close()
        await store.close()

    store = Database(path, tmp_path, managed=False)
    await store.open()
    runtime = Runtime(store, ConversationModel())
    team.runtime = runtime
    try:
        await runtime.scheduler.recover_leases()
        assert await tick(team, stamp + 1) == 0
        jobs = await wake_jobs(team)
        assert len(jobs) == 1
        saved = await view(team)
        assert [(r["slot"], r["outcome"], r["jobId"]) for r in saved["recent"]] == [
            ("afternoon", "queued", jobs[0]["id"]),
            ("morning", "coalesced", None),
        ]
        assert saved["nextDueMs"] == at("2026-12-08T09:00")
        assert saved["lastFiredMs"] == at("2026-12-07T15:00")
    finally:
        await runtime.close()
        await store.close()


async def test_latest_quiet_slot_blocks_catchup_of_earlier_active_slot(goal):
    await save(
        goal,
        config(
            slot("afternoon", "15:00"),
            slot("night", "23:00"),
            quietHours={"start": "23:00", "end": "08:00"},
        ),
        at("2026-12-07T14:00"),
    )
    assert await tick(goal, at("2026-12-08T07:00")) == 0
    actual = await view(goal)
    assert [item["outcome"] for item in actual["recent"]] == ["quiet_hours", "coalesced"]
    assert not await wake_jobs(goal)


@pytest.mark.parametrize(
    "outcome",
    ["paused", "work_pause", "breaker_open", "archived", "no_delegation", "goal_completed"],
)
async def test_due_gate_records_skip_and_does_not_accumulate(goal, outcome):
    await save(goal, config(slot("daily", "09:00")), at("2026-12-07T08:00"))
    if outcome == "paused" or outcome == "archived":
        await write(
            goal,
            lambda db: db.execute(
                "UPDATE swarm_groups SET paused=?,archived=? WHERE id=?",
                (outcome == "paused", outcome == "archived", goal.sid),
            ),
        )
    elif outcome == "work_pause":
        await write(
            goal,
            lambda db: db.execute(
                "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                "VALUES('test-pause','swarm.work.pause',?,'test-pause','{}','queued',1)",
                (goal.sid,),
            ),
        )
    elif outcome == "breaker_open":
        await write(
            goal,
            lambda db: db.execute(
                "UPDATE swarm_goal_pulse SET breaker_opened_ms=1 WHERE id=?",
                (goal.gid,),
            ),
        )
    elif outcome == "no_delegation":
        await write(
            goal,
            lambda db: db.execute(
                "UPDATE swarm_goal_delegations SET revoked_ms=1,revoked_by_message_id=? WHERE id=?",
                (goal.source, goal.gid),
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
    stamp = at("2026-12-07T09:00")
    assert await tick(goal, stamp) == await tick(goal, stamp + 1) == 0
    actual = await view(goal)
    expected = "paused" if outcome == "work_pause" else outcome
    assert actual["lastOutcome"] == expected and actual["nextDueMs"] == at("2026-12-08T09:00")
    assert [(item["outcome"], item["jobId"]) for item in actual["recent"]] == [(expected, None)]
    assert not await wake_jobs(goal)


async def admit(goal, monkeypatch, stamp):
    clock(monkeypatch, stamp)
    goal.runtime.preflight.route_check = AsyncMock(return_value=ROUTE_OK)
    goal.runtime.wakeup.clear()
    await goal.runtime.goal_reconciler.tick()
    assert goal.runtime.wakeup.is_set()
    (job,) = await wake_jobs(goal)
    await goal.runtime.scheduler._execute_job(job)
    (done,) = await wake_jobs(goal)
    assert done["state"] == "done"
    return json.loads(done["payload_json"])


async def test_reconciler_uses_preflight_original_main_and_frozen_focus(goal, monkeypatch):
    stamp = at("2026-12-07T09:00")
    await save(
        goal,
        config(slot("morning", "09:00", label="Reviews", guidance="Check the release evidence.")),
        stamp - 1,
    )
    done = await admit(goal, monkeypatch, stamp)
    goal.runtime.preflight.route_check.assert_awaited()
    marker = {
        "kind": "native_schedule",
        "delegationId": goal.gid,
        "swarmId": goal.sid,
        "slot": "morning",
        "date": "2026-12-07",
        "timezone": ZONE,
        "scheduledAt": "09:00",
        "configEpoch": 1,
    }
    assert done["scheduleTrigger"] == marker and done["batchId"] and done["turnId"]
    turn = await claim(goal.runtime, done["turnId"])
    assert turn["conversation_id"] == goal.cid and turn["trigger_kind"] == "continuation"
    await save(
        goal, config(slot("morning", "09:00", guidance="Different next-round focus.")), stamp
    )
    value = await goal.runtime.db.call(lambda db: load(db, turn))
    plan, prompt = {"currentTurnStart": 0}, [{"role": "user", "content": "Original goal"}]
    project(plan, prompt, value)
    assert plan["coordinationEvidence"]["scheduleTrigger"] == marker
    assert "Check the release evidence." in prompt[1]["content"]
    assert "grants no new authorization" in prompt[1]["content"]
    assert "Different next-round focus." not in prompt[1]["content"]
    assert goal.source in plan["sourceMessageIds"]


@pytest.mark.parametrize("late", ["wake", "turn"])
async def test_date_fence_before_wake_or_main_admission(goal, monkeypatch, late):
    stamp = at("2026-12-07T21:00")
    tomorrow = at("2026-12-08T00:00")
    await save(goal, config(slot("late", "21:00")), stamp - 1)
    if late == "wake":
        assert await tick(goal, stamp) == 1
        clock(monkeypatch, tomorrow)
        (job,) = await wake_jobs(goal)
        marker = json.loads(job["payload_json"])["scheduleTrigger"]
        assert (
            project_date_check(marker, clock=schedules.local_time(tomorrow, ZoneInfo(ZONE)))
            == "expired_schedule_date"
        )
        await goal.runtime.scheduler._execute_job(job)
        (done,) = await wake_jobs(goal)
        assert json.loads(done["payload_json"])["skipped"] == "expired_schedule_date"
    else:
        result = await admit(goal, monkeypatch, stamp)
        clock(monkeypatch, tomorrow)
        with pytest.raises(DomainError, match="SWARM_WAKE_EXPIRED"):
            await goal.runtime.db.call(lambda db: batch_context(db, OWNER, result["turnId"]))


async def test_disabling_cancels_already_queued_native_wake(goal, monkeypatch):
    stamp = at("2026-12-07T09:00")
    cfg = config(slot("morning", "09:00"))
    await save(goal, cfg, stamp - 1)
    assert await tick(goal, stamp) == 1
    await save(goal, cfg | {"enabled": False}, stamp)
    clock(monkeypatch, stamp)
    (job,) = await wake_jobs(goal)
    await goal.runtime.scheduler._execute_job(job)
    (done,) = await wake_jobs(goal)
    assert json.loads(done["payload_json"])["skipped"] == "schedule_changed"


async def test_schedule_http_owner_host_and_concurrent_writers(goal):
    app = create_app(
        goal.runtime, manage_lifecycle=False, socket_auth=SwarmSocketAuth(parent_pid=77)
    )

    async def peer_app(scope, receive, send):
        if (b"x-test-peer", b"host") in scope.get("headers", []):
            scope[PEER_PID] = 77
        await app(scope, receive, send)

    path = f"/v1/swarms/{goal.sid}"
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=peer_app),
        base_url="http://test",
        headers={"X-Roami-Owner": OWNER},
    ) as client:
        initial = (await client.get(path + "/schedule")).json()["data"]
        assert initial["timezone"] == ZONE and initial["recent"] == [] and not initial["enabled"]
        cfg = config(slot("daily", "09:00"), expectedConfigEpoch=0)
        host = {"X-Test-Peer": "host"}
        denied = await client.put(path + "/schedule", json=cfg)
        assert denied.status_code == 403
        assert (
            await client.get(path + "/schedule", headers={"X-Roami-Owner": "other"})
        ).status_code == 404
        invalid = await client.put(path + "/schedule", json=config(), headers=host)
        assert (invalid.status_code, invalid.json()["error"]["code"]) == (
            400,
            "INVALID_SWARM_SCHEDULE",
        )
        goal.runtime.wakeup.clear()
        one, two = await asyncio.gather(
            *(client.put(path + "/schedule", json=cfg, headers=host) for _ in range(2))
        )
        assert sorted([one.status_code, two.status_code]) == [200, 409]
        assert goal.runtime.wakeup.is_set()
        updated = (one if one.status_code == 200 else two).json()["data"]
        assert updated["configEpoch"] == 1
        assert (await client.get(path + "/pulse")).json()["data"]["schedule"] == {
            key: value for key, value in updated.items() if key != "recent"
        }


async def test_zero_plugin_main_can_wait_using_registered_tool(goal, monkeypatch):
    assert goal.runtime.plugin.schedule_source is None
    stamp = now_ms()
    today = schedules.local_time(stamp, ZoneInfo(ZONE))
    await save(goal, config(slot("daily", today.strftime("%H:%M"))), stamp - 60_000)
    latest = (await view(goal))["nextDueMs"]
    done = await admit(goal, monkeypatch, latest)
    turn = await claim(goal.runtime, done["turnId"])
    work = goal.work
    await write(
        goal,
        lambda db: db.execute("UPDATE tasks SET state='succeeded' WHERE id=?", (work["task_id"],)),
    )
    await write(
        goal,
        lambda db: db.execute(
            "UPDATE task_attempts SET state='succeeded',finished_ms=? WHERE id=?",
            (stamp, work["attempt"]["runId"]),
        ),
    )
    binding = {
        "owner": OWNER,
        "conversation": goal.cid,
        "turnId": turn["id"],
        "leaseEpoch": turn["lease_epoch"],
        "originMessageId": goal.source,
    }
    receipt = await invoke(
        goal.runtime,
        binding,
        "swarm_goal_wait",
        {"swarmId": goal.sid, "reason": "Wait for the next review."},
    )
    proof = receipt["schedule"]
    assert receipt["kind"] == "scheduled_goal_wait" and not receipt["goalComplete"]
    assert proof["kind"] == "native_goal_schedule" and proof["configEpoch"] == 1
    assert proof["nextDueMs"] > latest and proof["slot"] == "daily"
    assert proof["delegationId"] == goal.gid and len(proof["scheduleConfigSha256"]) == 64
    assert (
        await goal.runtime.goal_continuation.schedule.current(binding | {"role": "main"}) == receipt
    )


async def test_project_runtime_prefers_native_then_falls_back_only_if_disabled(
    delegated_team, monkeypatch
):
    runtime, service, team, _, _, binding, spec = delegated_team
    goal = await service.enable(OWNER, team["id"], spec, binding=binding)
    sid = team["id"]
    scope = {
        "swarmId": sid,
        "delegationId": goal["delegationId"],
        "mainConversationId": team["mainConversationId"],
        "projectId": "project-a",
    }
    source = runtime.goal_continuation.schedule.source
    legacy = AsyncMock(
        return_value={"kind": "registered_goal_schedule", "verifiedScheduledTrigger": True}
    )
    monkeypatch.setattr(source.fallback, "read", legacy)
    readiness = ProjectReadiness(runtime, source.fallback, native_schedule=source.read_native)
    assert (await source.read(scope))["kind"] == "registered_goal_schedule"
    legacy.reset_mock()
    data = config(slot("daily", "09:00"))
    await runtime.db.call(lambda db: schedules.save(db, OWNER, sid, data), write=True)
    assert (await source.read(scope))["kind"] == "native_goal_schedule"
    native = await readiness.schedule_state(OWNER, scope)
    assert native["kind"] == "native_goal_schedule" and not native["verifiedScheduledTrigger"]
    due = native["nextDueMs"]
    await runtime.db.call(lambda db: schedules.queue_due(db, due), write=True)
    native = await readiness.schedule_state(OWNER, scope)
    assert native["verifiedScheduledTrigger"] and native["scheduledTriggerJobId"]
    legacy.assert_not_awaited()
    await runtime.db.call(
        lambda db: schedules.save(db, OWNER, sid, data | {"enabled": False}), write=True
    )
    assert (await readiness.schedule_state(OWNER, scope))["kind"] == "registered_goal_schedule"
    legacy.assert_awaited_once()
