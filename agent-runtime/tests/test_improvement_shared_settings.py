"""Runtime RSI exposes shared model spending instead of a second quota editor."""

import json

import pytest

from roami_rsi.service import ImprovementStatus


class Model:
    model = "fixture"


@pytest.mark.parametrize(
    "state,expected", [("failed", "failed"), ("done", "succeeded"), ("unknown", "unknown")]
)
def test_research_action_keeps_actual_workflow_state(tmp_path, state, expected):
    service = ImprovementStatus(tmp_path)
    ident = service.runs.create("local", "formal-fixture", "manual", {})
    with service.ledger.connection() as db:
        db.execute("UPDATE rsi_pipeline_runs SET cycle_id='cycle' WHERE id=?", (ident,))
        action = service.research._enqueue(db, "local", "review", "cycle", {})
        db.execute("UPDATE rsi_actions SET state=? WHERE id=?", (state, action))
    service.run_lifecycle.sync_research("local")
    stage = next(
        node for node in service.runs.get("local", ident)["nodes"] if node["node"] == "review"
    )
    assert stage["state"] == expected
    artifacts = service.runs.get("local", ident)["artifacts"]
    assert len(artifacts) == 1 and artifacts[0]["node"] == "review"
    receipt = json.loads(service.runs.read_artifact("local", ident, artifacts[0]["id"])["text"])
    assert receipt["state"] == state
    service.run_lifecycle.sync_research("local")
    assert len(service.runs.get("local", ident)["artifacts"]) == 1


def test_stage_receipt_omits_private_repair_payload(tmp_path):
    service = ImprovementStatus(tmp_path)
    ident = service.runs.create("local", "receipt-fixture", "manual", {})
    with service.ledger.connection() as db:
        db.execute("UPDATE rsi_pipeline_runs SET cycle_id='cycle' WHERE id=?", (ident,))
        action = service.research._enqueue(db, "local", "repair", "cycle", {})
        db.execute(
            "UPDATE rsi_actions SET state='done',result_json=? WHERE id=?",
            (
                json.dumps(
                    {
                        "candidate_build_hash": "c" * 64,
                        "patch": "private fixture",
                        "private_answers": [42],
                    }
                ),
                action,
            ),
        )
    service.run_lifecycle.sync_research("local")
    artifacts = service.runs.get("local", ident)["artifacts"]
    receipt = json.loads(service.runs.read_artifact("local", ident, artifacts[0]["id"])["text"])
    assert receipt["result"] == {"candidate_build_hash": "c" * 64}
