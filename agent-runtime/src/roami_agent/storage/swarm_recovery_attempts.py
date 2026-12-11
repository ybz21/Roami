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
EXHAUSTED_REPROBE_STEP = "exhausted_reprobe"


def latest(db, sid):
    return row(
        db,
        "SELECT fence_token,step,status FROM swarm_recovery_attempts "
        "WHERE swarm_id=? ORDER BY id DESC LIMIT 1",
        (sid,),
    )


_UNREFUNDED_ATTEMPT_SQL = (
    "NOT EXISTS("
    "SELECT 1 FROM swarm_recovery_attempts refused "
    "WHERE refused.swarm_id=started.swarm_id AND refused.fence_token=started.fence_token "
    "AND refused.id>started.id AND refused.step=? "
    "AND json_extract(refused.detail_json,'$.refusedAttemptId')="
    "json_extract(started.detail_json,'$.attemptId'))"
)


def latest_exhausted_reprobe(db, sid, opened_ms):
    # Only count a reprobe receipt as consumed once at least one non-refunded attempt started after it.
    return row(
        db,
        "SELECT rp.id,rp.created_ms,"
        "json_extract(rp.detail_json,'$.runtimeVersion') AS runtime_version "
        "FROM swarm_recovery_attempts rp "
        "WHERE rp.swarm_id=? AND rp.step=? AND rp.created_ms>=? "
        "AND EXISTS("
        "SELECT 1 FROM swarm_recovery_attempts started "
        "WHERE started.swarm_id=rp.swarm_id AND started.id>rp.id "
        f"AND started.step IN (?,?) AND {_UNREFUNDED_ATTEMPT_SQL}) "
        "ORDER BY rp.id DESC LIMIT 1",
        (
            sid,
            EXHAUSTED_REPROBE_STEP,
            opened_ms,
            REVIVAL_STARTED_STEP,
            REBUILD_STARTED_STEP,
            REBUILD_STEP,
        ),
    )


def latest_heal_activity_ms(db, sid, opened_ms):
    saved = row(
        db,
        "SELECT MAX(started.created_ms) AS latest_ms FROM swarm_recovery_attempts started "
        "WHERE started.swarm_id=? AND started.created_ms>=? AND ("
        f"(started.step IN (?,?) AND {_UNREFUNDED_ATTEMPT_SQL}) "
        "OR (started.step IN (?,?) AND json_extract(started.detail_json,'$.refusedAttemptId') IS NULL))",
        (
            sid,
            opened_ms,
            REBUILD_STARTED_STEP,
            REVIVAL_STARTED_STEP,
            REBUILD_STEP,
            REBUILD_STEP,
            REVIVAL_STEP,
        ),
    )
    return int(saved["latest_ms"]) if saved and saved["latest_ms"] is not None else None


def recent_attempt_count(db, sid, target, step, stamp, opened_ms, *, after_id=None):
    # Only a confirmed refusal before launch releases a recorded attempt from the budget.
    if after_id is not None:
        saved = row(
            db,
            "SELECT COUNT(*) AS count FROM swarm_recovery_attempts started "
            "WHERE started.swarm_id=? AND started.step=? AND started.id>? "
            f"AND json_extract(started.detail_json,'$.target')=? AND {_UNREFUNDED_ATTEMPT_SQL}",
            (sid, step, after_id, target, REBUILD_STEP),
        )
        return int(saved["count"]) if saved else 0
    since_ms = stamp - SELF_HEAL_WINDOW_MS
    # A half-open cooldown does not replenish attempts for the same breaker.
    if opened_ms is not None:
        since_ms = min(since_ms, opened_ms)
    saved = row(
        db,
        "SELECT COUNT(*) AS count FROM swarm_recovery_attempts started "
        "WHERE started.swarm_id=? AND started.step=? AND started.created_ms>=? "
        f"AND json_extract(started.detail_json,'$.target')=? AND {_UNREFUNDED_ATTEMPT_SQL}",
        (sid, step, since_ms, target, REBUILD_STEP),
    )
    return int(saved["count"]) if saved else 0


def record_with_id(db, sid, fence, step, status, *, stamp=None, **detail):
    stamp = now_ms() if stamp is None else stamp
    cursor = db.execute(
        "INSERT INTO swarm_recovery_attempts(swarm_id,fence_token,step,status,detail_json,created_ms) "
        "VALUES(?,?,?,?,?,?)",
        (sid, fence, step, status, encoded(detail), stamp),
    )
    return {"step": step, "status": status, "createdMs": stamp, **detail}, int(cursor.lastrowid)


def record(db, sid, fence, step, status, *, stamp=None, **detail):
    receipt, _ = record_with_id(db, sid, fence, step, status, stamp=stamp, **detail)
    return receipt
