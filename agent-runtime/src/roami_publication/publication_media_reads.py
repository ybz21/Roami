"""Allow derived media reads only through this Main turn's genuine inspect result."""

import json

from roami_agent.spi import ActionApprovalLedger
from roami_publication.tool_results import media_results, result, result_receipts


def media_tool_artifact(db, owner, conversation, turn_id, artifact_id):
    artifact = ActionApprovalLedger.retained_artifact(
        db, owner, artifact_id, kind="publication_media"
    )
    return inspected_artifact(
        artifact,
        result_receipts(db, owner, turn_id, "swarm_publication_media", conversation=conversation),
    )


def inspected_artifact(artifact, calls):
    if not artifact:
        return None
    source = json.loads(artifact["metadata_json"])["mediaSource"]
    for item in media_results(calls, "inspect", source["versionId"]):
        inspected = result(item)
        if (
            inspected.get("sourceArtifactId"),
            inspected.get("sourceSha256"),
        ) != (source["artifactId"], source["sha256"]):
            continue
        references = [
            *inspected.get("images", []),
            *[inspected.get(key) for key in ("audio", "report", "transcription", "transcript")],
        ]
        if any(
            isinstance(ref, dict)
            and ref.get("id") == artifact["id"]
            and ref.get("sha256") == artifact["sha256"]
            and ref.get("sizeBytes") == artifact["size_bytes"]
            for ref in references
        ):
            return artifact
    return None
