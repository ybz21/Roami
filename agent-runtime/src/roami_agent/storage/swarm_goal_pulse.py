"""Host-owned goal cadence, pulse outcomes and coordination identities."""

import json
from typing import NamedTuple

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.runtime_retention import archived_job_key
from roami_agent.storage.swarm_delegations import current_delegation

KIND = "swarm.goal.pulse"
DEFAULT_INTERVAL_MS = 900_000
MAX_BUSY_PULSES = 12


class PulseOccurrence(NamedTuple):
    goal_id: str
    pulse_id: str
    occurrence_window: int
    config_epoch: int

    @property
    def key(self):
        return pulse_key(self.goal_id, self.config_epoch, self.occurrence_window)


def pulse_key(goal_id, config_epoch, occurrence_window):
    return f"{KIND}:{goal_id}:{config_epoch}:{occurrence_window}"


def configure(db, swarm_id, delegation_id, interval_ms=DEFAULT_INTERVAL_MS, *, stamp=None):
    if type(interval_ms) is not int or interval_ms <= 0:
        raise DomainError("INVALID_SWARM_PULSE_INTERVAL")
    stamp = now_ms() if stamp is None else stamp
    window = stamp // interval_ms
    db.execute(
        "INSERT INTO swarm_goal_pulse(id,swarm_id,delegation_id,state,pulse_interval_ms,"
        "last_consumed_window,next_due_ms,updated_ms) VALUES(?,?,?,'healthy',?,?,?,?) "
        "ON CONFLICT(swarm_id,delegation_id) DO UPDATE SET pulse_interval_ms=excluded.pulse_interval_ms,"
        "config_epoch=config_epoch+1,last_consumed_window=excluded.last_consumed_window,"
        "next_due_ms=excluded.next_due_ms,updated_ms=excluded.updated_ms "
        "WHERE swarm_goal_pulse.pulse_interval_ms!=excluded.pulse_interval_ms AND next_due_ms IS NOT NULL",
        (
            delegation_id,
            swarm_id,
            delegation_id,
            interval_ms,
            window,
            (window + 1) * interval_ms,
            stamp,
        ),
    )


def queue_due(db, stamp):
    queued = 0
    for goal in rows(
        db,
        "SELECT p.* FROM swarm_goal_pulse p WHERE p.next_due_ms<=? AND NOT EXISTS("
        "SELECT 1 FROM jobs j WHERE j.kind='swarm.goal.pulse' AND j.aggregate_id=p.id "
        "AND j.state IN ('queued','running') AND json_extract(j.payload_json,'$.configEpoch')=p.config_epoch) "
        "ORDER BY p.next_due_ms,p.id LIMIT 100",
        (stamp,),
    ):
        window = stamp // goal["pulse_interval_ms"]
        key = pulse_key(goal["id"], goal["config_epoch"], window)
        if window <= goal["last_consumed_window"] or archived_job_key(db, key):
            continue
        queued += db.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES(?,?,?,?,?,'queued',?) ON CONFLICT(dedupe_key) DO NOTHING",
            (
                identity(),
                KIND,
                goal["id"],
                key,
                encoded(
                    {
                        "configEpoch": goal["config_epoch"],
                        "occurrenceWindow": window,
                        "pulseIntervalMs": goal["pulse_interval_ms"],
                    }
                ),
                stamp,
            ),
        ).rowcount
    return queued


def recover(db, stamp):
    db.execute("UPDATE jobs SET state='queued' WHERE kind=? AND state='running'", (KIND,))
    return queue_due(db, stamp)


def occurrence_for_job(job):
    payload = json.loads(job["payload_json"])
    return PulseOccurrence(
        job["aggregate_id"], job["id"], payload["occurrenceWindow"], payload["configEpoch"]
    )


def admission(db, occurrence):
    saved = row(db, "SELECT * FROM swarm_pulse_admissions WHERE pulse_id=?", (occurrence.pulse_id,))
    if saved is None:
        return None
    if (saved["goal_id"], saved["occurrence_window"], saved["config_epoch"]) != (
        occurrence.goal_id,
        occurrence.occurrence_window,
        occurrence.config_epoch,
    ):
        raise DomainError("SWARM_PULSE_NOT_CURRENT", 409)
    return {"batchId": saved["batch_id"], "turnId": saved["turn_id"]}


def assert_current(db, occurrence):
    goal = row(
        db,
        "SELECT * FROM swarm_goal_pulse WHERE id=? AND config_epoch=? AND next_due_ms IS NOT NULL "
        "AND last_consumed_window<?",
        (occurrence.goal_id, occurrence.config_epoch, occurrence.occurrence_window),
    )
    job = row(
        db,
        "SELECT * FROM jobs WHERE id=? AND dedupe_key=? AND kind=? AND state IN ('queued','running')",
        (occurrence.pulse_id, occurrence.key, KIND),
    )
    if not goal or not job or occurrence_for_job(job) != occurrence:
        raise DomainError("SWARM_PULSE_NOT_CURRENT", 409)
    return goal


def authorize(db, owner, swarm_id, delegation_id, *, allow_paused=False):
    from roami_agent.storage.swarm_goal_checkpoint import goal_completed

    delegation = current_delegation(db, owner, swarm_id, delegation_id, allow_paused=allow_paused)
    if goal_completed(db, owner, delegation):
        raise DomainError("SWARM_GOAL_COMPLETED", 409)
    return delegation


def record_admission(db, occurrence, batch_id, turn_id, stamp):
    db.execute(
        "INSERT INTO swarm_pulse_admissions(pulse_id,goal_id,config_epoch,occurrence_window,"
        "batch_id,turn_id,state,created_ms) VALUES(?,?,?,?,?,?,'admitted',?)",
        (
            occurrence.pulse_id,
            occurrence.goal_id,
            occurrence.config_epoch,
            occurrence.occurrence_window,
            batch_id,
            turn_id,
            stamp,
        ),
    )


def settle_admissions(db, goal_id):
    db.execute(
        "UPDATE swarm_pulse_admissions SET state='settled' WHERE goal_id=? AND state='admitted' "
        "AND EXISTS(SELECT 1 FROM turns t WHERE t.id=turn_id AND t.state IN ('completed','failed','interrupted'))",
        (goal_id,),
    )


def health_state(*, paused, breaker_open, waiting, degraded):
    if paused:
        return "paused"
    if breaker_open:
        return "stalled"
    if waiting:
        return "waiting_approval"
    return "degraded" if degraded else "healthy"


def complete(
    db,
    job,
    goal,
    stamp,
    outcome,
    *,
    batch=None,
    reason=None,
    retire=False,
    paused=False,
    waiting=False,
    degraded=False,
):
    job = row(db, "SELECT * FROM jobs WHERE id=?", (job["id"],))
    payload = json.loads(job["payload_json"])
    if job["state"] == "done":
        return payload
    occurrence = occurrence_for_job(job)
    breaker = goal["breaker_opened_ms"]
    attempts = goal["breaker_attempts"] if breaker is not None else 0
    if breaker is None and reason == "MAIN_BUSY":
        attempts = goal["breaker_attempts"] + 1
        if attempts >= MAX_BUSY_PULSES:
            breaker = stamp
    state = health_state(
        paused=paused, breaker_open=breaker is not None, waiting=waiting, degraded=degraded
    )
    completion_window = stamp // payload["pulseIntervalMs"]
    changed = db.execute(
        "UPDATE swarm_goal_pulse SET last_consumed_window=max(last_consumed_window,?,?),"
        "next_due_ms=CASE WHEN ? THEN NULL ELSE (max(last_consumed_window,?,?)+1)*pulse_interval_ms END,"
        "last_pulse_ms=max(coalesce(last_pulse_ms,?),?),state=?,breaker_attempts=?,breaker_opened_ms=?,"
        "stall_reason=?,stall_since_ms=?,updated_ms=max(updated_ms,?) "
        "WHERE id=? AND config_epoch=? AND next_due_ms IS NOT NULL AND last_consumed_window<?",
        (
            occurrence.occurrence_window,
            completion_window,
            retire,
            occurrence.occurrence_window,
            completion_window,
            stamp,
            stamp,
            state,
            attempts,
            breaker,
            "MAIN_BUSY" if breaker is not None else None,
            breaker,
            stamp,
            occurrence.goal_id,
            occurrence.config_epoch,
            occurrence.occurrence_window,
        ),
    ).rowcount
    result = {**payload, "completionWindow": completion_window, "outcome": outcome, **(batch or {})}
    if not changed:
        result.update(outcome="skipped", reason="SWARM_PULSE_NOT_CURRENT")
    elif reason:
        result["reason"] = reason
    if changed and state != goal["state"]:
        result.update(previousState=goal["state"], state=state)
    db.execute(
        "INSERT INTO swarm_pulse_events(goal_id,pulse_ms,outcome,detail_json) VALUES(?,?,?,?)",
        (
            occurrence.goal_id,
            stamp,
            result["outcome"],
            encoded({"pulseId": occurrence.pulse_id, **result}),
        ),
    )
    db.execute(
        "UPDATE jobs SET state='done',payload_json=? WHERE id=?",
        (encoded(result), occurrence.pulse_id),
    )
    return result
