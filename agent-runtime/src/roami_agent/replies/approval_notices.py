"""Deliver approval notices through the existing inbox and outbox."""

from roami_agent.replies.notifications import Notifications
from roami_agent.replies.system_notice_copy import default_notice_text
from roami_agent.storage.swarm_inbox import record_post
from roami_agent.storage.swarm_state_machine import project_post_handoffs


def notify_rejection(db, team, decision):
    if decision["decision"] != "rejected":
        return
    key = "approval-rejected:" + decision["id"]
    reason = decision["reason"] or default_notice_text("ACTION_APPROVAL_REJECTED", None)
    post, created = record_post(
        db,
        team,
        {"text": reason, "kind": "blocker", "messageKey": key},
        "human",
        None,
        None,
        None,
    )
    if created:
        project_post_handoffs(db, team, post["id"])
    Notifications.publish_system_in_transaction(
        db,
        team["owner_id"],
        team["conversation_id"],
        source="decision",
        priority="attention",
        dedupe_key=key,
        notice_code="ACTION_APPROVAL_REJECTED",
        notice_args={"reason": decision["reason"] or ""},
    )


def notify_escalation(db, intent, team, version_id, code):
    return Notifications.publish_system_in_transaction(
        db,
        intent["owner_id"],
        team["conversation_id"],
        source="decision",
        priority="attention",
        notice_code=code,
        dedupe_key=f"{code}:{intent['id']}:{version_id}",
    )
