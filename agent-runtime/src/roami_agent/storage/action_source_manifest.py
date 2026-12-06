"""Retain exact files declared by a current run's already retained manifest."""

import json
import re
import tempfile
from pathlib import Path
from urllib.parse import quote

from roami_agent.protocol.errors import DomainError
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.task_deliverables import (
    output_digest,
    output_mime_type,
    output_removed,
    read_output,
)

MAX_MANIFEST_BYTES = 2 * 1024 * 1024
MAX_SOURCE_BYTES = 128 * 1024 * 1024


def _check_withdrawal(db, owner, identity, root, absolute):
    if output_removed(db, owner, identity["taskId"], identity["runId"], root, absolute):
        raise DomainError("ARTIFACT_OUTPUT_REMOVED", 409)


def declared_files(body, identity, paths):
    try:
        manifest = json.loads(body)
        if any(manifest["identity"][key] != value for key, value in identity.items()):
            raise ValueError("run identity")
        files = manifest["files"]
        if not isinstance(files, list) or len(files) > 1000:
            raise ValueError("file list")
        by_path = {item["path"]: item for item in files}
        if len(by_path) != len(files) or len(set(paths)) != len(paths):
            raise ValueError("duplicate file")
        entries = []
        for path in paths:
            item = by_path[path]
            relative = Path(path)
            if (
                relative.is_absolute()
                or relative.as_posix() != path
                or not relative.parts
                or any(part.startswith(".") or "\\" in part for part in relative.parts)
                or any(item[key] != value for key, value in identity.items())
                or type(item["bytes"]) is not int
                or not 0 < item["bytes"] <= MAX_SOURCE_BYTES
                or not re.fullmatch(r"[0-9a-f]{64}", item["sha256"])
            ):
                raise ValueError("invalid file identity")
            entries.append(item)
        return entries
    except (KeyError, TypeError, ValueError) as error:
        raise DomainError("INVALID_ACTION_SOURCE_MANIFEST", 409) from error


async def retain_action_sources(artifacts, owner, identity, manifest, paths, current_source):
    reference, root, source = await artifacts.db.call(current_source)
    if not 0 < reference["size_bytes"] <= MAX_MANIFEST_BYTES:
        raise DomainError("INVALID_ACTION_SOURCE_MANIFEST", 409)
    retained, body = await artifacts.read(owner, manifest)
    if retained["sha256"] != reference["sha256"]:
        raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409)
    entries = declared_files(body, identity, paths)
    result = []
    for entry in entries:
        path, digest, size = (entry[key] for key in ("path", "sha256", "bytes"))
        absolute = str(Path(source).parent / path)

        def validate(db, *_, absolute=absolute):
            current_source(db)
            _check_withdrawal(db, owner, identity, root, absolute)

        def linked(db, path=path, digest=digest, size=size, validate=validate):
            validate(db)
            return ActionApprovalLedger.linked_artifact(db, manifest, path, digest, size)

        artifact = await artifacts.db.call(linked)
        if artifact is None:
            with tempfile.TemporaryDirectory(
                prefix=".action-source-", dir=artifacts.data_root
            ) as directory:
                staged = Path(directory) / "source"
                try:
                    original, actual_size = await artifacts._io(
                        read_output,
                        root,
                        quote(absolute, safe="/"),
                        size,
                        staged,
                    )
                    if actual_size != size or await artifacts._io(output_digest, staged) != digest:
                        raise ValueError("changed file")
                except (OSError, ValueError) as error:
                    raise DomainError("ACTION_SOURCE_CHANGED", 409) from error
                artifact = await artifacts.put_file(
                    owner,
                    staged,
                    task_id=identity["taskId"],
                    name=Path(path).name,
                    mime_type=output_mime_type(original),
                    metadata={
                        "kind": "deliverable",
                        "runId": identity["runId"],
                        "sourceFile": original,
                        "sourcePath": path,
                        "sourceEvidence": [{"id": manifest, "sha256": retained["sha256"]}],
                    },
                    validate_source=validate,
                )

            def link(
                db, ident=artifact["id"], path=path, digest=digest, size=size, validate=validate
            ):
                validate(db)
                ActionApprovalLedger.link_artifact(
                    db, ident, manifest, retained["sha256"], path, digest, size
                )
                return ActionApprovalLedger.linked_artifact(db, manifest, path, digest, size)

            artifact = await artifacts.db.call(link, write=True)
        if not artifact:
            raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409)
        verified, _ = await artifacts.verified_path(owner, artifact["id"])
        if verified["sha256"] != digest or verified["sizeBytes"] != size:
            raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409)
        result.append({"path": path, "artifactId": verified["id"], "sha256": digest})

    def check_all(db):
        current_source(db)
        for entry, snapshot in zip(entries, result, strict=True):
            absolute = str(Path(source).parent / entry["path"])
            _check_withdrawal(db, owner, identity, root, absolute)
            if not ActionApprovalLedger.run_deliverable(
                db,
                snapshot["artifactId"],
                owner,
                identity["taskId"],
                entry["sha256"],
                identity["runId"],
            ):
                raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409)

    await artifacts.db.call(check_all)
    return {"manifestArtifactId": manifest, "files": result}
