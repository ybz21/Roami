"""Current Main media evidence must originate in actual inspection and image inputs."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.spi import ActionApprovalLedger
from roami_publication.publication_media_reads import media_tool_artifact
from roami_publication.publication_media_sources import retained_media_source
from roami_publication.publication_media_speech import completed_media_speech
from roami_publication.publication_reviews import current_version
from roami_publication.tool_results import media_results, result_receipts
from roami_publication.tool_results import result as result_body


def reference(value):
    return {key: value[key] for key in ("id", "sha256", "sizeBytes", "mimeType")}


def media_snapshot(db, binding, version_id, required):
    _, manifest = current_version(db, binding, version_id)
    snapshots = []
    for source in required:
        selected = None
        calls = result_receipts(
            db,
            binding["owner"],
            binding["turnId"],
            "swarm_publication_media",
            before_message=binding["assistantMessageId"],
        )
        for call in media_results(calls, "inspect", version_id, artifact=source["id"]):
            try:
                value = result_body(call)
                if (value["versionId"], value["sourceArtifactId"], value["sourceSha256"]) != (
                    version_id,
                    source["id"],
                    source["sha256"],
                ):
                    continue
                images = value["images"]
                if len(images) != (3 if source["mimeType"].startswith("video/") else 0):
                    continue
                refs = [value["report"], *images]
                if value["audio"]:
                    if value.get("transcriptionComplete") is not True:
                        continue
                    speech = completed_media_speech(
                        db,
                        binding["owner"],
                        manifest["author"]["projectId"],
                        {
                            "versionId": version_id,
                            "sourceArtifactId": source["id"],
                            "sourceSha256": source["sha256"],
                            "audioSha256": value["audio"]["sha256"],
                        },
                        value.get("speechIntentId"),
                    )
                    if (speech["response"], speech["transcript"]) != (
                        value["transcription"],
                        value["transcript"],
                    ):
                        continue
                    refs.extend([value["audio"], value["transcription"], value["transcript"]])
                for ref in refs:
                    artifact = media_tool_artifact(
                        db, binding["owner"], binding["conversation"], binding["turnId"], ref["id"]
                    )
                    if not artifact or (
                        artifact["sha256"],
                        artifact["size_bytes"],
                        artifact["mime_type"],
                    ) != (ref["sha256"], ref["sizeBytes"], ref["mimeType"]):
                        raise DomainError("PUBLICATION_MEDIA_NOT_REVIEWED", 409)
                    metadata = json.loads(artifact["metadata_json"])
                    if metadata["mediaSource"] != {
                        "versionId": version_id,
                        "artifactId": source["id"],
                        "sha256": source["sha256"],
                    }:
                        raise DomainError("PUBLICATION_MEDIA_NOT_REVIEWED", 409)
                    retained_media_source(db, binding["owner"], metadata)
                selected = {
                    "sourceArtifactId": source["id"],
                    "sourceSha256": source["sha256"],
                    "inspectionToolCallId": call["id"],
                    "resultMessageId": call["result_id"],
                    "report": reference(value["report"]),
                    "images": [reference(ref) for ref in images],
                    "audio": reference(value["audio"]) if value["audio"] else None,
                    "transcript": reference(value["transcript"]) if value["audio"] else None,
                    "transcription": reference(value["transcription"]) if value["audio"] else None,
                    "speechIntentId": value.get("speechIntentId"),
                }
                break
            except (KeyError, TypeError, ValueError, DomainError):
                continue
        if selected is None:
            raise DomainError("PUBLICATION_MEDIA_NOT_REVIEWED", 409)
        snapshots.append(selected)
    return snapshots


def reviewed_media_images(db, binding, version_id, snapshots, *, native_input=None):
    if native_input is not None:
        return native_media_images(db, binding, version_id, snapshots, native_input["images"])
    manifest = ActionApprovalLedger.latest_main_manifest(db, binding["turnId"])
    evidence = json.loads(manifest["parts_json"]).get("imageEvidence", []) if manifest else []
    proof = []
    for snapshot in snapshots:
        for required in snapshot["images"]:
            found = None
            for image in evidence:
                if not isinstance(image, dict) or not isinstance(image.get("toolCallId"), str):
                    continue
                if (
                    image.get("source"),
                    image.get("versionId"),
                    image.get("artifactId"),
                    image.get("sha256"),
                    image.get("sourceArtifactId"),
                    image.get("sourceSha256"),
                ) != (
                    "publication_media",
                    version_id,
                    required["id"],
                    required["sha256"],
                    snapshot["sourceArtifactId"],
                    snapshot["sourceSha256"],
                ):
                    continue
                calls = ActionApprovalLedger.tool_results(
                    db,
                    binding["owner"],
                    binding["turnId"],
                    "swarm_publication_media",
                    idempotency_key=binding["turnId"] + ":" + image["toolCallId"],
                    before_message=binding["assistantMessageId"],
                    limit=1,
                )
                call = next(media_results(calls, "image", version_id), None)
                media = result_body(call).get("mediaImage") if call else None
                if isinstance(media, dict) and (media.get("artifactId"), media.get("sha256")) == (
                    required["id"],
                    required["sha256"],
                ):
                    found = {
                        "artifactId": required["id"],
                        "sha256": required["sha256"],
                        "manifestId": manifest["id"],
                        "toolCallId": call["id"],
                    }
                    break
            if found is None:
                raise DomainError("PUBLICATION_MEDIA_IMAGE_NOT_REVIEWED", 409)
            proof.append(found)
    return proof


def native_media_images(db, binding, version_id, snapshots, images):
    proven = {(image["mime"], image["sha256"]) for image in images}
    result = []
    for snapshot in snapshots:
        for frame in snapshot["images"]:
            if (frame["mimeType"], frame["sha256"]) not in proven:
                raise DomainError("PUBLICATION_MEDIA_IMAGE_NOT_REVIEWED", 409)
            calls = result_receipts(
                db,
                binding["owner"],
                binding["turnId"],
                "swarm_publication_media",
                before_message=binding["assistantMessageId"],
            )
            expected = {
                "artifactId": frame["id"],
                "sha256": frame["sha256"],
                "versionId": version_id,
                "sourceArtifactId": snapshot["sourceArtifactId"],
                "sourceSha256": snapshot["sourceSha256"],
            }
            for read in media_results(calls, "image", version_id, artifact=frame["id"]):
                if result_body(read).get("mediaImage") != expected:
                    continue
                result.append(
                    {
                        "artifactId": frame["id"],
                        "sha256": frame["sha256"],
                        "toolCallId": read["id"],
                        "resultMessageId": read["result_id"],
                        "source": "claude_model_input",
                    }
                )
                break
            else:
                raise DomainError("PUBLICATION_MEDIA_IMAGE_NOT_REVIEWED", 409)
    return result
