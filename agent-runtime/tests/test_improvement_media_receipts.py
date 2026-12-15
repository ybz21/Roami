"""A completed process without a valid receipt is not an observed zero score."""

import base64
import io
import json
import subprocess
import sys
from pathlib import Path

import pytest
from test_improvement_media import wav

from roami_rsi.domain.contracts import digest
from roami_rsi.evaluation.benchmarks.media_tasks import PROGRAM, grade_media
from roami_rsi.evaluation.native_judgment import native_judgment, report_judgments
from roami_rsi.evaluation.trial_evidence import trial_summary
from roami_rsi.integrations.artifact_files import materialize
from roami_rsi.presentation.run_results import results_view
from roami_rsi.workflows.pipeline_reports import store_evaluation_summary


def payload(body, *, status=0):
    code = "import pathlib,sys\n"
    if body is not None:
        code += (
            "pathlib.Path(sys.argv[sys.argv.index('--reward-json')+1]).write_text("
            + repr(body)
            + ")\n"
        )
    code += "raise SystemExit(" + str(status) + ")\n"
    return {"media_kind": "repair", "upstream_verifier": code, "golden": {}}


def receipt(body, *, status=0):
    result = subprocess.run(
        [sys.executable, "-c", PROGRAM],
        input=json.dumps(payload(body, status=status)).encode(),
        capture_output=True,
        check=False,
        timeout=10,
    )
    assert result.returncode == 0, result.stderr.decode()
    return json.loads(result.stdout)


@pytest.mark.parametrize(
    "body",
    [
        None,
        "{}",
        "not json",
        "[]",
        "null",
        '{"reward":true}',
        '{"reward":"0.8"}',
        '{"reward":NaN}',
        '{"reward":Infinity}',
        '{"reward":-0.1}',
        '{"reward":1.1}',
    ],
)
def test_missing_or_invalid_native_receipt_has_no_score(body):
    result = receipt(body)
    assert result["reward"] is None
    assert result["checks"]["verifier_result_valid"] is False


@pytest.mark.parametrize("score", [0, 0.8, 1])
def test_real_zero_and_valid_native_reward_are_preserved(score):
    result = receipt(json.dumps({"reward": score}))
    assert result["reward"] == score
    assert result["checks"]["verifier_exited"] is True
    assert result["checks"]["verifier_result_valid"] is True


def test_timeout_returns_a_failed_receipt_without_a_synthetic_score(monkeypatch, capsys):
    def timed_out(*args, **kwargs):
        raise subprocess.TimeoutExpired("native-verifier", 300)

    monkeypatch.setattr(subprocess, "run", timed_out)
    monkeypatch.setattr(sys, "stdin", io.StringIO(json.dumps(payload(None))))
    exec(compile(PROGRAM, "trusted_media_program.py", "exec"), {})  # noqa: S102 - trusted evaluator constant
    result = json.loads(capsys.readouterr().out)
    assert result["reward"] is None
    assert result["checks"]["verifier_exited"] is False
    assert result["checks"]["verifier_result_valid"] is False


async def test_invalid_receipt_reaches_case_evidence_without_becoming_zero(tmp_path):
    source = wav(64)
    case = {
        "files": {},
        "asset_files": {"materials/noisy.wav": base64.b64encode(source).decode()},
        "judge": {
            "media_kind": "repair",
            "upstream_verifier": "fixture",
            "minimum_reward": 0.8,
            "golden": {},
        },
        "origin": {"verifier_sha256": digest("fixture")},
    }
    workspace = tmp_path / "work"
    materialize(case, workspace)
    (workspace / "output").mkdir()
    (workspace / "output/enhanced.wav").write_bytes(source)

    class Executor:
        async def sandbox(self, *args, **kwargs):
            return json.dumps(
                {
                    "reward": None,
                    "checks": {"verifier_exited": True, "verifier_result_valid": False},
                }
            ).encode()

    grade = await grade_media(case, workspace, Executor())
    assert grade["passed"] is False
    evidence = native_judgment(grade)
    assert "native_metric" not in evidence
    assert evidence["native_verifier_ran"] is False
    assert evidence["native_metric_minimum"] == 0.8
    from test_improvement_pipeline import setup_run

    service, run_id = setup_run(tmp_path / "records")
    service.runs.case(
        "local", run_id, trial_summary({"id": "a"}, {"grade": grade, "metrics": {"tokens": 0}})
    )
    service.runs.set_state("local", run_id, "failed", {"cases": 1, "passed": 0})
    saved = results_view(service.runs, "local", run_id)["runs"][0]["caseEvidence"]["a"]
    assert saved["native_judgment"]["native_verifier_ran"] is False
    assert "native_metric" not in saved["native_judgment"]
    store_evaluation_summary(service.runs, "local", run_id)
    run = service.runs.get("local", run_id)
    artifact = next(a for a in run["artifacts"] if a["name"] == "evaluation-summary.md")
    text = service.runs.read_artifact("local", run_id, artifact["id"])["text"]
    assert '"native_metric":' not in text
    assert '"native_metric_minimum": 0.8' in text


def test_failed_receipt_flag_prevents_legacy_zero_from_becoming_observed():
    grade = {
        "native_metric": 0,
        "native_metric_minimum": 0.8,
        "grade_scope": "original_media_verifier_plus_frozen_delivery_checks",
        "checks": {"verifier_exited": True, "verifier_result_valid": False},
    }
    evidence = native_judgment(grade)
    assert "native_metric" not in evidence and evidence["native_verifier_ran"] is False


def sample():
    return json.loads(
        (
            Path(__file__).parents[2] / "cases/case-70-mech-md01/input/native-receipt.json"
        ).read_text()
    )


def test_actual_verifier_receipt_exports_only_public_numeric_components():
    body = sample()
    result = receipt(json.dumps(body))
    assert result["reward"] == body["reward"]
    assert result["checks"]["verifier_result_valid"] is True
    observed = result["native_audio_diagnostic"]
    assert observed["in_window_reward"] == body["in_window_reward"]
    assert observed["out_window"] == body["details"]["out_window"]
    assert observed["in_window"]["lsd_4_8kHz"] == 0.45
    assert "dnsmos_ref_ovl" not in observed["in_window"]
    assert "PRIVATE_" not in json.dumps(result)
    assert "private_start" not in json.dumps(result)


@pytest.mark.parametrize(
    "value",
    [None, True, "PRIVATE_VALUE", [], {}, float("nan"), float("inf"), -float("inf"), 10**400],
)
def test_unavailable_component_is_null_and_does_not_replace_valid_total(value):
    body = sample()
    body["details"]["in_window"]["pesq_wb"] = value
    body["out_window_reward"] = value
    result = receipt(json.dumps(body))
    assert result["reward"] == body["reward"]
    assert result["native_audio_diagnostic"]["in_window"]["pesq_wb"] is None
    assert result["native_audio_diagnostic"]["out_window_reward"] is None
    json.dumps(result, allow_nan=False)


@pytest.mark.parametrize("reward", [None, True, float("nan")])
def test_invalid_verdict_does_not_publish_components_as_a_completed_measurement(reward):
    body = sample()
    body["reward"] = reward
    result = receipt(json.dumps(body))
    assert result["reward"] is None and result["native_audio_diagnostic"] is None


def test_nonzero_verifier_exit_does_not_publish_components():
    result = receipt(json.dumps(sample()), status=1)
    assert result["reward"] is None and result["native_audio_diagnostic"] is None


async def test_components_reach_case_detail_and_report_without_changing_pass_state(tmp_path):
    source = wav(64)
    case = {
        "id": "a",
        "files": {},
        "asset_files": {"materials/noisy.wav": base64.b64encode(source).decode()},
        "judge": {
            "media_kind": "repair",
            "upstream_verifier": "fixture",
            "minimum_reward": 0.8,
            "golden": {},
        },
        "origin": {"verifier_sha256": digest("fixture")},
    }
    workspace = tmp_path / "work"
    materialize(case, workspace)
    (workspace / "output").mkdir()
    (workspace / "output/enhanced.wav").write_bytes(source)
    body = sample()
    components = {key: body[key] for key in ["in_window_reward", "out_window_reward"]}
    components.update(body["details"])
    components["in_window"]["stoi"] = float("nan")

    class Executor:
        async def sandbox(self, *args, **kwargs):
            return json.dumps(
                {
                    "reward": body["reward"],
                    "checks": {"verifier_exited": True, "verifier_result_valid": True},
                    "native_audio_diagnostic": components,
                }
            ).encode()

    grade = await grade_media(case, workspace, Executor())
    assert grade["passed"] is False and grade["native_metric"] == body["reward"]
    assert grade["reason"] == "native_metric_below_threshold"
    expected = grade["native_audio_diagnostic"]
    assert expected["in_window"]["stoi"] is None
    assert "PRIVATE_" not in json.dumps(grade)
    evidence = native_judgment(grade)
    assert evidence["native_audio_diagnostic"] == expected
    assert (
        report_judgments([{"case_id": "a", "native_judgment": evidence}])[0][
            "native_audio_diagnostic"
        ]
        == expected
    )
    from test_improvement_pipeline import setup_run

    service, run_id = setup_run(tmp_path / "records")
    service.runs.case(
        "local", run_id, trial_summary(case, {"grade": grade, "metrics": {"tokens": 0}})
    )
    service.runs.set_state("local", run_id, "failed", {"cases": 1, "passed": 0})
    saved = results_view(service.runs, "local", run_id)["runs"][0]["caseEvidence"]["a"]
    assert saved["native_judgment"]["native_audio_diagnostic"] == expected
    store_evaluation_summary(service.runs, "local", run_id)
    run = service.runs.get("local", run_id)
    artifact = next(a for a in run["artifacts"] if a["name"] == "evaluation-summary.md")
    text = service.runs.read_artifact("local", run_id, artifact["id"])["text"]
    assert '"native_audio_diagnostic":' in text and "PRIVATE_" not in text


def test_failed_measurement_removes_stale_components_and_legacy_reports_still_work():
    grade = {
        "native_metric": 0,
        "native_audio_diagnostic": {"in_window_reward": 0.55},
        "grade_scope": "original_media_verifier_plus_frozen_delivery_checks",
        "checks": {"verifier_exited": True, "verifier_result_valid": False},
    }
    observed = native_judgment(grade)
    assert "native_metric" not in observed and "native_audio_diagnostic" not in observed
    legacy = {"native_metric": 0.2, "native_metric_minimum": 0.8}
    assert native_judgment(legacy) == legacy
