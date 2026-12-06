"""Observe due goals and admit real inputs through the original Main."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.replies.notifications import Notifications
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage import swarm_member_health
from roami_agent.storage.database import row
from roami_agent.storage.runtime_retention import archived_record
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_work_pause import active_pause
from roami_agent.storage.transcript_repository import pending_question

SCAN_INTERVAL_SECONDS = 1


def _degraded_member(db, delegation):
    return (
        row(
            db,
            "SELECT 1 FROM swarm_members m JOIN swarm_work_items w ON w.id=m.current_work_id "
            "JOIN tasks t ON t.id=w.task_id WHERE m.swarm_id=? AND m.retired_ms IS NULL "
            "AND m.id IN (SELECT value FROM json_each(?)) AND t.origin_conversation_id=? "
            "AND (t.state IN ('failed','interrupted') OR EXISTS(SELECT 1 FROM jobs j "
            "JOIN events e ON e.event_key='swarm.recovery.overdue:queue:'||j.id "
            "WHERE t.state='queued' AND j.aggregate_id=t.id AND j.kind='task.run' AND j.state='queued') "
            "OR EXISTS(SELECT 1 FROM task_attempts a "
            "WHERE a.id=(SELECT latest.id FROM task_attempts latest WHERE latest.task_id=t.id "
            "AND latest.task_revision=t.revision ORDER BY latest.attempt_no DESC LIMIT 1) "
            "AND a.state='unknown')) LIMIT 1",
            (
                delegation["swarm_id"],
                delegation["member_ids_json"],
                delegation["mainConversationId"],
            ),
        )
        is not None
    )


def advance(db, job_id):
    job = row(db, "SELECT * FROM jobs WHERE id=? AND kind=?", (job_id, pulse.KIND))
    if not job:
        archived = archived_record(db, "jobs", job_id)
        if archived and archived["kind"] == pulse.KIND:
            return json.loads(archived["payload_json"])
    if not job or job["state"] not in {"queued", "running", "done"}:
        raise DomainError("SWARM_PULSE_NOT_CURRENT", 409)
    occurrence = pulse.occurrence_for_job(job)
    goal = row(db, "SELECT * FROM swarm_goal_pulse WHERE id=?", (occurrence.goal_id,))

    def finish(outcome, **details):
        stamp = now_ms()
        result = pulse.complete(db, job, goal, stamp, outcome, **details)
        if job["state"] != "done" and result["outcome"] != "skipped":
            for member_id, name, reason in swarm_member_health.observe(db, team["id"], stamp):
                event_id = Notifications.publish_system_in_transaction(
                    db,
                    team["owner_id"],
                    team["conversation_id"],
                    source="suggestion",
                    dedupe_key=f"member-retirement:{member_id}:{job_id}",
                    priority="normal",
                    notice_code="MEMBER_RETIREMENT_SUGGESTED",
                    notice_args={"member": name},
                )
                swarm_member_health.record_suggestion(db, member_id, reason, event_id)
        return result

    batch = pulse.admission(db, occurrence)
    if job["state"] == "done" or goal["config_epoch"] != occurrence.config_epoch:
        return finish("skipped", batch=batch)
    pulse.settle_admissions(db, goal["id"])
    team = row(
        db,
        "SELECT g.*,c.active_branch_id FROM swarm_groups g JOIN conversations c ON c.id=g.conversation_id "
        "WHERE g.id=?",
        (goal["swarm_id"],),
    )
    try:
        delegation = pulse.authorize(
            db, team["owner_id"], team["id"], goal["delegation_id"], allow_paused=True
        )
    except DomainError as exc:
        if exc.status >= 500:
            raise
        return finish("skipped", reason=exc.code, retire=True, batch=batch)

    paused = bool(team["paused"] or active_pause(db, team["id"]))
    waiting = pending_question(db, team["active_branch_id"])
    degraded = _degraded_member(db, delegation)
    signals = {"paused": paused, "waiting": waiting, "degraded": degraded}
    if batch:
        return finish("advanced", batch=batch, **signals)
    if paused or goal["breaker_opened_ms"] is not None:
        return finish("observed", **signals)

    db.execute("SAVEPOINT pulse_admission")
    try:
        batch = enqueue(db, team["owner_id"], team["id"], pulse_occurrence=occurrence)
    except DomainError as exc:
        db.execute("ROLLBACK TO pulse_admission")
        if exc.status >= 500:
            raise
        if exc.code == "MAIN_WAITING_USER":
            return finish("handoff", reason=exc.code, **signals)
        return finish("blocked", reason=exc.code, **(signals | {"degraded": True}))
    finally:
        db.execute("RELEASE pulse_admission")
    return finish("advanced" if batch else "observed", batch=batch, **signals)


class GoalReconciler:
    def __init__(self, database, wakeup):
        self.db, self.wakeup = database, wakeup

    async def tick(self):
        if await self.db.call(lambda db: pulse.queue_due(db, now_ms()), write=True):
            self.wakeup.set()

    async def run(self, job):
        await self.db.call(lambda db: advance(db, job["id"]), write=True)
        self.wakeup.set()
