"""Observe due goals and admit real inputs through the original Main."""

import json

from roami_agent.dispatch.approval_resume import queue_ready
from roami_agent.dispatch.preflight_gate import EVIDENCE_PENDING, RETRYABLE
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.replies.notifications import Notifications
from roami_agent.storage import approval_gate
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage import swarm_goal_schedules as schedules
from roami_agent.storage import swarm_member_health as member_health
from roami_agent.storage.database import row
from roami_agent.storage.runtime_retention import archived_record
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_work_pause import active_pause
from roami_agent.storage.transcript_repository import pending_question
from roami_agent.storage.workspace_reservations import WAIT_REASON

SCAN_INTERVAL_SECONDS = 1


def advance(db, job_id, *, preflight=None, half_open=False):
    job = row(db, "SELECT * FROM jobs WHERE id=? AND kind=?", (job_id, pulse.KIND))
    if not job:
        archived = archived_record(db, "jobs", job_id)
        if archived and archived["kind"] == pulse.KIND:
            return json.loads(archived["payload_json"])
    if not job or job["state"] not in {"queued", "running", "done"}:
        raise DomainError("SWARM_PULSE_NOT_CURRENT", 409)
    occurrence = pulse.occurrence_for_job(job)
    goal = pulse.by_id(db, occurrence.goal_id)

    def observe_members(stamp):
        for member_id, name, reason in member_health.observe(db, team["id"], stamp):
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
            member_health.record_suggestion(db, member_id, reason, event_id)
        waiting_members = {
            card["memberId"]
            for card in approval_gate.pending_cards(db, team["owner_id"], team["id"])
        }
        return {
            member["id"]: member["state"]
            for member in member_health.member_views(db, team, waiting_members)
        }

    def finish(outcome, **details):
        return pulse.complete(
            db, job, goal, now_ms(), outcome, observe_members=observe_members, **details
        )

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
    waiting = pending_question(db, team["active_branch_id"]) or approval_gate.waiting(
        db, team["id"], delegation["id"]
    )
    degraded = pulse.degraded_member(db, delegation)
    signals = {"paused": paused, "waiting": waiting, "degraded": degraded}
    if batch:
        return finish("advanced", batch=batch, **signals)
    code, fence = preflight or (None, None)
    if paused:
        return finish("observed", **signals, **({"reason": code} if code else {}))
    if goal["breaker_opened_ms"] is not None:
        if half_open and code:
            if code in pulse.TRANSIENT_RETRYABLE and code != WAIT_REASON:
                deferred = pulse.defer_transient(
                    db,
                    job,
                    goal,
                    now_ms(),
                    code,
                    paused=paused,
                    waiting=waiting,
                    preflight=(fence, False),
                    half_open=True,
                    observe_members=observe_members,
                )
                if deferred is not None:
                    return deferred
            return finish(
                "observed",
                reason=code,
                half_open_probe=(fence, code),
                **(signals | {"waiting": waiting or code == EVIDENCE_PENDING}),
            )
        return finish("observed", **signals, **({"reason": code} if code else {}))
    if half_open and not code:
        return finish("observed", preflight=(fence, False), half_open_recovered=True, **signals)
    if code == WAIT_REASON:
        return finish("observed", reason=code, preflight=(fence, False), **signals)
    if code in pulse.TRANSIENT_RETRYABLE:
        deferred = pulse.defer_transient(
            db,
            job,
            goal,
            now_ms(),
            code,
            paused=paused,
            waiting=waiting,
            preflight=(fence, False),
            observe_members=observe_members,
        )
        if deferred is not None:
            return deferred
        return finish(
            "blocked",
            reason=code,
            preflight=(fence, False),
            **(signals | {"degraded": True}),
        )
    if code:
        severe = code != EVIDENCE_PENDING and code not in RETRYABLE
        return finish(
            "handoff" if code == EVIDENCE_PENDING else "blocked",
            reason=code,
            preflight=(fence, severe),
            **(signals | {"degraded": True, "waiting": waiting or code == EVIDENCE_PENDING}),
        )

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
    def __init__(self, database, wakeup, preflight=None):
        self.db, self.wakeup, self.preflight = database, wakeup, preflight

    async def tick(self):
        def tick(db):
            stamp = now_ms()
            return (
                pulse.queue_due(db, stamp) + schedules.queue_due(db, stamp) + queue_ready(db, stamp)
            )

        if await self.db.call(tick, write=True):
            self.wakeup.set()

    async def run(self, job):
        def select(db):
            occurrence = pulse.occurrence_for_job(job)
            goal = pulse.by_id(db, occurrence.goal_id)
            if (
                not goal
                or goal["next_due_ms"] is None
                or goal["config_epoch"] != occurrence.config_epoch
                or goal["last_consumed_window"] >= occurrence.occurrence_window
                or pulse.admission(db, occurrence)
            ):
                return None
            team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (goal["swarm_id"],))
            try:
                pulse.authorize(
                    db, team["owner_id"], team["id"], goal["delegation_id"], allow_paused=True
                )
            except DomainError as exc:
                if exc.status >= 500:
                    raise
                return None
            paused = bool(team["paused"] or active_pause(db, team["id"]))
            breaker_open = goal["breaker_opened_ms"] is not None
            half_open = breaker_open and pulse.half_open_due(goal, now_ms(), paused=paused)
            observe = paused or (breaker_open and not half_open)
            return team, observe, half_open

        selected = await self.db.call(select) if self.preflight else None
        if selected:
            team, observe, half_open = selected
            await self.preflight.run(
                team["owner_id"],
                team["id"],
                reset=half_open,
                observe=observe,
                half_open=half_open,
                dispatch=lambda db, code, fence: advance(
                    db, job["id"], preflight=(code, fence), half_open=half_open
                ),
            )
        else:
            await self.db.call(lambda db: advance(db, job["id"]), write=True)
        self.wakeup.set()
