"""Native diagnostics retain provenance without granting task or publication outcomes."""

import copy
import json

import pytest
from test_task_reported_progress import reported_task

from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.protocol.errors import DomainError
from roami_agent.server.configuration import Settings
from roami_agent.storage.native_tool_observations import tool_diagnostic


async def diagnostic_task(store, tmp_path):
    runtime, task, run, receipt, page = await reported_task(store, tmp_path)
    receipt.pop("progress")
    receipt["state"] = "running"
    receipt["reportedToolError"] = {
        "source": "provider_transcript",
        "code": "CLAUDE_AUTO_CLASSIFIER_UNAVAILABLE",
        "tool": "Bash",
        "toolUseId": "original-tool",
        "directory": str(page),
        "providerConversationId": "provider-report",
        "promptId": "original-prompt",
        "sourceDigest": "b" * 64,
        "observedMs": 123456,
    }
    return runtime, task, run, receipt


async def model_status(runtime, task, *, include=False):
    return await runtime.tools.invoke(
        {
            "function": {
                "name": "task_status",
                "arguments": json.dumps(
                    {
                        "taskId": task["id"],
                        "includeResult": include,
                    }
                ),
            }
        },
        "main",
        {"owner": "alice", "conversation": task["origin_conversation_id"]},
    )


async def test_same_run_activity_retains_failure_and_later_recovery_without_a_terminal_result(
    store, tmp_path
):
    runtime, task, run, receipt = await diagnostic_task(store, tmp_path)
    executor = CodingExecutor(store, Settings())
    activity = {
        "providerConversationId": "provider-report",
        "promptId": "original-prompt",
        "sourceDigest": "e" * 64,
        "classifierTool": "Bash",
        "lastToolResultMs": 123456,
        "pendingTools": 0,
        "consecutiveClassifierErrors": 3,
    }

    async def observations():
        return await store.call(
            lambda db: [
                json.loads(row[0])
                for row in db.execute(
                    "SELECT payload_json FROM events WHERE task_id=? AND kind='task.execution_tool_activity' ORDER BY id",
                    (task["id"],),
                )
            ]
        )

    try:
        receipt["nativeToolActivity"] = activity
        await executor.record(task, run, receipt)
        await executor.record(task, run, receipt)
        recovery = {
            **activity,
            "sourceDigest": "f" * 64,
            "lastToolResultMs": 123457,
            "lastSuccessfulToolResultMs": 123457,
            "consecutiveClassifierErrors": 0,
        }
        await executor.record(task, run, {**receipt, "nativeToolActivity": recovery})
        saved = await observations()
        assert [item["activity"] for item in saved] == [activity, recovery]
        assert all(
            item["runId"] == run["id"]
            and item["revision"] == run["task_revision"]
            and item["observationOnly"]
            for item in saved
        )
        detail = await runtime.tasks.get("alice", task["id"])
        assert detail["attempts"][0]["result"] is None
        with pytest.raises(DomainError, match="INVALID_EXECUTOR_TOOL_ACTIVITY"):
            await executor.record(
                task,
                run,
                {**receipt, "nativeToolActivity": {**activity, "promptId": "different-input"}},
            )
        assert await observations() == saved
    finally:
        await runtime.close()


async def test_diagnostic_is_idempotent_historical_and_never_an_execution_result(store, tmp_path):
    runtime, task, run, receipt = await diagnostic_task(store, tmp_path)
    executor = CodingExecutor(store, Settings())
    try:
        await executor.record(task, run, receipt)
        await executor.record(task, run, receipt)
        detail = await runtime.tasks.get("alice", task["id"])
        diagnostic = detail["attempts"][0]["toolDiagnostic"]
        assert diagnostic["reported"] == receipt["reportedToolError"]
        assert diagnostic["diagnosticOnly"] is True
        assert detail["task"]["state"] == detail["attempts"][0]["state"] == "running"
        assert detail["attempts"][0]["result"] is None
        assert detail["attempts"][0]["finishedMs"] is None
        assert not detail["delivery"]["artifacts"]
        assert "executorToolDiagnostic" not in (await model_status(runtime, task))[0]
        status = (await model_status(runtime, task, include=True))[0]
        assert status["executorToolDiagnostic"] == diagnostic and status["executorResult"] is None
        later = copy.deepcopy(receipt)
        later.pop("reportedToolError")
        await executor.record(task, run, later)
        assert (await runtime.tasks.get("alice", task["id"]))["attempts"][0][
            "toolDiagnostic"
        ] == diagnostic
        assert (
            await store.call(
                lambda db: db.execute(
                    "SELECT count(*) FROM events WHERE task_id=? AND kind='task.execution_tool_diagnostic'",
                    (task["id"],),
                ).fetchone()[0]
            )
            == 1
        )
        assert (
            await store.call(
                lambda db: db.execute(
                    "SELECT count(*) FROM jobs WHERE kind IN ('task.verify','task.yield') AND aggregate_id=?",
                    (task["id"],),
                ).fetchone()[0]
            )
            == 0
        )
        assert (
            await store.call(
                lambda db: tool_diagnostic(db, task["id"], "other-run", run["task_revision"])
            )
            is None
        )
        assert (
            await store.call(
                lambda db: tool_diagnostic(db, task["id"], run["id"], run["task_revision"] + 1)
            )
            is None
        )
        with pytest.raises(DomainError, match="TASK_NOT_FOUND"):
            await runtime.tasks.get("bob", task["id"])
    finally:
        await runtime.close()


@pytest.mark.parametrize(
    "field,value",
    [
        ("source", "terminal_capture"),
        ("code", "SOME_OTHER_ERROR"),
        ("providerConversationId", "foreign"),
        ("sourceDigest", "not-a-digest"),
        ("promptId", ""),
        ("toolUseId", ""),
        ("tool", "x" * 257),
        ("observedMs", True),
        ("observedMs", 0),
        ("directory", "relative"),
    ],
)
async def test_unbound_or_malformed_diagnostic_does_not_enter_the_ledger(
    store, tmp_path, field, value
):
    runtime, task, run, receipt = await diagnostic_task(store, tmp_path)
    receipt["reportedToolError"][field] = value
    try:
        with pytest.raises(DomainError, match="INVALID_EXECUTOR_TOOL_DIAGNOSTIC"):
            await CodingExecutor(store, Settings()).record(task, run, receipt)
        detail = await runtime.tasks.get("alice", task["id"])
        assert "toolDiagnostic" not in detail["attempts"][0]
    finally:
        await runtime.close()


async def test_project_escape_provider_changes_and_same_digest_conflicts_are_rejected(
    store, tmp_path
):
    runtime, task, run, receipt = await diagnostic_task(store, tmp_path)
    executor = CodingExecutor(store, Settings())
    try:
        await executor.record(task, run, receipt)
        original = (await runtime.tasks.get("alice", task["id"]))["attempts"][0]["toolDiagnostic"]
        changed = copy.deepcopy(receipt)
        changed["reportedToolError"]["observedMs"] += 1
        with pytest.raises(DomainError, match="EXECUTOR_TOOL_DIAGNOSTIC_CONFLICT"):
            await executor.record(task, run, changed)
        changed = copy.deepcopy(receipt)
        changed["reportedToolError"]["directory"] = str(tmp_path)
        with pytest.raises(DomainError, match="INVALID_EXECUTOR_TOOL_DIAGNOSTIC"):
            await executor.record(task, run, changed)
        changed = copy.deepcopy(receipt)
        changed["reportedToolError"]["providerConversationId"] = "foreign"
        changed["sessionBinding"]["providerConversationId"] = "foreign"
        with pytest.raises(DomainError, match="INVALID_EXECUTOR_TOOL_DIAGNOSTIC"):
            await executor.record(task, run, changed)
        assert (await runtime.tasks.get("alice", task["id"]))["attempts"][0][
            "toolDiagnostic"
        ] == original
    finally:
        await runtime.close()


async def test_recorded_workspace_fallback_and_latest_provider_time_not_arrival_order(
    store, tmp_path
):
    runtime, task, run, receipt = await diagnostic_task(store, tmp_path)
    executor = CodingExecutor(store, Settings())
    try:
        await executor.record(task, run, receipt)
        original = (await runtime.tasks.get("alice", task["id"]))["attempts"][0]["toolDiagnostic"]
        delayed = copy.deepcopy(receipt)
        delayed.pop("workspace")
        delayed["reportedToolError"].update(sourceDigest="c" * 64, observedMs=123455)
        await executor.record(task, run, delayed)
        assert (await runtime.tasks.get("alice", task["id"]))["attempts"][0][
            "toolDiagnostic"
        ] == original
    finally:
        await runtime.close()


async def test_gateway_interaction_reports_current_input_wait_without_stopping(store, tmp_path):
    runtime, task, run, receipt = await diagnostic_task(store, tmp_path)
    receipt.pop("reportedToolError")
    executor = CodingExecutor(store, Settings())
    code = "CLAUDE_GATEWAY_COMPATIBILITY_WAIT"
    waiting = {**receipt, "nativeInteraction": {"code": code}}
    try:
        await executor.record(task, run, waiting)
        await executor.record(task, run, waiting)
        await executor.record(task, run, receipt)
        detail = await runtime.tasks.get("alice", task["id"])
        assert detail["task"]["state"] == detail["attempts"][0]["state"] == "running"
        assert detail["attempts"][0]["result"] is None
        assert detail["task"]["latestAttempt"]["interactionCode"] == code
        assert (await model_status(runtime, task))[0]["latestAttempt"]["interactionCode"] == code

        await executor.record(task, run, {**receipt, "nativeInteraction": {}})
        detail = await runtime.tasks.get("alice", task["id"])
        assert "interactionCode" not in detail["task"]["latestAttempt"]
        assert detail["task"]["state"] == "running"
        events = await store.call(
            lambda db: [
                json.loads(row[0])
                for row in db.execute(
                    "SELECT payload_json FROM events WHERE task_id=? AND kind='task.native_interaction' ORDER BY id",
                    (task["id"],),
                )
            ]
        )
        assert [event["code"] for event in events] == [code, None]
        assert all(
            event["runId"] == run["id"] and event["revision"] == task["revision"]
            for event in events
        )
    finally:
        await runtime.close()
