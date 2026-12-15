import json

import pytest
from test_improvement_control import suite_file
from test_improvement_workflow import make_suite

from roami_agent.protocol.errors import DomainError
from roami_agent.server.configuration import Settings
from roami_rsi.presentation.experiment_preview import preview
from roami_rsi.service import ImprovementStatus


def test_preview_checks_setup_without_requiring_an_independent_token_budget(tmp_path):
    service = ImprovementStatus(tmp_path)
    control = service.control
    control.register_machine("local", {"id": "a", "label": "A", "mode": "container"})
    control.register_suite("local", suite_file(tmp_path))
    control.save(
        "local",
        {**control.preferences("local"), "suite_id": "data", "machine_ids": ["a"]},
    )
    with service.ledger.connection() as db:
        before = list(db.iterdump())
    result = preview(service, "local", Settings())
    assert result["cases"] == 60 and result["episodes"] == 60
    assert result["reservation_tokens"] is None
    assert "RSI_FORMAL_SUITE_INCOMPLETE" in result["blockers"]
    assert "RSI_BUDGET_REQUIRED" not in result["blockers"]
    assert result["next_run"] is None and result["runtime_preflight_required"]
    with service.ledger.connection() as db:
        assert list(db.iterdump()) == before
    assert "RSI_SUITE_NOT_FOUND" in preview(service, "other", Settings())["blockers"]


def test_missing_artifact_calibration_is_explicit_and_not_a_zero_cost_estimate(tmp_path):
    service = ImprovementStatus(tmp_path)
    path = tmp_path / "formal.json"
    path.write_text(json.dumps(make_suite()))
    service.control.register_suite("local", path)
    service.control.save("local", {**service.control.preferences("local"), "suite_id": "daily"})
    result = preview(service, "local", Settings())
    assert result["artifact_cases"] > 0
    assert "RSI_ARTIFACT_REVIEW_REQUIRED" in result["blockers"]
    assert result["reservation_tokens"] is None


def test_visual_configuration_preserves_trusted_targets_and_rejects_stale_writes(tmp_path):
    service = ImprovementStatus(tmp_path)
    workflow = service.research
    initial = workflow.configure(
        "local", {**workflow.settings("local"), "repo": str(tmp_path), "base_commit": "a" * 40}
    )
    fields = {
        k: initial[k]
        for k in (
            "revision",
            "enabled",
            "model_seconds",
            "max_attempts",
            "observation_days",
        )
    }
    saved = workflow.configure_experiment("local", {**fields, "max_attempts": 3})
    trusted = workflow.settings("local")
    assert trusted["repo"] == str(tmp_path) and trusted["base_commit"] == "a" * 40
    assert trusted["repair_executor"] == "codex" and saved["max_attempts"] == 3
    assert "repo" not in saved and "base_commit" not in saved
    with pytest.raises(DomainError, match="SETTINGS_CONFLICT"):
        workflow.configure_experiment("local", fields)
    with pytest.raises(DomainError):
        workflow.configure_experiment("local", {**fields, "repo": "/untrusted"})
    assert workflow.settings("other")["revision"] == 0
