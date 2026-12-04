"""Select retained images from this Main turn's artifact-read tool receipts."""

import json

from roami_agent.protocol.image_limits import MAX_CONTEXT_IMAGES
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.tool_receipts import tool_receipts


async def main_artifact_images(database, turn, plan, prompt):
    sources, seen = [], set()
    for message in reversed(prompt[plan.get("currentTurnStart", 0) + 1 :]):
        if message.get("role") != "tool":
            continue
        try:
            value = json.loads(message["content"])
            if not isinstance(value, dict) or value.get("artifactImage") is not True:
                continue
            ident, digest = value["artifact"]["id"], value["artifact"]["sha256"]
        except (ValueError, KeyError, TypeError):
            continue
        if not isinstance(ident, str) or not isinstance(digest, str) or ident in seen:
            continue
        call_id = message.get("tool_call_id")
        if not call_id:
            continue

        def retained(db, call_id=call_id, ident=ident, digest=digest, content=message["content"]):
            results = tool_receipts(
                db,
                turn["owner_id"],
                turn["id"],
                "artifact_read",
                conversation=turn["conversation_id"],
                idempotency_key=turn["id"] + ":" + call_id,
                artifact_id=ident,
                limit=1,
            )
            if not results or json.loads(results[0]["body"]).get("text") != content:
                return None
            return ActionApprovalLedger.retained_artifact(
                db, turn["owner_id"], ident, digest=digest
            )

        if artifact := await database.call(retained):
            seen.add(ident)
            sources.append(
                {
                    **artifact,
                    "imageDescription": "Retained artifact image: ",
                    "imageEvidence": {"source": "artifact_read", "toolCallId": call_id},
                }
            )
        if len(sources) == MAX_CONTEXT_IMAGES:
            break
    return sources
