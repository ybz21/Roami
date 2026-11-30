import hashlib
import json
import runpy
import subprocess
import sys
from pathlib import Path

import pytest

SKILL = Path(__file__).parents[2] / "skills/okr-development"
COLLECTION = SKILL / "assets/.roami/okr/skills/collection-store/scripts/collection_store.py"
CONNECTOR = SKILL / "parts/connectors/publication-workload/scripts/prepare_daily.py"


def test_daily_candidate_from_project_registry(tmp_path):
    project_id = "fixture-project"
    batch_id = "c" * 32
    source = "x:123:project:fixture-project"
    workspace = {
        "projectId": project_id,
        "revision": 17,
        "startDate": "2025-01-01",
        "endDate": "2025-01-03",
        "projectFiles": {"connectorSkillBatches": True},
        "connectors": [
            {
                "id": "x-workload",
                "identity": source,
                "service": "publication-registry",
                "window": "day",
                "timezone": "Asia/Shanghai",
                "bindings": [{"metricId": "x-posts", "field": "published-count"}],
                "packageSha256": "a" * 64,
            }
        ],
        "metrics": [{"id": "x-posts", "source": "manual", "unit": "条"}],
    }

    def collection(*args):
        return subprocess.check_output(
            [
                sys.executable,
                str(COLLECTION),
                "--project",
                str(tmp_path),
                "--project-id",
                project_id,
                *args,
            ]
        )

    collection("init")
    submission = tmp_path / "submission.json"
    for number, when in (("1", "2025-01-01T15:59:59Z"), ("2", "2025-01-01T16:00:00Z")):
        submission.write_text(
            json.dumps(
                {
                    "businessKey": "x-" + number,
                    "platform": "x",
                    "accountId": "123",
                    "objectId": number,
                    "url": "https://example.com/" + number,
                    "publishedAt": when,
                    "mainReviewReceipt": "fixture-review-" + number,
                    "evidenceSha256": "b" * 64,
                }
            )
        )
        collection("register-publication", "--file", str(submission))

    def export_for(day):
        return collection(
            "list-publications",
            "--platform",
            "x",
            "--account-id",
            "123",
            "--published-on",
            day,
            "--timezone",
            "Asia/Shanghai",
        )

    prepare = runpy.run_path(str(CONNECTOR))["prepare"]
    captured = "2025-01-02T16:30:00Z"

    def candidate(coverage):
        return prepare(workspace, coverage, "x-workload", batch_id, captured, "evidence.json")

    raw = export_for("2025-01-02")
    result = candidate(raw)
    assert result["revision"] == 17
    assert result["batch"] == {
        "id": batch_id,
        "connectorId": "x-workload",
        "sourceIdentity": source,
        "packageSha256": "a" * 64,
        "date": "2025-01-02",
        "capturedAt": "2025-01-02T16:30:00+00:00",
        "windowStart": "2025-01-01T16:00:00+00:00",
        "windowEnd": "2025-01-02T16:00:00+00:00",
        "values": [{"metricId": "x-posts", "unit": "条", "value": 1}],
        "evidence": [{"path": "evidence.json", "sha256": hashlib.sha256(raw).hexdigest()}],
    }
    bad = json.loads(raw)
    bad["publishedCount"] = 28
    with pytest.raises(ValueError, match="differs from the unique publications"):
        candidate(json.dumps(bad).encode())
    bad["publications"][0]["publication"]["accountId"] = "999"
    with pytest.raises(ValueError, match="Coverage digest differs"):
        candidate(json.dumps(bad).encode())
    workspace["connectors"][0]["identity"] = "x:999:project:fixture-project"
    with pytest.raises(ValueError, match="does not match its receipt, source or day"):
        candidate(raw)
    with pytest.raises(ValueError, match="No approved publications"):
        prepare(
            workspace,
            export_for("2025-01-03"),
            "x-workload",
            batch_id,
            "2025-01-04T12:00:00Z",
            "evidence.json",
        )
