"""Read bounded execution payloads only for activities visible in this conversation."""

import json

from roami_agent.conversation.activity import conversation_activity
from roami_agent.conversation.professional_activity import professional_payload
from roami_agent.protocol.activity_preview import payload
from roami_agent.protocol.delivery_receipts import delivery_output
from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import row
from roami_agent.storage.swarm_private_rounds import private_round
from roami_agent.storage.transcript_repository import history, owned


def activity_payload(db, owner, cid, aid, branch_id=None, *, task_id=None):
    conversation = owned(db, owner, cid)
    branch_id = branch_id or conversation["active_branch_id"]
    if not row(db, "SELECT id FROM branches WHERE id=? AND conversation_id=?", (branch_id, cid)):
        raise DomainError("BRANCH_NOT_FOUND", 404)
    activity = next(
        (
            item
            for item in conversation_activity(db, cid, history(db, branch_id), task_id=task_id)
            if item["id"] == aid
        ),
        None,
    )
    if not activity:
        raise DomainError("ACTIVITY_NOT_FOUND", 404)
    kind, _, ident = aid.partition(":")
    output = None
    tool = None
    if kind == "capability":
        arguments, output = professional_payload(db, aid)
    elif kind == "tool":
        call = row(
            db,
            "SELECT tc.*,m.content_json AS output_json,m.deleted_ms AS output_deleted,m.status AS output_status "
            "FROM tool_calls tc JOIN messages a ON a.id=tc.assistant_message_id "
            "LEFT JOIN messages m ON m.id=tc.result_message_id "
            "WHERE tc.id=? AND a.deleted_ms IS NULL AND a.status!='deleted'",
            (ident,),
        )
        if not call or call["output_deleted"] or call["output_status"] == "deleted":
            raise DomainError("ACTIVITY_DETAILS_UNAVAILABLE", 404)
        arguments = json.loads(call["arguments_json"])
        tool = call["tool_name"]
        if call["output_json"]:
            content = json.loads(call["output_json"])
            try:
                output = json.loads(content["text"])
            except (ValueError, TypeError, KeyError):
                output = content
        output = delivery_output(call["tool_name"], call["state"], output)
    elif kind == "task":
        task = row(
            db, "SELECT intent_json,revision FROM tasks WHERE id=? AND owner_id=?", (ident, owner)
        )
        if not task:
            raise DomainError("ACTIVITY_DETAILS_UNAVAILABLE", 404)
        if task_id is None and private_round(db, ident, task["revision"]):
            return {"id": aid, "state": activity["state"]}
        arguments = json.loads(task["intent_json"])
        attempt = row(
            db,
            "SELECT result_json FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
            (ident,),
        )
        if attempt and attempt["result_json"]:
            output = json.loads(attempt["result_json"])
    else:
        arguments = {}
        output = {"errorCode": activity.get("errorCode"), "state": activity["state"]}
    # The detail read is the "full preview" path, so it keeps the wider 16k bound.
    return {
        "id": aid,
        "state": activity["state"],
        **payload(tool, arguments, output, input_limit=16000, output_limit=16000),
    }
