"""An enclosing evaluator window is context, never a provider or task limit."""

import json
from dataclasses import asdict, replace
from pathlib import Path

import pytest

from roami_agent.app import Runtime
from roami_agent.context.execution_timing import execution_timing
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.models import ModelEvent
from roami_agent.server.configuration import Settings
from roami_rsi.evaluation.execution.executors import NativeFilesExecutor
from roami_rsi.evaluation.protocol_suite import protocol_suite


async def test_original_evaluator_window_reaches_model_without_changing_saved_routes(tmp_path):
    messages_seen, routes = [], []
    settings = Settings()
    original = asdict(settings)

    class Model:
        model = "execution-window-fixture"

        async def stream(self, messages, tools):
            messages_seen.append(messages)
            yield ModelEvent("text", "fixture answer")
            yield ModelEvent("usage", {"prompt_tokens": 10, "completion_tokens": 2})

    def factory(effective, role):
        routes.append((role, effective.route("main" if role == "main" else "worker")))
        return Model()

    case = protocol_suite()["cases"][0]
    case["limits"]["seconds"] = 37
    original_case = json.loads(json.dumps(case))
    await NativeFilesExecutor(settings, provider_factory=factory, runtime_factory=Runtime).run(
        case, {}, tmp_path
    )
    timing_messages = [
        m["content"]
        for messages in messages_seen
        for m in messages
        if m["role"] == "system"
        and isinstance(m["content"], str)
        and m["content"].startswith("Current execution window")
    ]
    assert timing_messages, "The real outer window was hidden from the model"
    value = json.loads(timing_messages[0].split(": ", 1)[1].split(". Original task", 1)[0])
    assert 0 < value["remainingSeconds"] <= 37
    assert value["deadlineSource"] == "enclosing_execution"
    assert "elapsedSeconds" not in value and "runId" not in value
    assert all(
        route == settings.route("main" if role == "main" else "worker") for role, route in routes
    )
    assert asdict(settings) == original and case == original_case


SCENARIOS = json.loads(
    (
        Path(__file__).resolve().parents[2] / "cases/case-80-mech-ew01/input/timing-scenarios.json"
    ).read_text()
)["scenarios"]


@pytest.mark.parametrize("scenario", SCENARIOS, ids=lambda value: value["name"])
def test_clock_uses_existing_earliest_window_without_inventing_limits(scenario):
    turn = (
        {
            "executionRunId": "attempt",
            "executionStartedMs": 10000,
            "executionDeadlineMs": scenario["own"],
        }
        if scenario["native"]
        else {}
    )
    original = dict(turn)
    value = execution_timing(turn, scenario["observed"], enclosing_deadline_ms=scenario["outer"])
    if scenario["expected"] is None:
        assert value is None
    else:
        expected = {"observedMs": scenario["observed"], **scenario["expected"]}
        if scenario["native"]:
            expected.update(runId="attempt", startedMs=10000)
        assert value == expected
    assert turn == original


@pytest.mark.parametrize(
    "seconds,main_timeout,worker_timeout,expected_main,expected_worker",
    [
        (900, 0, 0, 0, 0),
        (900, 30, 45, 30, 45),
        (900, 1200, 1200, 1200, 1200),
        (30, 0, 0, 0, 0),
        (900, 30, 0, 30, 0),
    ],
)
async def test_executor_keeps_explicit_deadlines_and_case_upper_bound(
    tmp_path, seconds, main_timeout, worker_timeout, expected_main, expected_worker
):
    observed = {}

    class Rejected:
        model = "deadline-fixture"

        async def stream(self, messages, tools):
            raise DomainError("MODEL_HTTP_401")
            yield ModelEvent("text", "unreachable")

    def factory(settings, role):
        route = settings.route("main" if role == "main" else "worker")
        observed[role] = route.timeout_seconds
        return Rejected()

    settings = Settings(
        timeout_seconds=main_timeout,
        worker_route=replace(Settings().route("worker"), timeout_seconds=worker_timeout),
    )
    case = protocol_suite()["cases"][0]
    case["limits"]["seconds"] = seconds
    result = await NativeFilesExecutor(
        settings, provider_factory=factory, runtime_factory=Runtime
    ).run(case, {}, tmp_path)
    assert observed == {"main": expected_main, "worker": expected_worker, "memory": expected_worker}
    assert not result["verified_delivery"]


def test_request_deadline_is_bound_to_the_execution_contract():
    unlimited = NativeFilesExecutor(Settings(), runtime_factory=Runtime)
    bounded = NativeFilesExecutor(Settings(timeout_seconds=30), runtime_factory=Runtime)
    assert unlimited.model_hash != bounded.model_hash
