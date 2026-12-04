"""Reject derived artifacts if their recorded source bytes are no longer available."""

from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import row


def retained_sources(db, owner, sources):
    if not isinstance(sources, list) or not sources:
        raise DomainError("ARTIFACT_SOURCE_UNAVAILABLE", 409)

    def retained(ident, digest):
        return row(
            db,
            "SELECT 1 FROM artifacts a WHERE a.id=? AND a.owner_id=? AND a.sha256=? "
            "AND a.deleted_ms IS NULL AND a.purged_ms IS NULL AND NOT EXISTS "
            "(SELECT 1 FROM memory_tombstones t WHERE t.owner_id=a.owner_id AND t.source_fingerprint=a.sha256)",
            (ident, owner, digest),
        )

    for item in sources:
        if not isinstance(item, dict) or not retained(item.get("id"), item.get("sha256")):
            raise DomainError("ARTIFACT_SOURCE_UNAVAILABLE", 409)
        parent = row(
            db,
            "SELECT manifest_artifact_id,manifest_sha256 FROM artifact_source_files WHERE artifact_id=?",
            (item["id"],),
        )
        if parent and not retained(parent["manifest_artifact_id"], parent["manifest_sha256"]):
            raise DomainError("ARTIFACT_SOURCE_UNAVAILABLE", 409)
