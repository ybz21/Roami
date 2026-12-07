"""Fault injection through the persistent goal pulse and member lifecycle."""

import json

import pytest
from test_runtime import ConversationModel
from test_swarm_goal_pulse import (
    DAY,
    OWNER,
    claim,
    complete,
    configure,
    create_goal,
    due,
    finish,
    write,
)

from roami_agent.app import Runtime
from roami_agent.dispatch.swarm_delegations import SwarmDelegations
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.storage import database, migrations
from roami_agent.storage.database import Database, row
from roami_agent.storage.swarm_state_machine import reconcile_rounds

NOTICE_CODE = "MEMBER_RETIREMENT_SUGGESTED"


@pytest.fixture
async def work_goal(store):
    runtime = Runtime(store, ConversationModel())
    try:
        yield await create_goal(runtime, with_work=True)
    finally:
        await runtime.close()


async def member_health(goal, member_id):
    return await goal.runtime.db.call(
        lambda db: row(db, "SELECT * FROM swarm_member_health WHERE member_id=?", (member_id,))
    )


async def notices(goal):
    page = await goal.runtime.notifications.page(OWNER, conversation_id=goal.cid)
    return [item for item in page["items"] if item.get("notice_code") == NOTICE_CODE]


async def report_round(goal, revision, *, state="failed", retry=False):
    task_id = goal.work["task_id"]

    def inject(db):
        if revision > 1 or retry:
            db.execute(
                "INSERT INTO task_attempts(id,task_id,task_revision,attempt_no,executor_kind,"
                "launch_id,state,lease_epoch,started_ms) VALUES(?,?,?,?,?,?,'running',0,?)",
                (identity(), task_id, revision, 2 if retry else 1, "cli", identity(), now_ms()),
            )
        db.execute("UPDATE tasks SET revision=?,state='running' WHERE id=?", (revision, task_id))
        reconcile_rounds(db, task_id=task_id)
        return row(
            db,
            "SELECT id FROM task_attempts WHERE task_id=? AND task_revision=? "
            "ORDER BY attempt_no DESC LIMIT 1",
            (task_id, revision),
        )["id"]

    run_id = await write(goal, inject)
    known = state != "unknown"
    await goal.runtime.tasks.report(
        OWNER,
        task_id,
        run_id,
        revision,
        {"state": state if known else "failed", "outcomeKnown": known, "inputStopped": known},
    )
    job = await goal.runtime.db.call(
        lambda db: row(db, "SELECT * FROM jobs WHERE dedupe_key=?", ("verify:" + run_id,))
    )
    await goal.runtime.dispatch.verify(job)


async def test_three_failed_revisions_publish_one_notice_and_keep_the_member(
    work_goal, monkeypatch
):
    goal = work_goal
    runtime = goal.runtime
    member_id = goal.work["memberId"]
    await configure(goal)
    await report_round(goal, 1)
    await complete(goal, await due(goal, 1800), 1800, monkeypatch)
    assert (await member_health(goal, member_id))["consecutive_failures"] == 1

    await report_round(goal, 1, retry=True)
    await complete(goal, await due(goal, 2700), 2700, monkeypatch)
    assert (await member_health(goal, member_id))["consecutive_failures"] == 1
    await report_round(goal, 2)
    await complete(goal, await due(goal, 3600), 3600, monkeypatch)
    assert (await member_health(goal, member_id))["consecutive_failures"] == 2
    assert not await notices(goal)

    await report_round(goal, 3)
    job = await due(goal, 4500)
    await complete(goal, job, 4500, monkeypatch)
    await complete(goal, job, 4500, monkeypatch)
    await complete(goal, await due(goal, 5400), 5400, monkeypatch)
    (notice,) = await notices(goal)
    assert notice["message_id"] is None and notice["notice_args"] == {"member": "Verifier"}
    assert "建议退休团队成员 Verifier" in notice["summary"]
    health = await member_health(goal, member_id)
    assert health["consecutive_failures"] == 3
    assert health["suggested_event_id"] == notice["id"]
    assert health["suggestion_reason"] == "consecutive_failures"
    snapshot = await runtime.swarms.snapshot(OWNER, goal.sid, include_memory=False)
    assert [member["id"] for member in snapshot["members"]] == [member_id]
    assert not snapshot["retiredMembers"]
    assert snapshot["work"][0]["task_id"] == goal.work["task_id"]

    legacy = (await runtime.notifications.list(OWNER))[0]
    content = json.loads(legacy["content_json"])
    assert content["noticeCode"] == NOTICE_CODE and content["noticeArgs"] == {"member": "Verifier"}
    settings = await runtime.notification_policy.get(OWNER)
    settings["enabled"]["suggestion"] = True
    settings["hidePreview"] = False
    await runtime.notification_policy.replace(OWNER, settings)
    claim_result = await runtime.deliveries.claim(OWNER)
    assert claim_result["system"] and claim_result["eventId"] == notice["id"]
    assert claim_result["body"] == content["text"] == notice["summary"]
    assert not await runtime.deliveries.claim(OWNER)

    await report_round(goal, 4, state="succeeded")
    await complete(goal, await due(goal, 6300), 6300, monkeypatch)
    health = await member_health(goal, member_id)
    assert health["consecutive_failures"] == 0 and health["suggested_event_id"] is None
    await report_round(goal, 5, state="unknown")
    await complete(goal, await due(goal, 7200), 7200, monkeypatch)
    assert (await member_health(goal, member_id))["consecutive_failures"] == 0
    assert len(await notices(goal)) == 1


async def test_idle_window_ignores_queued_work_and_health_rows_equal_members_after_200_pulses(
    work_goal, monkeypatch
):
    goal = work_goal
    runtime = goal.runtime
    queued = goal.work["memberId"]
    idle = (
        await runtime.swarms.register_members(
            OWNER,
            goal.sid,
            {
                "commandKey": "idle-role",
                "expectedRevision": 3,
                "members": [
                    {"name": "Editor", "executor": "codex", "duty": "Edit the notes."},
                ],
            },
        )
    )["members"][0]["id"]
    start = now_ms()
    await write(
        goal,
        lambda db: db.execute(
            "UPDATE swarm_member_health SET last_progress_ms=? WHERE member_id=?", (start, idle)
        ),
    )
    await configure(goal, start, DAY)
    first = (start // DAY + 1) * DAY
    for index in range(200):
        stamp = first + index * DAY
        await complete(goal, await due(goal, stamp), stamp, monkeypatch)
        counts = await runtime.db.call(
            lambda db: row(
                db,
                "SELECT "
                "(SELECT count(*) FROM swarm_member_health) AS health,"
                "(SELECT count(*) FROM swarm_members) AS members",
            )
        )
        assert counts["health"] == counts["members"] == 2
        if stamp < start + 7 * DAY:
            assert not await notices(goal)
        else:
            assert (await member_health(goal, idle))["suggestion_reason"] == "idle"
    assert (await member_health(goal, idle))["idle_rounds"] == 200
    assert (await member_health(goal, queued))["idle_rounds"] == 0
    (notice,) = await notices(goal)
    assert notice["notice_args"] == {"member": "Editor"}
    snapshot = await runtime.swarms.snapshot(OWNER, goal.sid, include_memory=False)
    assert {member["id"] for member in snapshot["members"]} == {queued, idle}
    assert not snapshot["retiredMembers"]


async def test_suggested_member_can_be_explicitly_retired_and_restored(work_goal, monkeypatch):
    goal = work_goal
    runtime = goal.runtime
    member_id = goal.work["memberId"]
    await configure(goal)
    for revision in range(1, 4):
        await report_round(goal, revision)
    await complete(goal, await due(goal, 1800), 1800, monkeypatch)
    request = {
        "action": "retire",
        "memberIds": [member_id],
        "expectedRevision": 3,
        "commandKey": "retire",
    }
    with pytest.raises(DomainError, match="SWARM_MEMBER_DELEGATION_ACTIVE"):
        await runtime.swarms.change_members(OWNER, goal.sid, request)
    user = await runtime.conversations.accept(OWNER, goal.cid, "revoke", "End the delegation.")
    turn = await claim(runtime, user["turnId"])
    await SwarmDelegations(runtime.db).revoke(
        OWNER,
        goal.sid,
        {"commandKey": "revoke", "expectedDelegationRevision": 1},
        binding={"conversation": goal.cid, "turnId": turn["id"], "leaseEpoch": turn["lease_epoch"]},
    )
    await finish(runtime, turn)
    await write(
        goal,
        lambda db: db.execute(
            "UPDATE jobs SET state='done' WHERE aggregate_id=?", (goal.work["task_id"],)
        ),
    )
    await write(
        goal,
        lambda db: db.execute(
            "UPDATE swarm_member_health SET rollover_generations=2 WHERE member_id=?", (member_id,)
        ),
    )
    paused = await runtime.swarms.change_members(
        OWNER, goal.sid, {**request, "action": "pause_intake", "commandKey": "pause-intake"}
    )
    before = await runtime.swarms.member(OWNER, goal.sid, member_id)
    retired = await runtime.swarms.change_members(
        OWNER, goal.sid, {**request, "expectedRevision": paused["revision"]}
    )
    assert retired["members"][0]["retiredAtMs"]
    snapshot = await runtime.swarms.snapshot(OWNER, goal.sid, include_memory=False)
    assert not snapshot["members"]
    assert [member["id"] for member in snapshot["retiredMembers"]] == [member_id]
    await runtime.swarms.change_members(
        OWNER,
        goal.sid,
        {
            **request,
            "action": "restore",
            "expectedRevision": retired["revision"],
            "commandKey": "restore",
        },
    )
    after = await runtime.swarms.member(OWNER, goal.sid, member_id)
    assert after["rounds"] == before["rounds"]
    assert after["member"]["instance"] == before["member"]["instance"]
    assert after["member"]["memoryPath"] == before["member"]["memoryPath"]
    assert before["member"]["intakePaused"] is True and after["member"]["intakePaused"] is True
    health = await member_health(goal, member_id)
    assert health["consecutive_failures"] == 0 and health["suggested_event_id"] is None
    assert health["rollover_generations"] == 2


@pytest.mark.parametrize("version", [43, 48])
async def test_upgrade_preserves_health_and_shared_posts(tmp_path, monkeypatch, version):
    path = tmp_path / "database/agents/runtime.db"
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", version)
        old.setattr(database, "SCHEMA_VERSION", version)
        old.setattr(
            "roami_agent.storage.swarm_goal_schedules.pulse_interval", lambda db, sid: 900_000
        )
        previous = Database(path, tmp_path, managed=False)
        await previous.open()
        runtime = Runtime(previous, ConversationModel())
        try:
            goal = await create_goal(runtime)
            member = await previous.call(lambda db: row(db, "SELECT * FROM swarm_members"))
            await previous.call(
                lambda db: db.execute(
                    "INSERT INTO swarm_posts(swarm_id,author,text,created_ms) VALUES(?,'human','Original group post',1)",
                    (goal.sid,),
                ),
                write=True,
            )
        finally:
            await runtime.close()
            await previous.close()
    upgraded = Database(path, tmp_path, managed=False)
    await upgraded.open()
    try:
        assert await upgraded.call(
            lambda db: [
                entry[0] for entry in db.execute("SELECT version FROM schema_meta ORDER BY version")
            ]
        ) == list(range(1, migrations.SCHEMA_VERSION + 1))
        assert await upgraded.call(
            lambda db: row(
                db, "SELECT intake_paused FROM swarm_members WHERE id=?", (member["id"],)
            )
        ) == {"intake_paused": 0}
        assert await upgraded.call(
            lambda db: row(
                db,
                "SELECT text,private_member_id,private_work_id,private_task_revision FROM swarm_posts WHERE swarm_id=?",
                (goal.sid,),
            )
        ) == {
            "text": "Original group post",
            "private_member_id": None,
            "private_work_id": None,
            "private_task_revision": None,
        }
        health = await upgraded.call(lambda db: row(db, "SELECT * FROM swarm_member_health"))
        assert (
            health["member_id"] == member["id"]
            and health["last_progress_ms"] == member["created_ms"]
        )
        assert health["rollover_generations"] == 0 and health["suggested_event_id"] is None
        assert not await upgraded.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall())
        assert (await SwarmDelegations(upgraded).current(OWNER, goal.sid))["id"] == goal.gid
    finally:
        await upgraded.close()
