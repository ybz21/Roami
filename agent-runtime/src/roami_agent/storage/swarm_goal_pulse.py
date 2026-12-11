"""Host-owned goal cadence, pulse outcomes and coordination identities."""

import json
import os
from typing import NamedTuple

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage import approval_gate
from roami_agent.storage import swarm_recovery_attempts as recovery_attempts
from roami_agent.storage.database import row, rows
from roami_agent.storage.external_action_reconciliation import has_unresolved_actions
from roami_agent.storage.runtime_retention import archived_job_key
from roami_agent.storage.swarm_delegations import current_delegation
from roami_agent.storage.workspace_reservations import WAIT_REASON

KIND = "swarm.goal.pulse"
DEFAULT_INTERVAL_MS = 900_000
MAX_BUSY_PULSES = 12
HALF_OPEN_COOLDOWN_MS = 15 * 60 * 1000
EXHAUSTED_REPROBE_COOLDOWN_MS = 6 * 60 * 60 * 1000
TRANSIENT_BACKOFF_SCHEDULE_MS = (30_000, 120_000, 300_000)
EVIDENCE_PENDING = "SWARM_RECOVERY_EVIDENCE_PENDING"
SELF_HEAL_EXHAUSTED = "SWARM_SELF_HEAL_EXHAUSTED"

# L1 transient faults record observation/backoff without tripping the team circuit breaker.
TRANSIENT_RETRYABLE = frozenset(
    {
        "SESSION_NOT_IDLE",
        "WORKSPACE_BUSY",
        "SESSION_WORKSPACE_OCCUPIED",
        WAIT_REASON,
        "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
        "MODEL_GATEWAY_PREFLIGHT_FAILED",
        "MODEL_GATEWAY_PREFLIGHT_UNCONFIRMED",
        "MODEL_GATEWAY_UNAVAILABLE",
        "MODEL_GATEWAY_TIMEOUT",
        "MODEL_GATEWAY_RATE_LIMITED",
        "MODEL_GATEWAY_ROUTE_CHANGED",
        "MODEL_PROVIDER_UNAVAILABLE",
        "MODEL_RATE_LIMITED",
        "MODEL_TIMEOUT",
        "MODEL_HTTP_429",
        "MODEL_HTTP_502",
        "MODEL_HTTP_503",
        "MODEL_HTTP_504",
        "AGENT_RUNTIME_UNAVAILABLE",
        "CODING_EXECUTOR_UNAVAILABLE",
        "CODING_EXECUTOR_TIMEOUT",
    }
)
RETRYABLE = TRANSIENT_RETRYABLE | {"MAIN_BUSY"}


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


def configure(db, swarm_id, delegation_id, interval_ms=None, *, stamp=None):
    if interval_ms is None:
        from roami_agent.storage.swarm_goal_schedules import pulse_interval

        interval_ms = pulse_interval(db, swarm_id)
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


def by_id(db, goal_id):
    return row(db, "SELECT * FROM swarm_goal_pulse WHERE id=?", (goal_id,))


def breaker_open(db, delegation_id, *, due_only=False):
    return bool(
        row(
            db,
            "SELECT 1 FROM swarm_goal_pulse WHERE id=? AND breaker_opened_ms IS NOT NULL "
            "AND (? OR next_due_ms IS NOT NULL)",
            (delegation_id, not due_only),
        )
    )


def current_runtime_version():
    return (os.environ.get("ROAMI_AGENT_VERSION") or "").strip()


def recoverable_goal(db, swarm_id):
    return row(
        db,
        "SELECT p.swarm_id,p.delegation_id,p.stall_reason,p.breaker_opened_ms,p.heal_actions_json "
        "FROM swarm_goal_pulse p JOIN swarm_goal_delegations d "
        "ON d.id=p.delegation_id WHERE p.swarm_id=? AND p.next_due_ms IS NOT NULL "
        "AND (p.breaker_attempts>0 OR p.breaker_opened_ms IS NOT NULL) AND d.revoked_ms IS NULL",
        (swarm_id,),
    )


def exhausted_reprobe_reason(db, goal, stamp, *, runtime_version=None):
    if not goal or goal["breaker_opened_ms"] is None or goal["stall_reason"] != SELF_HEAL_EXHAUSTED:
        return None
    opened_ms = goal["breaker_opened_ms"]
    version = current_runtime_version() if runtime_version is None else runtime_version.strip()
    last_reprobe = recovery_attempts.latest_exhausted_reprobe(db, goal["swarm_id"], opened_ms)
    recorded_version = (
        (last_reprobe["runtime_version"] or "")
        if last_reprobe
        else (_heal_actions(goal).get("exhaustedVersion") or "")
    )
    if version and version != recorded_version:
        return "runtime_version_changed"
    last_activity_ms = recovery_attempts.latest_heal_activity_ms(db, goal["swarm_id"], opened_ms)
    anchor_ms = max(opened_ms, last_activity_ms or 0)
    if stamp - anchor_ms >= EXHAUSTED_REPROBE_COOLDOWN_MS:
        return "cooldown_elapsed"
    return None


def _heal_actions(goal):
    raw = goal.get("heal_actions_json") if goal else None
    if not raw:
        return {}
    try:
        parsed = json.loads(raw)
    except (ValueError, TypeError):
        return {}
    return parsed if isinstance(parsed, dict) else {}


def transient_backoff_ms(failure_count):
    index = min(max(failure_count, 1) - 1, len(TRANSIENT_BACKOFF_SCHEDULE_MS) - 1)
    return TRANSIENT_BACKOFF_SCHEDULE_MS[index]


def half_open_due(goal, stamp, *, paused=False):
    if paused or not goal or goal["breaker_opened_ms"] is None:
        return False
    if goal["stall_reason"] == EVIDENCE_PENDING:
        return False
    probe = _heal_actions(goal).get("halfOpenProbe")
    if isinstance(probe, dict) and type(probe.get("nextRetryMs")) is int:
        return stamp >= probe["nextRetryMs"]
    last_probe_ms = (
        probe.get("atMs") if isinstance(probe, dict) and type(probe.get("atMs")) is int else 0
    )
    return (stamp - max(goal["breaker_opened_ms"], last_probe_ms)) >= HALF_OPEN_COOLDOWN_MS


def reset_breaker(db, delegation_id, state, fence, *, half_open=False, stamp=None):
    stamp = now_ms() if stamp is None else stamp
    payload = {"fenceToken": fence}
    if half_open:
        payload["halfOpenRecoveredAtMs"] = stamp
    db.execute(
        "UPDATE swarm_goal_pulse SET breaker_attempts=0,breaker_opened_ms=NULL,"
        "stall_reason=NULL,stall_since_ms=NULL,state=?,heal_actions_json=?,updated_ms=? "
        "WHERE id=?",
        (state, encoded(payload), stamp, delegation_id),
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


def degraded_member(db, delegation):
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


def health_state(*, paused, breaker_open, waiting, degraded):
    if paused:
        return "paused"
    if breaker_open:
        return "stalled"
    if waiting:
        return "waiting_approval"
    return "degraded" if degraded else "healthy"


def refresh_approval_state(db, team):
    from roami_agent.storage.swarm_work_pause import active_pause
    from roami_agent.storage.transcript_repository import pending_question

    branch = row(
        db, "SELECT active_branch_id FROM conversations WHERE id=?", (team["conversation_id"],)
    )
    unresolved = has_unresolved_actions(db, team["conversation_id"])
    for goal in rows(
        db,
        "SELECT p.* FROM swarm_goal_pulse p JOIN swarm_goal_delegations d ON d.id=p.delegation_id "
        "WHERE p.swarm_id=? AND p.next_due_ms IS NOT NULL AND d.revoked_ms IS NULL",
        (team["id"],),
    ):
        delegation = current_delegation(
            db, team["owner_id"], team["id"], goal["delegation_id"], allow_paused=True
        )
        waiting = approval_gate.waiting(db, team["id"], delegation["id"])
        state = health_state(
            paused=bool(team["paused"] or active_pause(db, team["id"])),
            breaker_open=goal["breaker_opened_ms"] is not None,
            waiting=waiting or unresolved or pending_question(db, branch["active_branch_id"]),
            degraded=degraded_member(db, delegation),
        )
        if state != goal["state"]:
            db.execute(
                "UPDATE swarm_goal_pulse SET state=?,updated_ms=? WHERE id=?",
                (state, now_ms(), goal["id"]),
            )


def _transient_heal_actions(goal, stamp, reason, fence, *, next_retry_ms=None):
    prev = _heal_actions(goal)
    prior_count = prev.get("transientFailures", 0)
    count = prior_count + 1 if type(prior_count) is int and prior_count >= 0 else 1
    backoff_ms = transient_backoff_ms(count)
    payload = {
        "tier": "L1",
        "transientCode": reason,
        "transientFailures": count,
        "lastTransientMs": stamp,
        "backoffMs": backoff_ms,
    }
    if next_retry_ms is not None:
        payload["nextRetryMs"] = next_retry_ms
    if fence:
        payload["fenceToken"] = fence
    return encoded(payload), count, backoff_ms


def _half_open_transient_actions(goal, stamp, reason, fence, *, next_retry_ms=None):
    prev_actions = _heal_actions(goal)
    prev_probe = prev_actions.get("halfOpenProbe")
    prior_count = prev_probe.get("transientFailures", 0) if isinstance(prev_probe, dict) else 0
    count = prior_count + 1 if type(prior_count) is int and prior_count >= 0 else 1
    backoff_ms = transient_backoff_ms(count)
    retry_at = stamp + backoff_ms if next_retry_ms is None else next_retry_ms
    payload = {
        "halfOpenProbe": {
            "status": "blocked",
            "code": reason,
            "tier": "L1",
            "atMs": stamp,
            "transientFailures": count,
            "backoffMs": backoff_ms,
            "nextRetryMs": retry_at,
        }
    }
    if prev_actions.get("exhaustedVersion"):
        payload["exhaustedVersion"] = prev_actions["exhaustedVersion"]
    if fence:
        payload["fenceToken"] = fence
    return encoded(payload), count, backoff_ms, retry_at


def _recomputed_health_state(db, goal):
    from roami_agent.storage.swarm_work_pause import active_pause
    from roami_agent.storage.transcript_repository import pending_question

    team = row(
        db,
        "SELECT g.*,c.active_branch_id FROM swarm_groups g JOIN conversations c "
        "ON c.id=g.conversation_id WHERE g.id=?",
        (goal["swarm_id"],),
    )
    if not team:
        return goal["state"]
    try:
        delegation = current_delegation(
            db, team["owner_id"], team["id"], goal["delegation_id"], allow_paused=True
        )
    except DomainError:
        return goal["state"]
    waiting = (
        approval_gate.waiting(db, team["id"], delegation["id"])
        or has_unresolved_actions(db, team["conversation_id"])
        or pending_question(db, team["active_branch_id"])
    )
    return health_state(
        paused=bool(team["paused"] or active_pause(db, team["id"])),
        breaker_open=False,
        waiting=waiting,
        degraded=degraded_member(db, delegation),
    )


def breaker_state(goal, stamp, reason, preflight):
    if goal["breaker_opened_ms"] is not None:
        return goal["breaker_attempts"], goal["breaker_opened_ms"], goal["stall_reason"]
    if reason in TRANSIENT_RETRYABLE:
        return goal["breaker_attempts"], None, None
    if reason == "MAIN_BUSY" or (preflight and reason):
        attempts = goal["breaker_attempts"] + 1
        severe = bool(preflight and preflight[1])
        if severe or attempts >= MAX_BUSY_PULSES:
            return attempts, stamp, reason
        return attempts, None, None
    return 0, None, None


def scheduled_breaker(db, delegation_id, stamp, reason, preflight):
    goal = row(
        db,
        "SELECT * FROM swarm_goal_pulse WHERE id=? AND next_due_ms IS NOT NULL",
        (delegation_id,),
    )
    if goal is None:
        return False
    if goal["breaker_opened_ms"] is not None:
        return True
    attempts, breaker, stall_reason = breaker_state(goal, stamp, reason, preflight)
    prev_transient = _heal_actions(goal).get("transientFailures", 0)
    if reason in TRANSIENT_RETRYABLE:
        if reason == WAIT_REASON:
            return False
        heal_actions, _, _ = _transient_heal_actions(
            goal, stamp, reason, preflight[0] if preflight else None
        )
        state = health_state(
            paused=goal["state"] == "paused",
            breaker_open=False,
            waiting=False,
            degraded=True,
        )
        db.execute(
            "UPDATE swarm_goal_pulse SET state=?,heal_actions_json=?,updated_ms=? "
            "WHERE id=? AND config_epoch=?",
            (state, heal_actions, stamp, delegation_id, goal["config_epoch"]),
        )
        return False
    if not attempts and not goal["breaker_attempts"] and not prev_transient:
        return False
    state = (
        _recomputed_health_state(db, goal)
        if not reason
        else health_state(
            paused=goal["state"] == "paused",
            breaker_open=breaker is not None,
            waiting=reason == EVIDENCE_PENDING,
            degraded=True,
        )
    )
    heal_actions = (
        encoded({"fenceToken": preflight[0]})
        if preflight
        else (encoded({}) if not reason and prev_transient else None)
    )
    db.execute(
        "UPDATE swarm_goal_pulse SET breaker_attempts=?,breaker_opened_ms=?,stall_reason=?,"
        "stall_since_ms=?,state=?,heal_actions_json=coalesce(?,heal_actions_json),updated_ms=? "
        "WHERE id=? AND config_epoch=?",
        (
            attempts,
            breaker,
            stall_reason,
            breaker,
            state,
            heal_actions,
            stamp,
            delegation_id,
            goal["config_epoch"],
        ),
    )
    return breaker is not None


def defer_transient(
    db,
    job,
    goal,
    stamp,
    reason,
    *,
    paused=False,
    waiting=False,
    preflight=None,
    half_open=False,
    observe_members=None,
):
    job = row(db, "SELECT * FROM jobs WHERE id=?", (job["id"],))
    payload = json.loads(job["payload_json"])
    if job["state"] == "done":
        return payload
    occurrence = occurrence_for_job(job)
    next_window_ms = (occurrence.occurrence_window + 1) * payload["pulseIntervalMs"]
    fence = preflight[0] if preflight else None
    if half_open and goal["breaker_opened_ms"] is not None:
        heal_actions, _, backoff_ms, retry_at = _half_open_transient_actions(
            goal, stamp, reason, fence
        )
        state = health_state(paused=paused, breaker_open=True, waiting=waiting, degraded=True)
    else:
        prev = _heal_actions(goal)
        prior_count = prev.get("transientFailures", 0)
        count = prior_count + 1 if type(prior_count) is int and prior_count >= 0 else 1
        backoff_ms = transient_backoff_ms(count)
        retry_at = stamp + backoff_ms
        heal_actions, _, _ = _transient_heal_actions(
            goal, stamp, reason, fence, next_retry_ms=retry_at
        )
        state = health_state(paused=paused, breaker_open=False, waiting=waiting, degraded=True)
    if retry_at >= next_window_ms:
        return None
    changed = db.execute(
        "UPDATE swarm_goal_pulse SET state=?,heal_actions_json=?,updated_ms=max(updated_ms,?) "
        "WHERE id=? AND config_epoch=? AND next_due_ms IS NOT NULL AND last_consumed_window<?",
        (
            state,
            heal_actions,
            stamp,
            occurrence.goal_id,
            occurrence.config_epoch,
            occurrence.occurrence_window,
        ),
    ).rowcount
    if not changed:
        return None
    db.execute(
        "UPDATE jobs SET state='queued',attempts=attempts+1,available_ms=? WHERE id=?",
        (retry_at, occurrence.pulse_id),
    )
    result = {
        **payload,
        "outcome": "deferred",
        "reason": reason,
        "backoffMs": backoff_ms,
        "nextAvailableMs": retry_at,
        **({"recoveryFence": fence} if fence else {}),
        **({"previousState": goal["state"], "state": state} if state != goal["state"] else {}),
    }
    detail = {"pulseId": occurrence.pulse_id, **result, "state": state}
    if observe_members is not None:
        detail["members"] = observe_members(stamp)
    db.execute(
        "INSERT INTO swarm_pulse_events(goal_id,pulse_ms,outcome,detail_json) VALUES(?,?,?,?)",
        (occurrence.goal_id, stamp, "deferred", encoded(detail)),
    )
    return result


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
    preflight=None,
    half_open_probe=None,
    half_open_recovered=False,
    observe_members=None,
):
    job = row(db, "SELECT * FROM jobs WHERE id=?", (job["id"],))
    payload = json.loads(job["payload_json"])
    if job["state"] == "done":
        return payload
    occurrence = occurrence_for_job(job)
    attempts, breaker, stall_reason = breaker_state(goal, stamp, reason, preflight)
    stall_since = goal["stall_since_ms"] if goal["breaker_opened_ms"] is not None else breaker
    if half_open_probe is not None and breaker is not None:
        probe_fence, probe_code = half_open_probe
        if probe_code in TRANSIENT_RETRYABLE:
            heal_actions, _, _, _ = _half_open_transient_actions(
                goal, stamp, probe_code, probe_fence
            )
        else:
            if stall_reason != SELF_HEAL_EXHAUSTED or probe_code == EVIDENCE_PENDING:
                stall_reason = probe_code
            if probe_code == EVIDENCE_PENDING:
                waiting = True
            exhausted_version = None
            if stall_reason == SELF_HEAL_EXHAUSTED:
                # Stamp runtime version only on first exhaustion latch; later observe probes preserve it.
                exhausted_version = _heal_actions(goal).get("exhaustedVersion") or (
                    current_runtime_version() if goal["stall_reason"] != SELF_HEAL_EXHAUSTED else ""
                )
            heal_actions = encoded(
                {
                    "fenceToken": probe_fence,
                    "halfOpenProbe": {
                        "status": "blocked",
                        "code": probe_code,
                        "atMs": stamp,
                        **({"evidencePending": True} if probe_code == EVIDENCE_PENDING else {}),
                    },
                    **({"exhaustedVersion": exhausted_version} if exhausted_version else {}),
                }
            )
    elif half_open_recovered and preflight:
        heal_actions = encoded({"fenceToken": preflight[0], "halfOpenRecoveredAtMs": stamp})
    elif reason in TRANSIENT_RETRYABLE and reason != WAIT_REASON:
        heal_actions, _, _ = _transient_heal_actions(
            goal, stamp, reason, preflight[0] if preflight else None
        )
    elif preflight:
        exhausted_version = None
        if breaker is not None and stall_reason == SELF_HEAL_EXHAUSTED:
            exhausted_version = _heal_actions(goal).get("exhaustedVersion") or (
                current_runtime_version() if goal["stall_reason"] != SELF_HEAL_EXHAUSTED else ""
            )
        heal_actions = encoded(
            {
                "fenceToken": preflight[0],
                **({"exhaustedVersion": exhausted_version} if exhausted_version else {}),
            }
        )
    elif not reason and _heal_actions(goal).get("transientFailures"):
        heal_actions = encoded({})
    else:
        heal_actions = None
    state = health_state(
        paused=paused, breaker_open=breaker is not None, waiting=waiting, degraded=degraded
    )
    completion_window = stamp // payload["pulseIntervalMs"]
    changed = db.execute(
        "UPDATE swarm_goal_pulse SET last_consumed_window=max(last_consumed_window,?,?),"
        "next_due_ms=CASE WHEN ? THEN NULL ELSE (max(last_consumed_window,?,?)+1)*pulse_interval_ms END,"
        "last_pulse_ms=max(coalesce(last_pulse_ms,?),?),state=?,breaker_attempts=?,breaker_opened_ms=?,"
        "stall_reason=?,stall_since_ms=?,heal_actions_json=coalesce(?,heal_actions_json),updated_ms=max(updated_ms,?) "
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
            stall_reason,
            stall_since,
            heal_actions,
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
    if changed and preflight:
        result["recoveryFence"] = preflight[0]
    if changed and half_open_recovered:
        result["halfOpenRecovered"] = True
    if changed and state != goal["state"]:
        result.update(previousState=goal["state"], state=state)
    detail = {"pulseId": occurrence.pulse_id, **result}
    if changed and outcome != "skipped":
        detail["state"] = state
        if observe_members is not None:
            detail["members"] = observe_members(stamp)
    db.execute(
        "INSERT INTO swarm_pulse_events(goal_id,pulse_ms,outcome,detail_json) VALUES(?,?,?,?)",
        (
            occurrence.goal_id,
            stamp,
            result["outcome"],
            encoded(detail),
        ),
    )
    db.execute(
        "UPDATE jobs SET state='done',payload_json=? WHERE id=?",
        (encoded(result), occurrence.pulse_id),
    )
    return result
