"""Notification queries include async/proactive events and exclude synchronous chat replies."""

import httpx

from roami_agent.app import Runtime
from roami_agent.replies.notification_pages import notification_page, notification_summary
from roami_agent.replies.notifications import Notifications
from roami_agent.server.http import create_app
from roami_agent.storage.database import event, row
from roami_agent.storage.transcript_repository import message


async def test_sync_chat_reply_does_not_appear_in_notifications(store):
    from test_runtime import ConversationModel, until

    runtime = Runtime(store, ConversationModel())
    await runtime.start()
    try:
        conversation = await runtime.conversations.create("alice", "Main chat")
        receipt = await runtime.chat.submit("alice", conversation["id"], "sync-1", "你好")
        await until(
            store,
            lambda db: row(
                db, "SELECT id FROM turns WHERE id=? AND state='completed'", (receipt["turnId"],)
            ),
        )
        summary = await store.call(lambda db: notification_summary(db, "alice"))
        page = await store.call(lambda db: notification_page(db, "alice"))
        assert summary["unread"] == 0
        assert page["items"] == []
        assert await runtime.notifications.unread("alice") == 0
        assert await runtime.notifications.list("alice") == []

        app = create_app(runtime, manage_lifecycle=False)
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app),
            base_url="http://agent",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            http_summary = (await client.get("/v1/notifications/summary")).json()["data"]
            http_page = (await client.get("/v1/notification-list")).json()["data"]
            assert http_summary["unread"] == 0
            assert http_page["items"] == []
    finally:
        await runtime.close()


async def test_async_proactive_and_system_notifications_remain_unread_and_listed(store):
    from roami_agent.conversation.transcript import Conversations

    conversations = Conversations(store)
    notifications = Notifications(store)
    conversation = await conversations.create("alice", "Main chat")
    cid = conversation["id"]
    branch_id = conversation["active_branch_id"]

    # 1. Ordinary synchronous message.completed must be ignored.
    def write_sync_and_async_messages(db):
        sync_mid = message(db, cid, branch_id, "assistant", {"text": "Plain sync answer"})
        event(
            db,
            cid,
            "message.completed",
            {"messageId": sync_mid, "source": "main"},
            message_id=sync_mid,
        )
        task_mid = message(
            db,
            cid,
            branch_id,
            "assistant",
            {"text": "Background task finished", "source": "task"},
        )
        task_eid = event(
            db,
            cid,
            "message.completed",
            {"messageId": task_mid, "source": "task"},
            message_id=task_mid,
        )
        proactive_mid = message(
            db,
            cid,
            branch_id,
            "assistant",
            {"text": "Proactive suggestion", "proactive": True},
        )
        proactive_eid = event(
            db,
            cid,
            "message.completed",
            {"messageId": proactive_mid, "proactive": True},
            message_id=proactive_mid,
        )
        sys_eid = Notifications.publish_system_in_transaction(
            db,
            "alice",
            cid,
            "System health alert",
            source="background_health",
            dedupe_key="sys-1",
            priority="attention",
        )
        return task_eid, proactive_eid, sys_eid

    task_eid, proactive_eid, sys_eid = await store.call(write_sync_and_async_messages, write=True)
    published = await notifications.publish(
        "alice", cid, "Published reminder", source="reminder", dedupe_key="rem-1"
    )

    summary = await store.call(lambda db: notification_summary(db, "alice"))
    page = await store.call(lambda db: notification_page(db, "alice"))
    listed_ids = [item["id"] for item in page["items"]]
    summaries = [item["summary"] for item in page["items"]]

    assert summary["unread"] == 4
    assert await notifications.unread("alice") == 4
    assert set(listed_ids) == {task_eid, proactive_eid, sys_eid, published["eventId"]}
    assert "Plain sync answer" not in summaries
    assert "Background task finished" in summaries
    assert "Proactive suggestion" in summaries
    assert "System health alert" in summaries
    assert "Published reminder" in summaries
