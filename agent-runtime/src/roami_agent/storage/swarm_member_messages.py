"""Project a member's direct messages from their persisted delivery binding."""

from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_repository import group
from roami_agent.storage.swarm_scopes import require_scope, task_in_team


def require_recipient(db, team, spec, task_id):
    member = row(
        db,
        "SELECT m.* FROM swarm_members m "
        "JOIN swarm_member_work b ON b.member_id=m.id AND b.work_id=m.current_work_id "
        "JOIN swarm_work_items w ON w.id=b.work_id AND w.swarm_id=m.swarm_id "
        "WHERE m.swarm_id=? AND m.id=? AND w.id=? AND w.task_id=? "
        "AND m.execution_generation=w.execution_generation",
        (team["id"], spec.get("recipientMemberId"), spec.get("workId"), task_id),
    )
    task = row(db, "SELECT * FROM tasks WHERE id=?", (task_id,))
    if not member or not task_in_team(team, task):
        raise DomainError("SWARM_MESSAGE_SCOPE_CONFLICT", 409)
    if member["retired_ms"] is not None:
        raise DomainError("SWARM_MEMBER_RETIRED", 409)


def message_page(db, owner, sid, member_id, *, before, limit):
    team = group(db, owner, sid)
    require_scope(team)
    if not row(db, "SELECT id FROM swarm_members WHERE id=? AND swarm_id=?", (member_id, sid)):
        raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
    items = rows(
        db,
        "SELECT p.id,p.text,p.created_ms AS createdMs,p.task_id AS taskId,"
        "p.private_member_id AS recipientMemberId,p.private_work_id AS workId,"
        "p.private_task_revision AS taskRevision,"
        "p.author AS _author,r.author_kind AS _authorKind,r.author_member_id AS _authorMemberId,"
        "r.recipient_member_id AS _routeRecipientId,rm.name AS _recipientName "
        "FROM swarm_posts p "
        "LEFT JOIN swarm_post_routes r ON r.post_id=p.id AND r.swarm_id=p.swarm_id "
        "LEFT JOIN swarm_members rm ON rm.id=p.private_member_id AND rm.swarm_id=p.swarm_id "
        "LEFT JOIN tasks t ON t.id=p.task_id "
        "LEFT JOIN swarm_work_items w ON w.id=p.private_work_id AND w.swarm_id=p.swarm_id "
        "LEFT JOIN swarm_member_work b ON b.work_id=w.id AND b.member_id=p.private_member_id "
        "WHERE p.swarm_id=? AND p.private_member_id IS NOT NULL AND p.delivery_json IS NOT NULL "
        "AND (p.private_member_id=? OR r.author_member_id=?) "
        "AND (p.private_work_id IS NULL OR b.member_id=p.private_member_id) "
        "AND (p.task_id IS NULL OR (t.owner_id=? AND t.origin_conversation_id=?)) "
        "AND (? IS NULL OR p.id<?) ORDER BY p.id DESC LIMIT ?",
        (sid, member_id, member_id, owner, team["conversation_id"], before, before, limit + 1),
    )
    more = len(items) > limit
    items = items[:limit]
    for item in items:
        if item["taskId"] and not task_in_team(
            team, row(db, "SELECT * FROM tasks WHERE id=?", (item["taskId"],))
        ):
            raise DomainError("SWARM_MESSAGE_SCOPE_CONFLICT", 409)
        author = item.pop("_author")
        author_kind = item.pop("_authorKind") or "human"
        author_member_id = item.pop("_authorMemberId")
        route_recipient_id = item.pop("_routeRecipientId")
        recipient_name = item.pop("_recipientName")
        item["audience"] = "member"
        if author_kind != "human":
            to_main = route_recipient_id is None and author_member_id == item["recipientMemberId"]
            if to_main:
                item["recipientMemberId"] = "main"
            item["author"] = author
            item["authorKind"] = author_kind
            item["authorMemberId"] = author_member_id
            item["recipientName"] = "main" if to_main else recipient_name
    return {"items": items, "nextBefore": items[-1]["id"] if more else None}
