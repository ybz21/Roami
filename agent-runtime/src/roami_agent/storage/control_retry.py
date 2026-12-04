"""Back off durable control jobs while their admission conditions are unavailable."""

from roami_agent.protocol.identity import now_ms


def defer_control(db, job):
    delay = 1000 * 2 ** min(job["attempts"], 6)
    db.execute(
        "UPDATE jobs SET state='queued',attempts=attempts+1,available_ms=? WHERE id=?",
        (now_ms() + delay, job["id"]),
    )
    return delay
