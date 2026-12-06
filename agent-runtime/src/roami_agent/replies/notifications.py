"Publish proactive replies and system notices with durable delivery and read cursors."

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.replies.notification_pages import (
    NOTICE_BRANCH,
    NOTICE_CONTENT,
    NOTICE_EVENT_FROM,
    NOTICE_READ_CURSOR,
    SYSTEM_NOTICE_EVENT,
)
from roami_agent.replies.notification_policy import notification_category
from roami_agent.replies.system_notice_copy import default_notice_text
from roami_agent.storage.database import event, row, rows
from roami_agent.storage.transcript_repository import message, owned


class Notifications:
    def __init__(self, database):
        self.db = database

    async def publish(self, owner, cid, text, *, source: str, dedupe_key: str, priority="normal"):
        if (
            not text.strip()
            or len(text) > 30_000
            or not source
            or not dedupe_key
            or priority not in {"normal", "attention"}
        ):
            raise DomainError("INVALID_NOTIFICATION")
        return await self.db.call(
            lambda db: self.publish_in_transaction(
                db, owner, cid, text, source=source, dedupe_key=dedupe_key, priority=priority
            ),
            write=True,
        )

    @staticmethod
    def publish_in_transaction(
        db, owner, cid, text, *, source, dedupe_key, priority="normal", branch_id=None
    ):
        key, digest = _notice_identity("notice", owner, cid, source, dedupe_key, text, priority)
        conversation = owned(db, owner, cid)
        if branch_id and not row(
            db, "SELECT id FROM branches WHERE id=? AND conversation_id=?", (branch_id, cid)
        ):
            raise DomainError("BRANCH_NOT_FOUND", 404)
        old = row(db, "SELECT * FROM events WHERE event_key=?", (key,))
        if old:
            if json.loads(old["payload_json"])["digest"] != digest:
                raise DomainError("NOTIFICATION_KEY_CONFLICT", 409)
            if branch_id and not row(
                db,
                "SELECT id FROM messages WHERE id=? AND branch_id=?",
                (old["message_id"], branch_id),
            ):
                raise DomainError("NOTIFICATION_KEY_CONFLICT", 409)
            return {"eventId": old["id"], "messageId": old["message_id"], "reused": True}
        mid = message(
            db,
            cid,
            branch_id or conversation["active_branch_id"],
            "assistant",
            {"text": text, "source": source, "proactive": True},
        )
        cursor = event(
            db,
            cid,
            "message.completed",
            {
                "messageId": mid,
                "proactive": True,
                "source": source,
                "priority": priority,
                "digest": digest,
            },
            key=key,
            message_id=mid,
        )
        _enqueue_deliveries(db, cid, cursor, source, priority)
        return {"eventId": cursor, "messageId": mid, "reused": False}

    @staticmethod
    def publish_system_in_transaction(
        db, owner, cid, text="", *, source, dedupe_key, priority, notice_code=None, notice_args=None
    ):
        owned(db, owner, cid)
        if notice_code:
            text = text or default_notice_text(notice_code, notice_args)
        content = [text, notice_code] if notice_code else text
        key, digest = _notice_identity(
            "system-notice", owner, cid, source, dedupe_key, content, priority
        )
        old = row(db, "SELECT id,payload_json FROM events WHERE event_key=?", (key,))
        if old:
            if json.loads(old["payload_json"])["digest"] != digest:
                raise DomainError("NOTIFICATION_KEY_CONFLICT", 409)
            return old["id"]
        cursor = event(
            db,
            cid,
            SYSTEM_NOTICE_EVENT,
            {
                "text": text,
                "source": source,
                "priority": priority,
                "proactive": True,
                "digest": digest,
                **({"noticeCode": notice_code} if notice_code else {}),
                **({"noticeArgs": notice_args} if notice_code and notice_args else {}),
            },
            key=key,
        )
        _enqueue_deliveries(db, cid, cursor, source, priority)
        return cursor

    async def summary(self, owner, conversation_id=None):
        from roami_agent.replies.notification_pages import notification_summary

        return await self.db.call(lambda db: notification_summary(db, owner, conversation_id))

    async def page(self, owner, *, before=None, limit=20, unread_only=False, conversation_id=None):
        from roami_agent.replies.notification_pages import notification_page

        return await self.db.call(
            lambda db: notification_page(
                db,
                owner,
                before=before,
                limit=limit,
                unread_only=unread_only,
                conversation_id=conversation_id,
            )
        )

    async def mark_all_read(self, owner, cursor, conversation_id=None):
        from roami_agent.replies.notification_pages import mark_notifications_read

        return await self.db.call(
            lambda db: mark_notifications_read(db, owner, cursor, conversation_id), write=True
        )

    async def list(self, owner, *, include_read=False):
        def read(db):
            return rows(
                db,
                f"SELECT e.id,e.conversation_id,e.message_id,{NOTICE_BRANCH} AS branch_id,e.payload_json,"
                f"e.created_ms,c.title,{NOTICE_CONTENT} AS content_json,"
                f"(e.id<={NOTICE_READ_CURSOR}) AS read"
                + NOTICE_EVENT_FROM
                + f"AND (? OR e.id>{NOTICE_READ_CURSOR}) ORDER BY e.id DESC LIMIT 200",
                (owner, include_read),
            )

        return await self.db.call(read)

    async def unread(self, owner):
        def read(db):
            result = row(
                db,
                "SELECT COUNT(*) AS count" + NOTICE_EVENT_FROM + f"AND e.id>{NOTICE_READ_CURSOR}",
                (owner,),
            )
            return result["count"]

        return await self.db.call(read)

    async def mark_read(self, owner, cid, through_event_id):
        def write(db):
            owned(db, owner, cid)
            if through_event_id < 0:
                raise DomainError("INVALID_READ_CURSOR")
            if through_event_id and not row(
                db,
                "SELECT id FROM events WHERE id=? AND conversation_id=?",
                (through_event_id, cid),
            ):
                raise DomainError("READ_CURSOR_NOT_FOUND", 404)
            db.execute(
                "INSERT INTO conversation_reads(owner_id,conversation_id,event_cursor,updated_ms) "
                "VALUES(?,?,?,?) ON CONFLICT(owner_id,conversation_id) DO UPDATE SET "
                "event_cursor=MAX(event_cursor,excluded.event_cursor),updated_ms=excluded.updated_ms",
                (owner, cid, through_event_id, now_ms()),
            )
            return {
                "conversationId": cid,
                "readThrough": row(
                    db,
                    "SELECT event_cursor FROM "
                    "conversation_reads WHERE owner_id=? AND conversation_id=?",
                    (owner, cid),
                )["event_cursor"],
            }

        return await self.db.call(write, write=True)


def _notice_identity(prefix, owner, cid, source, dedupe_key, text, priority):
    key = (
        prefix
        + ":"
        + hashlib.sha256(encoded([owner, cid, source, dedupe_key]).encode()).hexdigest()
    )
    digest = hashlib.sha256(encoded([text, priority]).encode()).hexdigest()
    return key, digest


def _enqueue_deliveries(db, cid, event_id, source, priority):
    app_category = notification_category(source, priority, proactive=True)
    for binding in rows(
        db,
        "SELECT id,json_extract(route_json,'$.kind') AS kind FROM channel_bindings WHERE conversation_id=? AND enabled=1",
        (cid,),
    ):
        db.execute(
            "INSERT INTO deliveries(id,event_id,channel_id,state,category) VALUES(?,?,?,'pending',?)",
            (
                f"{event_id}:{binding['id']}",
                event_id,
                binding["id"],
                app_category if binding["kind"] == "app" else None,
            ),
        )
