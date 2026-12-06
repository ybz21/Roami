"""Persist an occurrence for an existing delegated goal before starting its turn."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event, row
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_delegations import current_delegation

KIND = "swarm.goal.wake"
MAX_BLOCKED_ATTEMPTS = 12
MAX_BACKOFF_MS = 5 * 60 * 1000


def queue(db, owner, swarm_id, delegation_id, trigger):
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
    stamp = now_ms()
    db.execute(
        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
        "VALUES(?,?,?,?,?,'queued',?)",
        (job_id, KIND, swarm_id, key, encoded(payload | {"acceptedMs": stamp}), stamp),
    )
    return {"jobId": job_id, **payload}


def advance(db, job_id, *, check_trigger=None, on_failure=None, on_blocked=None):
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
    try:
        marker = payload["scheduleTrigger"]
        current_delegation(db, payload["ownerId"], payload["swarmId"], marker["delegationId"])
        if check_trigger and (reason := check_trigger(marker)):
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
        batch = enqueue(db, payload["ownerId"], payload["swarmId"], schedule_trigger=marker)
    except DomainError as exc:
        if exc.code not in {"MAIN_BUSY", "MAIN_WAITING_USER", "SWARM_COORDINATION_PAUSED"}:
            if on_failure:
                on_failure(db, job_id, payload, exc.code)
            return finish(skipped=exc.code)
        attempts = job["attempts"] + 1
        if attempts >= MAX_BLOCKED_ATTEMPTS:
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
            return finish(skipped=exc.code, circuit="open", attempts=attempts)
        delay = min(MAX_BACKOFF_MS, 1000 * 2 ** (attempts - 1))
        db.execute(
            "UPDATE jobs SET state='queued',attempts=?,available_ms=? WHERE id=?",
            (attempts, now_ms() + delay, job_id),
        )
        return {**payload, "waiting": exc.code}
    return finish(**batch)
