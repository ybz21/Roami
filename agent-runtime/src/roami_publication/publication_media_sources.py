"""Derived media stays unreadable when its original frozen sources are removed."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.spi import ActionApprovalLedger


def retained_media_source(db, owner, metadata):
    source = metadata.get("mediaSource")
    if not isinstance(source, dict) or set(source) != {"versionId", "artifactId", "sha256"}:
        raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409)
    if any(not isinstance(value, str) or not value for value in source.values()):
        raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409)
    version = ActionApprovalLedger.version(db, owner, source["versionId"])
    if not version:
        raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409)
    manifest = json.loads(version["manifest_json"])
    selected = {manifest["content"].get(name) for name in ("video", "audio")}
    if source["artifactId"] not in selected or not any(
        item["id"] == source["artifactId"] and item["sha256"] == source["sha256"]
        for item in manifest["artifacts"]
    ):
        raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409)

    def retained(ident, digest):
        value = ActionApprovalLedger.retained_artifact(db, owner, ident, digest=digest)
        if not value or json.loads(value["metadata_json"]).get("kind") == "publication_media":
            raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409)

    retained(source["artifactId"], source["sha256"])
    parent = ActionApprovalLedger.source_link(db, source["artifactId"])
    if parent:
        retained(parent["manifest_artifact_id"], parent["manifest_sha256"])


def retained_review_media(db, owner, version_id, manifest, proof):
    selected = {
        manifest["content"][name] for name in ("video", "audio") if name in manifest["content"]
    }
    if not selected:
        return []
    try:
        snapshots = (proof.get("media") or {}).get("snapshot", [])
        if (
            len(snapshots) != len(selected)
            or {item["sourceArtifactId"] for item in snapshots} != selected
        ):
            raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409)
        by_id = {item["id"]: item for item in manifest["artifacts"]}
        references = {}
        for item in snapshots:
            source = {
                "versionId": version_id,
                "artifactId": item["sourceArtifactId"],
                "sha256": by_id[item["sourceArtifactId"]]["sha256"],
            }
            if item["sourceSha256"] != source["sha256"]:
                raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409)
            refs = [
                item["report"],
                *item["images"],
                *[
                    item.get(key)
                    for key in ("audio", "transcription", "transcript")
                    if item.get(key)
                ],
            ]
            for ref in refs:
                artifact = ActionApprovalLedger.retained_artifact(
                    db,
                    owner,
                    ref["id"],
                    digest=ref["sha256"],
                    size=ref["sizeBytes"],
                    mime=ref["mimeType"],
                )
                metadata = json.loads(artifact["metadata_json"]) if artifact else {}
                if (
                    metadata.get("kind") != "publication_media"
                    or metadata.get("mediaSource") != source
                ):
                    raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409)
                retained_media_source(db, owner, metadata)
                references[ref["id"]] = ref
        return list(references.values())
    except (AttributeError, KeyError, TypeError, ValueError):
        raise DomainError("PUBLICATION_MEDIA_SOURCE_UNAVAILABLE", 409) from None
