"""Match exact frozen UTF-8 text to the current Main's complete successful reads."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.spi import ActionApprovalLedger, text_coverage
from roami_publication.publication_review_context import review_turn
from roami_publication.tool_results import arguments, result_receipts


def reviewed_text(db, binding, required, *, prompt=None, native_input=None):
    turn = review_turn(db, binding)
    if not required:
        raise DomainError("PUBLICATION_TEXT_REQUIRED", 409)
    result = []
    for item in required:
        artifact = ActionApprovalLedger.retained_artifact(
            db, binding["owner"], item["id"], digest=item["sha256"]
        )
        if (
            not artifact
            or not artifact["size_bytes"]
            or not (
                artifact["mime_type"].startswith("text/")
                or artifact["mime_type"] == "application/json"
            )
        ):
            raise DomainError("PUBLICATION_TEXT_UNAVAILABLE", 409)
        calls = result_receipts(
            db,
            binding["owner"],
            turn["id"],
            "artifact_read",
            before_message=binding["assistantMessageId"],
        )
        receipts = [
            {"call_id": call["id"], "result_id": call["result_id"], "content_json": call["body"]}
            for call in calls
            if arguments(call).get("id") == artifact["id"]
        ]
        receipts.reverse()
        if native_input is not None:
            receipts = native_read_receipts(db, turn, receipts, native_input)
        elif prompt is not None:
            receipts = [
                receipt
                for receipt in receipts
                if any(
                    message.get("role") == "tool"
                    and message.get("tool_call_id")
                    == json.loads(receipt["content_json"])["tool_call_id"]
                    and message.get("content") == json.loads(receipt["content_json"])["text"]
                    for message in prompt
                )
            ]
        proof = text_coverage(receipts, artifact)
        if proof is None:
            raise DomainError("PUBLICATION_TEXT_NOT_REVIEWED", 409)
        result.append(
            {
                "artifactId": artifact["id"],
                "sha256": artifact["sha256"],
                "sizeBytes": artifact["size_bytes"],
                "reads": proof,
            }
        )
    return result


def native_read_receipts(db, turn, receipts, proof):
    included = {
        item["toolCallId"]: item["responseSha256"]
        for item in proof["capabilities"]
        if isinstance(item, dict) and set(item) == {"toolCallId", "responseSha256"}
    }
    for receipt in receipts:
        message = json.loads(receipt["content_json"])
        call_id = message.get("tool_call_id")
        if call_id not in included:
            continue
        event = ActionApprovalLedger.capability_completion(
            db, "capability:" + call_id + ":result", turn["id"], turn["conversation_id"]
        )
        if not event:
            continue
        response = json.loads(event["payload_json"])
        if (
            response.get("state") == "succeeded"
            and response.get("toolCallId") == call_id
            and response.get("result") == json.loads(message["text"])
            and hashlib.sha256(encoded({"data": response}).encode()).hexdigest()
            == included[call_id]
        ):
            yield receipt
