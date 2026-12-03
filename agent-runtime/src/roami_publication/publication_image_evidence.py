"""Match frozen image hashes to this Main turn's genuine image-read inputs."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.spi import ActionApprovalLedger
from roami_publication.publication_review_context import review_turn
from roami_publication.tool_results import result


def reviewed_images(db, binding, required, *, native_input=None):
    turn = review_turn(db, binding)
    matches = []
    for item in required:
        original = ActionApprovalLedger.retained_artifact(
            db, binding["owner"], item["id"], digest=item["sha256"]
        )
        if not original or original["mime_type"] not in {"image/png", "image/jpeg", "image/webp"}:
            raise DomainError("PUBLICATION_IMAGE_UNAVAILABLE", 409)
        if native_input is not None:
            if not any(
                image == {"sha256": original["sha256"], "mime": original["mime_type"]}
                for image in native_input["images"]
            ):
                raise DomainError("PUBLICATION_IMAGE_NOT_REVIEWED", 409)
            matches.append(
                {
                    "artifactId": original["id"],
                    "sha256": original["sha256"],
                    "source": "claude_model_input",
                }
            )
            continue
        found = None
        if manifest := ActionApprovalLedger.latest_main_manifest(db, turn["id"]):
            for image in json.loads(manifest["parts_json"]).get("imageEvidence", []):
                if (
                    image.get("sha256") != original["sha256"]
                    or image.get("source") != "workspace_file"
                ):
                    continue
                calls = ActionApprovalLedger.tool_results(
                    db,
                    binding["owner"],
                    turn["id"],
                    "file_read",
                    idempotency_key=turn["id"] + ":" + image.get("toolCallId", ""),
                    before_message=binding["assistantMessageId"],
                    limit=1,
                )
                if not calls:
                    continue
                call = calls[0]
                proof = result(call).get("fileImage")
                if not isinstance(proof, dict) or proof.get("artifactId") != image.get(
                    "artifactId"
                ):
                    continue
                receipt = ActionApprovalLedger.retained_artifact(
                    db, binding["owner"], proof["artifactId"], digest=original["sha256"]
                )
                if (
                    receipt
                    and receipt["task_id"] is None
                    and receipt["message_id"] == call["assistant_message_id"]
                ):
                    metadata = json.loads(receipt["metadata_json"])
                    if any(
                        metadata.get(k) != v
                        for k, v in {
                            "source": "workspace_image",
                            "readerRole": "main",
                            "turnId": turn["id"],
                            "toolCallId": image.get("toolCallId"),
                            "sourcePath": image.get("path"),
                        }.items()
                    ):
                        continue
                    found = {
                        "artifactId": original["id"],
                        "sha256": original["sha256"],
                        "imageReadArtifactId": receipt["id"],
                        "manifestId": manifest["id"],
                        "toolCallId": image["toolCallId"],
                    }
                    break
        if not found:
            raise DomainError("PUBLICATION_IMAGE_NOT_REVIEWED", 409)
        matches.append(found)
    return matches
