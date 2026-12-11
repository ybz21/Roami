"""Persist the host's recovery steps and fence receipts."""

from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row

SELF_HEAL_WINDOW_MS = 15 * 60 * 1000
SELF_HEAL_MAX_ATTEMPTS = 2
REBUILD_STARTED_STEP = "session_rebuild_started"
REBUILD_STEP = "session_rebuild"
REVIVAL_STARTED_STEP = "session_revival_started"
REVIVAL_STEP = "session_revival"


def latest(db, sid):
    return row(
        db,
        "SELECT fence_token,step,status FROM swarm_recovery_attempts "
        "WHERE swarm_id=? ORDER BY id DESC LIMIT 1",
        (sid,),
    )


def recent_attempt_count(db, sid, target, step, stamp, opened_ms):
    since_ms = stamp - SELF_HEAL_WINDOW_MS
    # A half-open cooldown does not replenish attempts for the same breaker.
    if opened_ms is not None:
        since_ms = min(since_ms, opened_ms)
    # Only a confirmed refusal before launch releases a recorded attempt from the budget.
    saved = row(
        db,
        "SELECT COUNT(*) AS count FROM swarm_recovery_attempts started "
        "WHERE started.swarm_id=? AND started.step=? AND started.created_ms>=? "
        "AND json_extract(started.detail_json,'$.target')=? AND NOT EXISTS("
        "SELECT 1 FROM swarm_recovery_attempts refused "
        "WHERE refused.swarm_id=started.swarm_id AND refused.fence_token=started.fence_token "
        "AND refused.id>started.id AND refused.step=? "
        "AND json_extract(refused.detail_json,'$.refusedAttemptId')="
        "json_extract(started.detail_json,'$.attemptId'))",
        (sid, step, since_ms, target, REBUILD_STEP),
    )
    return int(saved["count"]) if saved else 0


def record(db, sid, fence, step, status, *, stamp=None, **detail):
    stamp = now_ms() if stamp is None else stamp
    db.execute(
        "INSERT INTO swarm_recovery_attempts(swarm_id,fence_token,step,status,detail_json,created_ms) "
        "VALUES(?,?,?,?,?,?)",
        (sid, fence, step, status, encoded(detail), stamp),
    )
    return {"step": step, "status": status, "createdMs": stamp, **detail}
