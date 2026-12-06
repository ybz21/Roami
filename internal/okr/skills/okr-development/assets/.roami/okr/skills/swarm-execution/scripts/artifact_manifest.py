"""Build or verify a managed task's local artifact manifest."""

import argparse
import hashlib
import json
import os
import sys
from pathlib import Path, PurePosixPath

IDENTITY_FIELDS = ("taskId", "revision", "runId")


def project_file(directory, name):
    if not isinstance(name, str) or not name:
        raise ValueError("Each file needs a nonempty relative path")
    relative = PurePosixPath(name)
    if (
        relative.is_absolute()
        or relative.as_posix() != name
        or any(part.startswith(".") for part in relative.parts)
    ):
        raise ValueError(
            f"Use a visible path relative to the manifest directory: {name}"
        )
    path = directory / relative
    if path.resolve(strict=True) != path or not path.is_file():
        raise ValueError(f"Use an existing regular file without symlinks: {name}")
    return path


def artifact_entry(directory, name, identity):
    path = project_file(directory, name)
    with path.open("rb") as stream:
        before = os.fstat(stream.fileno())
        digest = hashlib.file_digest(stream, "sha256").hexdigest()
        after = os.fstat(stream.fileno())
    current = path.stat()
    fields = ("st_dev", "st_ino", "st_size", "st_mtime_ns", "st_ctime_ns")
    signature = tuple(getattr(before, field) for field in fields)
    if not before.st_size or any(
        tuple(getattr(observed, field) for field in fields) != signature
        for observed in (after, current)
    ):
        raise ValueError(
            f"Finish writing the nonempty file before computing its digest: {name}"
        )
    return {**identity, "path": name, "bytes": after.st_size, "sha256": digest}


def checked_identity(record, identity):
    return (
        isinstance(record, dict)
        and type(record.get("revision")) is int
        and all(record.get(field) == identity[field] for field in IDENTITY_FIELDS)
    )


def entries_for(directory, names, identity):
    if not names or len(set(names)) != len(names):
        raise ValueError("List each delivered file exactly once")
    return [artifact_entry(directory, name, identity) for name in names]


def check_manifest(directory, name, identity):
    manifest = project_file(directory, name)
    data = json.loads(manifest.read_bytes())
    if not isinstance(data, dict) or not checked_identity(
        data.get("identity"), identity
    ):
        raise ValueError("Manifest identity differs from this task, revision or run")
    rows = data.get("files")
    if not isinstance(rows, list) or not all(
        checked_identity(item, identity) and isinstance(item.get("path"), str)
        for item in rows
    ):
        raise ValueError(
            "Each files entry needs its relative path and the current task identity"
        )
    paths = [item["path"] for item in rows]
    if manifest.name in paths:
        raise ValueError("Do not list the manifest as one of its own files")
    expected = entries_for(manifest.parent, paths, identity)
    mismatches = [
        wanted["path"]
        for actual, wanted in zip(rows, expected, strict=True)
        if type(actual.get("bytes")) is not int
        or any(actual.get(field) != wanted[field] for field in ("bytes", "sha256"))
    ]
    if mismatches:
        raise ValueError("File bytes or SHA256 differ: " + ", ".join(mismatches))
    return {"valid": True, "identity": identity, "files": expected}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--task-id", required=True)
    parser.add_argument("--revision", type=int, required=True)
    parser.add_argument("--run-id", required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument(
        "--files",
        nargs="+",
        help="relative files to include in a new manifest on stdout",
    )
    mode.add_argument(
        "--check",
        metavar="MANIFEST",
        help="verify an existing manifest against the files",
    )
    args = parser.parse_args()
    if not args.task_id.strip() or not args.run_id.strip() or args.revision < 1:
        parser.error("Use the current task ID, positive revision, and run ID")
    identity = {"taskId": args.task_id, "revision": args.revision, "runId": args.run_id}
    try:
        directory = args.directory.resolve(strict=True)
        if args.check:
            result = check_manifest(directory, args.check, identity)
        else:
            result = {
                "identity": identity,
                "files": entries_for(directory, args.files, identity),
            }
    except (OSError, ValueError) as error:
        print(error, file=sys.stderr)
        return 1
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
