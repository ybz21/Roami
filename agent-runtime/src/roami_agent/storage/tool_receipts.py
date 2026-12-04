"""Bounded host receipts with uninterpreted tool arguments and results."""

from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import rows


def tool_receipts(
    db,
    owner,
    turn,
    name,
    *,
    conversation=None,
    before_message=None,
    before_sequence=None,
    idempotency_key=None,
    artifact_id=None,
    limit=32,
):
    if type(limit) is not int or not 1 <= limit <= 64:
        raise DomainError("INVALID_TOOL_RECEIPT_LIMIT")
    return rows(
        db,
        "SELECT x.id,x.idempotency_key,x.assistant_message_id,x.arguments_json,"
        "m.id AS result_id,m.seq AS sequence,native_content(m.content_json) AS body "
        "FROM tool_calls x JOIN turns t ON t.id=x.turn_id "
        "JOIN conversations c ON c.id=t.conversation_id "
        "JOIN messages m ON m.id=x.result_message_id AND m.turn_id=t.id "
        "AND m.conversation_id=c.id AND m.branch_id=t.branch_id "
        "WHERE x.turn_id=? AND x.tool_name=? AND c.owner_id=? AND c.deleted_ms IS NULL "
        "AND (? IS NULL OR c.id=?) AND x.state='succeeded' AND m.role='tool' AND m.status='completed' AND m.deleted_ms IS NULL "
        "AND (? IS NULL OR x.idempotency_key=?) AND (? IS NULL OR m.seq<?) "
        "AND (? IS NULL OR json_extract(x.arguments_json,'$.id')=?) "
        "AND (? IS NULL OR EXISTS(SELECT 1 FROM messages a WHERE a.id=? AND a.turn_id=t.id "
        "AND a.branch_id=t.branch_id AND a.conversation_id=c.id AND a.role='assistant' "
        "AND a.id!=x.assistant_message_id AND a.seq>m.seq AND a.deleted_ms IS NULL "
        "AND a.status!='deleted')) "
        "AND NOT EXISTS(SELECT 1 FROM context_omissions o WHERE o.owner_id=c.owner_id "
        "AND o.message_id=m.id) ORDER BY m.seq DESC LIMIT ?",
        (
            turn,
            name,
            owner,
            conversation,
            conversation,
            idempotency_key,
            idempotency_key,
            before_sequence,
            before_sequence,
            artifact_id,
            artifact_id,
            before_message,
            before_message,
            limit,
        ),
    )
