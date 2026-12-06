"""Escalate a failing background stream once until a successful outcome resets it."""

from roami_agent.protocol.errors import public_error_code
from roami_agent.replies.notifications import Notifications
from roami_agent.storage.database import row


def background_outcome(
    db,
    owner,
    cid,
    kind,
    scope,
    reference,
    error,
    *,
    message="",
    notice_code=None,
    threshold=2,
    source="background_health",
):
    key = (owner, kind, scope)
    if error is None:
        db.execute("DELETE FROM background_health WHERE owner_id=? AND kind=? AND scope_id=?", key)
        return
    failures = db.execute(
        "INSERT INTO background_health(owner_id,kind,scope_id,failures) VALUES(?,?,?,1) "
        "ON CONFLICT(owner_id,kind,scope_id) DO UPDATE SET failures=failures+1 RETURNING failures",
        key,
    ).fetchone()[0]
    if failures != threshold or not row(
        db,
        "SELECT 1 FROM conversations WHERE id=? AND owner_id=? AND deleted_ms IS NULL",
        (cid, owner),
    ):
        return
    code = public_error_code(error) or "BACKGROUND_EXECUTION_FAILED"
    Notifications.publish_system_in_transaction(
        db,
        owner,
        cid,
        message.format(code=code),
        source=source,
        dedupe_key=f"{kind}:{scope}:{reference}",
        priority="attention",
        notice_code=notice_code,
        notice_args={"code": code} if notice_code else None,
    )
