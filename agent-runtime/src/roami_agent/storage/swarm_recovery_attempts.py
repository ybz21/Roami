"""Persist the host's recovery steps and fence receipts."""

from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row


def latest(db, sid):
    return row(
        db,
        "SELECT fence_token,step,status FROM swarm_recovery_attempts "
        "WHERE swarm_id=? ORDER BY id DESC LIMIT 1",
        (sid,),
    )


def record(db, sid, fence, step, status, **detail):
    stamp = now_ms()
    db.execute(
        "INSERT INTO swarm_recovery_attempts(swarm_id,fence_token,step,status,detail_json,created_ms) "
        "VALUES(?,?,?,?,?,?)",
        (sid, fence, step, status, encoded(detail), stamp),
    )
    return {"step": step, "status": status, "createdMs": stamp, **detail}
