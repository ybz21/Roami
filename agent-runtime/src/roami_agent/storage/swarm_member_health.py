"""Project the team's durable work history into one health row per member."""

from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_state_machine import receipt_for_run

FAILURE_THRESHOLD = 3


def _failure_streak(db, member):
    # Attempts can be retried within a revision. Only the latest attempt can settle that round.
    rounds = db.execute(
        "SELECT t.id AS task_id,a.id AS run_id,a.state AS run_state,a.finished_ms,"
        "CASE WHEN r.revision=t.revision THEN t.state ELSE ("
        "SELECT substr(e.kind,6) FROM events e WHERE e.task_id=t.id "
        "AND json_extract(e.payload_json,'$.runId')=a.id "
        "AND e.kind IN ('task.succeeded','task.failed','task.cancelled','task.interrupted') "
        "ORDER BY e.id DESC LIMIT 1) END AS outcome "
        "FROM swarm_member_rounds r JOIN tasks t ON t.id=r.task_id "
        "JOIN task_attempts a ON a.id=(SELECT latest.id FROM task_attempts latest "
        "WHERE latest.task_id=r.task_id AND latest.task_revision=r.revision "
        "ORDER BY latest.attempt_no DESC LIMIT 1) "
        "WHERE r.member_id=? AND r.id>? ORDER BY r.id DESC",
        (member["member_id"], member["restored_after_round_id"]),
    )
    failures = 0
    for entry in rounds:
        if entry["run_state"] == "unknown" or entry["finished_ms"] is None:
            continue
        if entry["run_state"] == "succeeded":
            receipt = receipt_for_run(db, entry["task_id"], entry["run_id"])
            if (
                receipt
                and receipt["outcomeKnown"] is not False
                and receipt["inputStopped"] is not False
            ):
                break
        if entry["outcome"] == "failed" and entry["run_state"] in {"failed", "succeeded"}:
            failures += 1
        elif entry["outcome"] in {"succeeded", "cancelled", "interrupted"}:
            break
    return failures


def _work_activity(db, member_id):
    return row(
        db,
        "SELECT MAX(t.updated_ms) AS progress,COALESCE(MAX(CASE "
        "WHEN w.task_id IS NULL THEN w.dispatch_error IS NULL "
        "ELSE t.state NOT IN ('succeeded','failed','cancelled','interrupted') "
        "OR EXISTS(SELECT 1 FROM jobs j WHERE j.aggregate_id=t.id AND j.kind='task.steer' "
        "AND j.state IN ('queued','running')) "
        "OR 'unknown'=(SELECT a.state FROM task_attempts a WHERE a.task_id=t.id "
        "AND a.task_revision=t.revision ORDER BY a.attempt_no DESC LIMIT 1) END),0) AS pending "
        "FROM swarm_member_work b JOIN swarm_work_items w ON w.id=b.work_id "
        "LEFT JOIN tasks t ON t.id=w.task_id WHERE b.member_id=?",
        (member_id,),
    )


def observe(db, swarm_id, stamp):
    for member in rows(
        db,
        "SELECT h.*,m.name FROM swarm_members m JOIN swarm_member_health h ON h.member_id=m.id "
        "WHERE m.swarm_id=? AND m.retired_ms IS NULL ORDER BY m.rowid",
        (swarm_id,),
    ):
        ident = member["member_id"]
        activity = _work_activity(db, ident)
        progress = max(member["last_progress_ms"], activity["progress"] or 0)
        idle_since = None if activity["pending"] else progress
        idle_rounds = (
            0
            if idle_since is None
            else 1 + (member["idle_rounds"] if idle_since == member["idle_since_ms"] else 0)
        )
        failures = _failure_streak(db, member)
        reason = None
        if failures >= FAILURE_THRESHOLD:
            reason = "consecutive_failures"
        elif idle_since is not None and stamp - idle_since >= member["idle_window_ms"]:
            reason = "idle"
        db.execute(
            "UPDATE swarm_member_health SET consecutive_failures=?,idle_rounds=?,last_progress_ms=?,"
            "idle_since_ms=?,suggested_event_id=CASE WHEN ? THEN suggested_event_id END,"
            "suggestion_reason=CASE WHEN ? THEN suggestion_reason END WHERE member_id=?",
            (
                failures,
                idle_rounds,
                progress,
                idle_since,
                reason is not None,
                reason is not None,
                ident,
            ),
        )
        if reason and member["suggested_event_id"] is None:
            yield ident, member["name"], reason


def record_suggestion(db, member_id, reason, event_id):
    db.execute(
        "UPDATE swarm_member_health SET suggested_event_id=?,suggestion_reason=? WHERE member_id=?",
        (event_id, reason, member_id),
    )


def reset_after_restore(db, member_id, stamp):
    db.execute(
        "UPDATE swarm_member_health SET consecutive_failures=0,idle_rounds=0,last_progress_ms=?,"
        "idle_since_ms=NULL,suggested_event_id=NULL,suggestion_reason=NULL,restored_after_round_id="
        "COALESCE((SELECT MAX(id) FROM swarm_member_rounds WHERE member_id=?),0) WHERE member_id=?",
        (stamp, member_id, member_id),
    )


def record_rollover(db, member_id):
    db.execute(
        "UPDATE swarm_member_health SET rollover_generations=rollover_generations+1 WHERE member_id=?",
        (member_id,),
    )


def member_views(db, team, waiting_members):
    main = row(
        db,
        "SELECT t.state FROM conversations c JOIN turns t ON t.branch_id=c.active_branch_id "
        "WHERE c.id=? ORDER BY CASE t.state WHEN 'running' THEN 0 WHEN 'queued' THEN 1 "
        "ELSE 2 END,t.created_ms DESC,t.rowid DESC LIMIT 1",
        (team["conversation_id"],),
    )
    main_state = main["state"] if main else "idle"
    result = [
        {
            "id": "main",
            "name": None,
            "state": "degraded" if main_state in {"failed", "interrupted"} else "healthy",
            "executionState": main_state,
            "lastProgressMs": None,
            "retiredAtMs": None,
            "retirementSuggestion": None,
        }
    ]
    for member in rows(
        db,
        "SELECT m.id,m.name,m.retired_ms,h.*,t.state AS task_state,a.state AS attempt_state,"
        "w.dispatch_error FROM swarm_members m JOIN swarm_member_health h ON h.member_id=m.id "
        "LEFT JOIN swarm_work_items w ON w.id=m.current_work_id "
        "LEFT JOIN tasks t ON t.id=w.task_id "
        "LEFT JOIN task_attempts a ON a.id=(SELECT latest.id FROM task_attempts latest "
        "WHERE latest.task_id=t.id AND latest.task_revision=t.revision "
        "ORDER BY latest.attempt_no DESC LIMIT 1) WHERE m.swarm_id=? ORDER BY m.rowid",
        (team["id"],),
    ):
        retired = member["retired_ms"] is not None
        suggestion = member["suggested_event_id"]
        execution = (
            "unknown" if member["attempt_state"] == "unknown" else member["task_state"] or "idle"
        )
        degraded = (
            execution in {"failed", "interrupted", "unknown"}
            or member["consecutive_failures"] > 0
            or suggestion is not None
            or member["dispatch_error"] is not None
        )
        if retired:
            state = "retired"
        elif member["id"] in waiting_members:
            state = "waiting_approval"
        else:
            state = "degraded" if degraded else "healthy"
        result.append(
            {
                "id": member["id"],
                "name": member["name"],
                "state": state,
                "executionState": execution,
                "lastProgressMs": member["last_progress_ms"],
                "retiredAtMs": member["retired_ms"],
                "consecutiveFailures": member["consecutive_failures"],
                "idleRounds": member["idle_rounds"],
                "idleSinceMs": member["idle_since_ms"],
                "rolloverGenerations": member["rollover_generations"],
                "retirementSuggestion": {
                    "eventId": suggestion,
                    "reason": member["suggestion_reason"],
                    "noticeCode": "MEMBER_RETIREMENT_SUGGESTED",
                }
                if suggestion is not None and not retired
                else None,
            }
        )
    return result
