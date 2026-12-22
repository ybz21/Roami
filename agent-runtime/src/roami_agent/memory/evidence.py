"""Read bounded source quotations without exposing missing or foreign sources."""

import json

from roami_agent.memory.writer import source_snapshot
from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import rows


def read_evidence(db, owner, record):
    result = []
    refs = rows(
        db,
        "SELECT * FROM memory_sources WHERE memory_id=? ORDER BY source_key LIMIT 16",
        (record["id"],),
    )
    sources = []
    conversation_ids = {record["conversation_id"]} if record["conversation_id"] else set()
    for ref in refs:
        try:
            source = source_snapshot(db, owner, ref["source_key"])
        except DomainError:
            sources.append((ref, None))
            continue
        sources.append((ref, source))
        conversation_id = source["conversation_id"] or record["conversation_id"]
        if conversation_id:
            conversation_ids.add(conversation_id)
    conversations = {}
    if conversation_ids:
        placeholders = ",".join("?" for _ in conversation_ids)
        conversations = {
            item["id"]: item
            for item in rows(
                db,
                "SELECT id,title,active_branch_id FROM conversations "
                "WHERE owner_id=? AND id IN (" + placeholders + ") AND deleted_ms IS NULL",
                (owner, *conversation_ids),
            )
        }
    for ref, source in sources:
        if source is None:
            result.append({"sourceKey": ref["source_key"], "available": False})
            continue
        try:
            content = json.loads(source["content_json"])
            if isinstance(content, list):
                payload = json.loads(content[1])
                text = (payload.get("result") or {}).get("summary") or payload.get("summary") or ""
            else:
                text = content.get("text", "")
            conversation_id = source["conversation_id"] or record["conversation_id"]
            conversation = conversations.get(conversation_id, {})
            result.append(
                {
                    "sourceKey": ref["source_key"],
                    "sha256": ref["source_sha256"],
                    "unchanged": source["sha256"] == ref["source_sha256"],
                    "available": True,
                    "conversationId": conversation_id,
                    "branchId": source.get("branch_id") or conversation.get("active_branch_id"),
                    "messageId": source.get("message_id"),
                    "text": str(text)[:4000],
                    "truncated": len(str(text)) > 4000,
                    "kind": source.get("kind", "message"),
                    "role": source.get("role"),
                    "conversationTitle": conversations.get(source["conversation_id"], {}).get(
                        "title"
                    ),
                    "createdMs": source["created_ms"],
                }
            )
        except DomainError:
            result.append({"sourceKey": ref["source_key"], "available": False})
    return result
