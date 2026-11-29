"""Prepare a daily project publication count from a reviewed registry export."""

import argparse
import hashlib
import json
import re
from datetime import UTC, date, datetime, time, timedelta
from pathlib import Path, PurePosixPath
from zoneinfo import ZoneInfo


def read_bytes(path):
    if not path.is_file():
        raise ValueError("Expected a regular input file")
    limit = 4 * 1024 * 1024
    with path.open("rb") as stream:
        body = stream.read(limit + 1)
    if len(body) > limit:
        raise ValueError("Input exceeds the evidence size limit")
    return body


def sha256(body):
    return hashlib.sha256(body).hexdigest()


def canonical_digest(value):
    return sha256(
        json.dumps(
            value, ensure_ascii=False, sort_keys=True, separators=(",", ":")
        ).encode()
    )


def instant(value):
    parsed = datetime.fromisoformat(value)
    if parsed.utcoffset() is None:
        raise ValueError("Timestamp must include its timezone")
    return parsed.astimezone(UTC)


def registry_count(coverage, platform, account, start, end):
    entries = coverage["publications"]
    if not entries:
        raise ValueError("No approved publications were registered for this day")
    if coverage["coverageSha256"] != canonical_digest(entries):
        raise ValueError("Coverage digest differs from the exported rows")
    objects, business_keys = set(), set()
    for entry in entries:
        publication = entry["publication"]
        if (
            entry["sha256"] != canonical_digest(publication)
            or publication["platform"] != platform
            or publication["accountId"] != account
            or not start <= instant(publication["publishedAt"]) < end
            or not publication["url"].startswith("https://")
            or not publication["mainReviewReceipt"].strip()
            or not re.fullmatch(r"[a-f0-9]{64}", publication["evidenceSha256"])
            or not publication["objectId"].strip()
            or publication["objectId"] in objects
            or not publication["businessKey"].strip()
            or publication["businessKey"] in business_keys
        ):
            raise ValueError("Registry row does not match its receipt, source or day")
        objects.add(publication["objectId"])
        business_keys.add(publication["businessKey"])
    if type(coverage["publishedCount"]) is not int or coverage["publishedCount"] != len(
        objects
    ):
        raise ValueError("Exported count differs from the unique publications")
    return len(objects)


def prepare(workspace, raw, connector_id, batch_id, captured_at, evidence_path):
    workspace = workspace.get("data", workspace)
    revision = workspace["revision"]
    if (
        type(revision) is not int
        or revision < 1
        or workspace["projectFiles"]["connectorSkillBatches"] is not True
        or not re.fullmatch(r"[a-f0-9]{32}", batch_id)
    ):
        raise ValueError("Use a confirmed workspace and a persisted batch key")
    matches = [item for item in workspace["connectors"] if item["id"] == connector_id]
    if len(matches) != 1:
        raise ValueError("Connector is not confirmed in this workspace")
    connector = matches[0]
    identity = re.fullmatch(
        r"([a-z][a-z0-9-]*):([^:]+):project:([^:]+)", connector["identity"]
    )
    if (
        connector["service"] != "publication-registry"
        or connector["window"] != "day"
        or not identity
        or identity[3] != workspace["projectId"]
        or not re.fullmatch(r"[a-f0-9]{64}", connector["packageSha256"])
        or len(connector["bindings"]) != 1
        or connector["bindings"][0]["field"] != "published-count"
    ):
        raise ValueError(
            "Connector does not bind this project's daily publication registry"
        )
    metric_id = connector["bindings"][0]["metricId"]
    metric = next(item for item in workspace["metrics"] if item["id"] == metric_id)
    if metric["source"] != "manual" or not metric["unit"].strip():
        raise ValueError("Connector must bind a count metric with a confirmed unit")

    coverage = json.loads(raw)
    day_value = coverage["publishedOn"]
    day = date.fromisoformat(day_value)
    if (
        coverage["candidateOnly"] is not True
        or coverage["accountDailyCountKnown"] is not False
        or coverage["scope"] != "registered-project-publications"
        or coverage["projectId"] != workspace["projectId"]
        or coverage["timezone"] != connector["timezone"]
        or day.isoformat() != day_value
        or not workspace["startDate"] <= day_value <= workspace["endDate"]
    ):
        raise ValueError(
            "Registry export does not match the confirmed project, timezone or date"
        )
    zone = ZoneInfo(connector["timezone"])
    day_start = datetime.combine(day, time.min, zone).astimezone(UTC)
    next_day = datetime.combine(day + timedelta(days=1), time.min, zone).astimezone(UTC)
    captured = instant(captured_at)
    if not day_start < captured <= datetime.now(UTC):
        raise ValueError(
            "Use the actual export time after the start of the selected day"
        )
    end = min(captured, next_day)
    count = registry_count(coverage, identity[1], identity[2], day_start, end)
    return {
        "revision": revision,
        "batch": {
            "id": batch_id,
            "connectorId": connector_id,
            "packageSha256": connector["packageSha256"],
            "sourceIdentity": connector["identity"],
            "date": day_value,
            "capturedAt": captured.isoformat(),
            "windowStart": day_start.isoformat(),
            "windowEnd": end.isoformat(),
            "values": [{"metricId": metric_id, "unit": metric["unit"], "value": count}],
            "evidence": [{"path": evidence_path, "sha256": sha256(raw)}],
        },
    }


def project_evidence(project, name):
    path = PurePosixPath(name)
    if (
        path.is_absolute()
        or not path.parts
        or path.as_posix() != name
        or ".." in path.parts
        or any(char in name for char in "\\:%?#")
    ):
        raise ValueError("Use the registry export's project-relative file path")
    current = project.resolve(strict=True)
    for part in path.parts:
        current /= part
        if current.is_symlink():
            raise ValueError("Registry export symlinks are not allowed")
    return current


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--project", type=Path, required=True)
    parser.add_argument("--workspace", type=Path, required=True)
    parser.add_argument("--connector", required=True)
    parser.add_argument("--batch-id", required=True)
    parser.add_argument("--captured-at", required=True)
    parser.add_argument("--coverage", required=True)
    args = parser.parse_args()
    try:
        raw = read_bytes(project_evidence(args.project, args.coverage))
        request = prepare(
            json.loads(read_bytes(args.workspace)),
            raw,
            args.connector,
            args.batch_id,
            args.captured_at,
            args.coverage,
        )
    except (KeyError, OSError, StopIteration, TypeError, ValueError) as error:
        parser.exit(1, f"{error}\n")
    print(json.dumps(request, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
