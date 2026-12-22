"""Notification badges and pages share visibility without fetching full message bodies."""

import json

from roami_agent.protocol.identity import now_ms
from roami_agent.storage.database import rows
from roami_agent.storage.transcript_repository import owned

SYSTEM_NOTICE_EVENT = "notification.system"
ASYNC_NOTICE_SOURCES = (
    "task",
    "task_result",
    "reminder",
    "brief",
    "suggestion",
    "decision",
    "approval",
)
_ASYNC_SOURCE_SQL = ",".join(f"'{source}'" for source in ASYNC_NOTICE_SOURCES)
ASYNC_MESSAGE_NOTICE = (
    "(json_extract(e.payload_json,'$.proactive')=1 "
    "OR json_extract(native_content(m.content_json),'$.proactive')=1 "
    f"OR json_extract(e.payload_json,'$.source') IN ({_ASYNC_SOURCE_SQL}) "
    f"OR json_extract(native_content(m.content_json),'$.source') IN ({_ASYNC_SOURCE_SQL}))"
)
NOTICE_BRANCH = "COALESCE(m.branch_id,c.active_branch_id)"
NOTICE_READ_CURSOR = (
    f"CASE WHEN e.kind='{SYSTEM_NOTICE_EVENT}' THEN COALESCE(r.system_event_cursor,0) "
    "ELSE COALESCE(r.event_cursor,0) END"
)
NOTICE_CONTENT = (
    f"CASE WHEN e.kind='{SYSTEM_NOTICE_EVENT}' THEN json_patch(json_object("
    "'text',json_extract(e.payload_json,'$.text'),"
    "'source',json_extract(e.payload_json,'$.source'),'proactive',json('true')),"
    "json_object('noticeCode',json_extract(e.payload_json,'$.noticeCode'),"
    "'noticeArgs',json_extract(e.payload_json,'$.noticeArgs'))) "
    "ELSE m.content_json END"
)
NOTICE_EVENT_FROM = (
    " FROM events e JOIN conversations c ON c.id=e.conversation_id "
    "LEFT JOIN messages m ON m.id=e.message_id LEFT JOIN conversation_reads r "
    "ON r.conversation_id=c.id AND r.owner_id=c.owner_id WHERE c.owner_id=? "
    f"AND c.deleted_ms IS NULL AND (e.kind='{SYSTEM_NOTICE_EVENT}' OR "
    "(e.kind='message.completed' AND m.id IS NOT NULL AND m.deleted_ms IS NULL AND "
    f"{ASYNC_MESSAGE_NOTICE} AND NOT EXISTS "
    "(SELECT 1 FROM task_attempts a JOIN branches b ON b.id=a.native_branch_id WHERE b.conversation_id=c.id))) "
)
NOTICE_FROM = (
    NOTICE_EVENT_FROM + "AND (m.id IS NULL OR m.status!='deleted') "
    "AND NOT EXISTS (SELECT 1 FROM context_omissions o WHERE o.owner_id=c.owner_id AND o.message_id=m.id) "
)


def notification_summary(db, owner, conversation_id=None):
    if conversation_id:
        owned(db, owner, conversation_id)
    result = dict(
        db.execute(
            f"SELECT COALESCE(SUM(e.id>{NOTICE_READ_CURSOR}),0) AS unread,COALESCE(MAX(e.id),0) AS cursor"
            + NOTICE_FROM
            + " AND (? IS NULL OR e.conversation_id=?)",
            (owner, conversation_id, conversation_id),
        ).fetchone()
    )
    if conversation_id:
        result["conversationId"] = conversation_id
    return result


def notification_page(db, owner, *, before=None, limit=20, unread_only=False, conversation_id=None):
    if conversation_id:
        owned(db, owner, conversation_id)
    query = (
        f"SELECT e.id,e.conversation_id,e.message_id,{NOTICE_BRANCH} AS branch_id,e.created_ms,"
        "substr(c.title,1,200) AS title,json_extract(e.payload_json,'$.priority') AS priority,"
        f"substr(json_extract(native_content({NOTICE_CONTENT}),'$.text'),1,180) AS summary,"
        f"CASE WHEN e.kind='{SYSTEM_NOTICE_EVENT}' THEN json_extract(e.payload_json,'$.noticeCode') END AS notice_code,"
        f"CASE WHEN e.kind='{SYSTEM_NOTICE_EVENT}' THEN json_extract(e.payload_json,'$.noticeArgs') END AS notice_args,"
        f"(e.id<={NOTICE_READ_CURSOR}) AS read" + NOTICE_FROM
    )
    args = [owner]
    if conversation_id:
        query += " AND e.conversation_id=?"
        args.append(conversation_id)
    if unread_only:
        query += f" AND e.id>{NOTICE_READ_CURSOR}"
    if before is not None:
        query += " AND e.id<?"
        args.append(before)
    found = rows(db, query + " ORDER BY e.id DESC LIMIT ?", (*args, limit + 1))
    items = found[:limit]
    for item in items:
        if item["notice_code"] is None:
            del item["notice_code"]
        arguments = item.pop("notice_args")
        if arguments is not None:
            item["notice_args"] = json.loads(arguments)
    return {"items": items, "nextCursor": str(items[-1]["id"]) if len(found) > limit else None}


def mark_notifications_read(db, owner, cursor, conversation_id=None):
    if conversation_id:
        owned(db, owner, conversation_id)
    db.execute(
        "INSERT INTO conversation_reads(owner_id,conversation_id,event_cursor,system_event_cursor,updated_ms) "
        f"SELECT ?,e.conversation_id,MAX(CASE WHEN e.kind!='{SYSTEM_NOTICE_EVENT}' THEN e.id ELSE 0 END),"
        f"MAX(CASE WHEN e.kind='{SYSTEM_NOTICE_EVENT}' THEN e.id ELSE 0 END),?"
        + NOTICE_FROM
        + " AND e.id<=? AND (? IS NULL OR e.conversation_id=?) GROUP BY e.conversation_id "
        "ON CONFLICT(owner_id,conversation_id) DO UPDATE SET "
        "event_cursor=MAX(conversation_reads.event_cursor,excluded.event_cursor),"
        "system_event_cursor=MAX(conversation_reads.system_event_cursor,excluded.system_event_cursor),"
        "updated_ms=excluded.updated_ms",
        (owner, now_ms(), owner, cursor, conversation_id, conversation_id),
    )
    return notification_summary(db, owner, conversation_id)
