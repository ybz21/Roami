"""Tests for POST /v1/main-conversation/inbound-events (IM -> Home Personal Agent)."""

from types import SimpleNamespace

from fastapi import FastAPI
from fastapi.testclient import TestClient

from roami_agent.server.conversation_routes import mount_conversation_routes


def test_main_conversation_inbound_event_submits_and_dedupes():
    submitted_calls = []
    seen_keys = {}

    class FakeConversations:
        async def main(self, owner):
            return {"id": "conv-main-1", "owner": owner}

    class FakeChat:
        async def submit(self, owner, cid, request_key, text, attachments):
            if request_key in seen_keys:
                return seen_keys[request_key]
            rec = {"turnId": f"turn-{len(submitted_calls) + 1}", "cid": cid, "text": text}
            submitted_calls.append((owner, cid, request_key, text))
            seen_keys[request_key] = rec
            return rec

    app = FastAPI()
    runtime = SimpleNamespace(conversations=FakeConversations(), chat=FakeChat())
    mount_conversation_routes(app, runtime)
    client = TestClient(app)

    payload = {
        "eventUid": "im:acc_feishu:m1:r_linxiao",
        "sourcePlugin": "roam.im-bridge",
        "ruleId": "r_linxiao",
        "ruleVersion": "v2",
        "triggerMode": "unread_delayed",
        "requestedAction": "draft_reply",
        "effectiveAction": "draft_reply",
        "hint": "总结重点并起草回复",
        "messages": [
            {
                "message_id": "m1",
                "account_id": "acc_feishu",
                "platform": "feishu",
                "chat_id": "oc_linxiao",
                "chat_name": "林晓",
                "sender_name": "林晓",
                "text": "下午 2 点评审原型链接发我一下",
                "created_at_ms": 1766634000000,
            }
        ],
    }

    r1 = client.post(
        "/v1/main-conversation/inbound-events",
        json=payload,
        headers={"X-Roami-Owner": "owner-1"},
    )
    assert r1.status_code == 202, r1.text
    data1 = r1.json()["data"]
    assert data1["conversationId"] == "conv-main-1"
    assert data1["eventUid"] == payload["eventUid"]
    assert data1["effectiveAction"] == "draft_reply"
    assert len(submitted_calls) == 1
    assert "林晓" in submitted_calls[0][3]
    assert "draft_reply" in submitted_calls[0][3]

    # Same eventUid submitted again should be idempotent
    r2 = client.post(
        "/v1/main-conversation/inbound-events",
        json=payload,
        headers={"X-Roami-Owner": "owner-1"},
    )
    assert r2.status_code == 202
    assert r2.json()["data"]["submission"]["turnId"] == data1["submission"]["turnId"]
    assert len(submitted_calls) == 1
