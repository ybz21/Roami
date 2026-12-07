"""Readmit prepared approvals through preflight and the original Main scheduler."""

import json
import logging

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.replies.approval_notices import notify_escalation
from roami_agent.storage import approval_gate
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage.database import row
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_repository import group
from roami_agent.storage.swarm_work_pause import active_pause

KIND = "swarm.approval.resume"
RETRY_MS = 30_000
log = logging.getLogger(__name__)


def queue_ready(db, stamp):
    queued = 0
    ready, escalated = approval_gate.scan(db, stamp, notify_escalation)
    for owner, sid in escalated:
        try:
            pulse.refresh_approval_state(db, group(db, owner, sid))
        except Exception:
            log.exception("Could not refresh approval health for swarm %s", sid)
    for intent, version in ready:
        if intent["resume_run_id"] and row(
            db,
            "SELECT 1 FROM turns WHERE id=? AND (state IN ('queued','running') OR finished_ms>?)",
            (intent["resume_run_id"], stamp - RETRY_MS),
        ):
            continue
        marker = {
            "ownerId": intent["owner_id"],
            "swarmId": intent["swarm_id"],
            "delegationId": intent["delegation_id"],
            "intentId": intent["id"],
            "baseVersionId": version["id"],
        }
        queued += db.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES(?,?,?,?,?,'queued',?) ON CONFLICT(dedupe_key) DO UPDATE SET "
            "state='queued',available_ms=excluded.available_ms WHERE jobs.state='done' AND jobs.lease_owner IS NULL",
            (
                identity(),
                KIND,
                intent["swarm_id"],
                f"{KIND}:{intent['id']}:{version['id']}",
                encoded(marker),
                stamp,
            ),
        ).rowcount
    return queued


class ApprovalResume:
    def __init__(self, database, wakeup, preflight):
        self.db, self.wakeup, self.preflight = database, wakeup, preflight

    async def run(self, job):
        marker = json.loads(job["payload_json"])
        owner, sid = marker["ownerId"], marker["swarmId"]

        def target(db):
            try:
                return approval_gate.resumable(
                    db, owner, sid, marker["intentId"], marker["baseVersionId"]
                )
            except DomainError as exc:
                if exc.status != 404:
                    raise
                return None

        def observing(db):
            team = group(db, owner, sid)
            return bool(
                team["paused"]
                or active_pause(db, sid)
                or pulse.breaker_open(db, marker["delegationId"])
            )

        def advance(db, code, _fence):
            if not row(db, "SELECT 1 FROM jobs WHERE id=? AND state='queued'", (job["id"],)):
                return
            if selected := target(db):
                intent, version = selected
                if not code and not observing(db):
                    try:
                        batch = enqueue(
                            db,
                            owner,
                            sid,
                            approval_resume={
                                key: marker[key]
                                for key in ("intentId", "baseVersionId", "delegationId")
                            },
                        )
                    except DomainError as exc:
                        if exc.status >= 500:
                            raise
                    else:
                        approval_gate.bind_resume(db, intent, version, batch["turnId"])
                        db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],))
                        return
                db.execute(
                    "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + RETRY_MS, job["id"])
                )
            else:
                db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],))

        if not await self.db.call(target):
            await self.db.call(lambda db: advance(db, None, None), write=True)
        else:
            await self.preflight.run(
                owner, sid, observe=await self.db.call(observing), dispatch=advance
            )
        self.wakeup.set()
