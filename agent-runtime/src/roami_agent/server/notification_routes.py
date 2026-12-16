"""Notification inbox, delivery receipts, preferences, and reminder routes."""

from fastapi import Query

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.http import (
    CreateReminder,
    DeliveryReceipt,
    NotificationPreferences,
    Owner,
    Proactive,
    ReadCursor,
)


def mount_notification_routes(app, runtime):
    @app.get("/v1/notification-deliveries")
    async def notification_deliveries(owner: Owner):
        return {"data": await runtime.deliveries.list(owner)}

    @app.post("/internal/deliveries/claim")
    async def claim_delivery(owner: Owner):
        return {"data": await runtime.deliveries.claim(owner)}

    @app.post("/internal/deliveries/{delivery_id}/receipt")
    async def settle_delivery(delivery_id: str, body: DeliveryReceipt, owner: Owner):
        return {
            "data": await runtime.deliveries.settle(
                owner, delivery_id, body.claimToken, body.outcome
            )
        }

    @app.get("/v1/reminders")
    async def reminders(owner: Owner, conversationId: str | None = None):
        if conversationId:
            await runtime.conversations.get(owner, conversationId)
        items = await runtime.reminders.list(
            owner, conversationId
        ) + await runtime.briefs.reminders(owner, conversationId)
        items.sort(key=lambda item: (not item["enabled"], -item["createdMs"]))
        return {"data": items}

    @app.post("/v1/reminders")
    async def create_reminder(body: CreateReminder, owner: Owner):
        if body.kind == "daily_brief":
            if body.whenMs is not None or body.afterSeconds is not None:
                raise DomainError("INVALID_BRIEF_SCHEDULE")
            item = await runtime.briefs.create(
                owner,
                body.conversationId,
                body.text,
                body.requestKey,
                daily_at=body.dailyAt,
                timezone_name=body.timezone,
            )
            return {"data": dict(item, id="brief:" + item["id"], kind="daily_brief")}
        return {
            "data": await runtime.reminders.create(
                owner,
                body.conversationId,
                body.text,
                body.requestKey,
                when_ms=body.whenMs,
                daily_at=body.dailyAt,
                timezone_name=body.timezone,
                after_seconds=body.afterSeconds,
            )
        }

    @app.delete("/v1/reminders/{reminder_id}")
    async def cancel_reminder(reminder_id: str, owner: Owner):
        if reminder_id.startswith("brief:"):
            return {"data": await runtime.briefs.cancel(owner, reminder_id[6:])}
        return {"data": await runtime.reminders.cancel(owner, reminder_id)}

    @app.get("/v1/notification-preferences")
    async def notification_preferences(owner: Owner):
        return {"data": await runtime.notification_policy.get(owner)}

    @app.put("/v1/notification-preferences")
    async def save_notification_preferences(body: NotificationPreferences, owner: Owner):
        return {"data": await runtime.notification_policy.replace(owner, body.settings)}

    @app.post("/v1/conversations/{cid}/read")
    async def mark_read(cid: str, body: ReadCursor, owner: Owner):
        return {"data": await runtime.notifications.mark_read(owner, cid, body.eventId)}

    @app.get("/v1/notifications/summary")
    async def notice_summary(owner: Owner, conversationId: str | None = None):
        return {"data": await runtime.notifications.summary(owner, conversationId)}

    @app.post("/v1/notifications/read")
    async def read_notices(owner: Owner, body: ReadCursor, conversationId: str | None = None):
        return {
            "data": await runtime.notifications.mark_all_read(owner, body.eventId, conversationId)
        }

    @app.get("/v1/notification-list")
    async def notice_list(
        owner: Owner,
        limit: int = Query(20, ge=1, le=50),
        before: int | None = Query(None, ge=1),
        unreadOnly: bool = False,
        conversationId: str | None = None,
    ):
        return {
            "data": await runtime.notifications.page(
                owner,
                before=before,
                limit=limit,
                unread_only=unreadOnly,
                conversation_id=conversationId,
            )
        }

    @app.get("/v1/notifications")
    async def notifications(owner: Owner, includeRead: bool = False):
        return {
            "data": {
                "items": await runtime.notifications.list(owner, include_read=includeRead),
                "unread": await runtime.notifications.unread(owner),
            }
        }

    @app.post("/internal/notify")
    async def notify(body: Proactive, owner: Owner):
        return {
            "data": await runtime.notifications.publish(
                owner,
                body.conversationId,
                body.text,
                source=body.source,
                dedupe_key=body.dedupeKey,
                priority=body.priority,
            )
        }
