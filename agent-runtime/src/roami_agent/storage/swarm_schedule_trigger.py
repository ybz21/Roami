"""Persist an occurrence for an existing delegated goal before starting its turn."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage import swarm_goal_schedules as schedules
from roami_agent.storage.database import event, row
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_delegations import current_delegation
from roami_agent.storage.workspace_reservations import LEASE_MS, WAIT_REASON

KIND = "swarm.goal.wake"
MAX_BLOCKED_ATTEMPTS = 12
MAX_BACKOFF_MS = 5 * 60 * 1000


def queue(db, owner, swarm_id, delegation_id, trigger, *, stamp=None):
    goal = current_delegation(db, owner, swarm_id, delegation_id, allow_paused=True)
    marker = trigger.marker()
    if marker.get("delegationId") != goal["id"]:
        raise DomainError("SWARM_DELEGATION_REQUIRED", 409)
    key = KIND + ":" + hashlib.sha256(encoded(marker).encode()).hexdigest()
    existing = row(db, "SELECT id,payload_json FROM jobs WHERE dedupe_key=?", (key,))
    if existing:
        saved = json.loads(existing["payload_json"])
        saved.pop("acceptedMs", None)
        return {"jobId": existing["id"], **saved}
    payload = {"swarmId": swarm_id, "ownerId": owner, "scheduleTrigger": marker}
    job_id = identity()
    stamp = now_ms() if stamp is None else stamp
    db.execute(
        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
        "VALUES(?,?,?,?,?,'queued',?)",
        (job_id, KIND, swarm_id, key, encoded(payload | {"acceptedMs": stamp}), stamp),
    )
    return {"jobId": job_id, **payload}


def check(db, payload, goal, plugin_check=None):
    marker = payload["scheduleTrigger"]
    if marker.get("kind") == schedules.NATIVE_KIND:
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (payload["swarmId"],))
        return schedules.trigger_check(db, marker, team, goal, now_ms())
    return plugin_check(marker) if plugin_check else None


def advance(
    db,
    job_id,
    *,
    check_trigger=None,
    on_failure=None,
    on_blocked=None,
    preflight=None,
):
    job = row(db, "SELECT * FROM jobs WHERE id=? AND kind=?", (job_id, KIND))
    if not job or job["state"] not in {"queued", "running", "done"}:
        raise DomainError("SWARM_WAKE_NOT_CURRENT", 409)
    payload = json.loads(job["payload_json"])
    if job["state"] == "done":
        return payload

    def finish(**outcome):
        result = {**payload, **outcome}
        db.execute(
            "UPDATE jobs SET state='done',payload_json=? WHERE id=?", (encoded(result), job_id)
        )
        return result

    team = row(
        db,
        "SELECT archived,conversation_id FROM swarm_groups WHERE id=? AND owner_id=?",
        (payload["swarmId"], payload["ownerId"]),
    )
    if not team or team["archived"]:
        return finish(skipped="team_unavailable")
    circuit_open = False
    try:
        marker = payload["scheduleTrigger"]
        native = marker.get("kind") == schedules.NATIVE_KIND
        goal = current_delegation(
            db, payload["ownerId"], payload["swarmId"], marker["delegationId"], allow_paused=native
        )
        if reason := check(db, payload, goal, check_trigger):
            return finish(skipped=reason)
        existing = row(
            db,
            "SELECT b.id AS batchId,b.turn_id AS turnId FROM swarm_coordination_batches b "
            "JOIN jobs j ON j.aggregate_id=b.turn_id AND j.kind='turn.run' "
            "WHERE b.delegation_id=? AND json_extract(j.payload_json,'$.scheduleTrigger')=json(?)",
            (marker["delegationId"], encoded(marker)),
        )
        if existing:
            return finish(**existing)
        code, fence, severe = preflight or (None, None, False)
        if fence:
            breaker = row(
                db,
                "SELECT breaker_opened_ms FROM swarm_goal_pulse WHERE id=?",
                (marker["delegationId"],),
            )
            if (
                breaker and breaker["breaker_opened_ms"] is not None
            ) or code == "SWARM_CIRCUIT_OPEN":
                return finish(skipped="SWARM_CIRCUIT_OPEN", circuit="open", recoveryFence=fence)
            if code == WAIT_REASON:
                db.execute(
                    "UPDATE jobs SET state='queued',available_ms=? WHERE id=?",
                    (now_ms() + LEASE_MS, job_id),
                )
                return {**payload, "waiting": code}
            if code:
                circuit_open = pulse.scheduled_breaker(
                    db, marker["delegationId"], now_ms(), code, (fence, severe)
                )
        if code:
            raise DomainError(code, 409)
        batch = enqueue(
            db,
            payload["ownerId"],
            payload["swarmId"],
            schedule_trigger=marker,
            schedule_focus=schedules.trigger_focus(db, marker) if native else None,
        )
    except DomainError as exc:
        if (preflight is None or preflight[0] != exc.code) and exc.code not in (
            pulse.RETRYABLE
            | {
                "MAIN_WAITING_USER",
                "SWARM_COORDINATION_PAUSED",
            }
        ):
            if on_failure:
                on_failure(db, job_id, payload, exc.code)
            return finish(skipped=exc.code)
        attempts = job["attempts"] + 1
        if circuit_open or attempts >= MAX_BLOCKED_ATTEMPTS:
            diagnostic = {
                "swarmId": payload["swarmId"],
                "jobId": job_id,
                "scheduleTrigger": marker,
                "error": exc.code,
                "circuit": "open",
                "attempts": attempts,
            }
            cid = team["conversation_id"]
            event(db, cid, KIND + ".blocked", diagnostic, key=KIND + ".blocked:" + job_id)
            if on_blocked:
                on_blocked(db, cid, payload["ownerId"], diagnostic)
            db.execute("UPDATE jobs SET attempts=? WHERE id=?", (attempts, job_id))
            details = {"recoveryFence": preflight[1]} if preflight else {}
            return finish(skipped=exc.code, circuit="open", attempts=attempts, **details)
        delay = (
            pulse.transient_backoff_ms(attempts)
            if exc.code in pulse.TRANSIENT_RETRYABLE
            else min(MAX_BACKOFF_MS, 1000 * 2 ** (attempts - 1))
        )
        db.execute(
            "UPDATE jobs SET state='queued',attempts=?,available_ms=? WHERE id=?",
            (attempts, now_ms() + delay, job_id),
        )
        return {**payload, "waiting": exc.code}
    if fence:
        pulse.scheduled_breaker(db, marker["delegationId"], now_ms(), None, (fence, False))
    return finish(**batch)
