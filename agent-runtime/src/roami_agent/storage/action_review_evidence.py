"""Derive review proof from the current Main's retained tool and model receipts."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.artifact_text_coverage import supports_artifact_text, text_coverage
from roami_agent.storage.database import row
from roami_agent.storage.tool_receipts import tool_receipts

ARTIFACT_IMAGE_TYPES = frozenset({"image/png", "image/jpeg", "image/webp"})


def supports_direct_review(artifact):
    mime_type = artifact["mime_type"]
    return supports_artifact_text(mime_type) or mime_type in ARTIFACT_IMAGE_TYPES


def _native_result(db, context, receipt, included):
    body = json.loads(receipt["body"])
    ident = body.get("tool_call_id")
    if ident not in included:
        return False
    event = ActionApprovalLedger.capability_completion(
        db, "capability:" + ident + ":result", context["turn"], context["conversation"]
    )
    if not event:
        return False
    result = json.loads(event["payload_json"])
    return (
        result.get("state") == "succeeded"
        and result.get("toolCallId") == ident
        and result.get("result") == json.loads(body["text"])
        and hashlib.sha256(encoded({"data": result}).encode()).hexdigest() == included[ident]
    )


def _model_result(receipt, included):
    body = json.loads(receipt["body"])
    text = body.get("text")
    return (
        isinstance(text, str)
        and included.get(receipt["result_id"]) == hashlib.sha256(text.encode()).hexdigest()
    )


def review_evidence(db, context, artifacts, native_input):
    manifest = row(
        db,
        "SELECT id,parts_json FROM prompt_manifests WHERE turn_id=? "
        "AND json_extract(parts_json,'$.responseMessageId')=? "
        "AND json_extract(parts_json,'$.role')='main' ORDER BY attempt_no DESC LIMIT 1",
        (context["turn"], context["assistant"]),
    )
    parts = json.loads(manifest["parts_json"]) if manifest else {}
    images = parts.get("imageEvidence", [])
    model_inputs = parts.get("artifactReadInputs", {})
    included = (
        {
            item["toolCallId"]: item["responseSha256"]
            for item in native_input["capabilities"]
            if isinstance(item, dict) and set(item) == {"toolCallId", "responseSha256"}
        }
        if native_input
        else {}
    )
    proof = {}
    for artifact in artifacts:
        ident = artifact["id"]
        if supports_artifact_text(artifact["mime_type"]):
            receipts = []
            cursor = None
            while page := tool_receipts(
                db,
                context["owner"],
                context["turn"],
                "artifact_read",
                conversation=context["conversation"],
                before_message=context["assistant"],
                before_sequence=cursor,
                artifact_id=ident,
                limit=64,
            ):
                receipts.extend(
                    {
                        "call_id": item["id"],
                        "result_id": item["result_id"],
                        "content_json": item["body"],
                    }
                    for item in page
                    if (
                        _native_result(db, context, item, included)
                        if native_input
                        else _model_result(item, model_inputs)
                    )
                )
                cursor = page[-1]["sequence"]
            if (reads := text_coverage(receipts, artifact)) is None:
                raise DomainError("ACTION_ARTIFACT_READ_REQUIRED", 409)
            proof[ident] = {"sha256": artifact["sha256"], "reads": reads}
        elif artifact["mime_type"] in ARTIFACT_IMAGE_TYPES:
            if native_input:
                if {
                    "sha256": artifact["sha256"],
                    "mime": artifact["mime_type"],
                } not in native_input["images"]:
                    raise DomainError("ACTION_ARTIFACT_IMAGE_REQUIRED", 409)
                proof[ident] = {
                    "sha256": artifact["sha256"],
                    "nativePromptId": native_input["promptId"],
                }
                continue
            source = next(
                (
                    item
                    for item in images
                    if item.get("source") == "artifact_read"
                    and item.get("artifactId") == ident
                    and item.get("sha256") == artifact["sha256"]
                ),
                None,
            )
            if not source:
                raise DomainError("ACTION_ARTIFACT_IMAGE_REQUIRED", 409)
            proof[ident] = {
                "sha256": artifact["sha256"],
                "manifestId": manifest["id"],
                "toolCallId": source["toolCallId"],
            }
        else:
            raise DomainError("ACTION_ARTIFACT_REVIEW_UNSUPPORTED", 409)
    return proof
