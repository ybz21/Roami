"""Execution failure classification, progress diagnostics, and cancellation settlement."""

import asyncio

from roami_agent.executors.workspace import NativeWorkspaceRejected
from roami_agent.protocol.errors import (
    NATIVE_ADMISSION_DEFERRED,
    DomainError,
    ToolPreflightError,
    public_error_code,
)
from roami_agent.storage.database import row, rows


def execution_failure(exc):
    code = (
        exc.code
        if isinstance(exc, DomainError)
        else "EXECUTION_TIMEOUT"
        if isinstance(exc, TimeoutError)
        else "EXECUTION_FAILED"
    )
    causes, seen, cause = [], set(), exc
    while cause is not None and id(cause) not in seen and len(seen) < 8:
        seen.add(id(cause))
        if (
            isinstance(cause, DomainError)
            and (public := public_error_code(cause.code))
            and public not in causes
        ):
            causes.append(public)
        cause = cause.__cause__ or (None if cause.__suppress_context__ else cause.__context__)
    result = {
        "state": "failed",
        "summary": code,
        "errorCode": code,
        "failure": {"exceptionType": type(exc).__name__, "causeCodes": causes},
    }
    if isinstance(exc, NativeWorkspaceRejected):
        result.update(exc.result)
        result["failure"] = {
            "exceptionType": type(exc).__name__,
            "causeCodes": causes,
            **exc.result["failure"],
        }
    return result


class TaskSettlementMixin:
    async def _settle(self, finalization):
        # Execution has stopped; repeated cancellation must not abandon durable cleanup.
        finalizing = asyncio.create_task(finalization)
        cancelled = None
        while not finalizing.done():
            try:
                await asyncio.shield(finalizing)
            except asyncio.CancelledError as signal:
                cancelled = cancelled or signal
        finalizing.result()
        if cancelled is not None:
            raise cancelled

    async def _finish_cancellation(self, starting, task, run, turn):
        if task is None:
            # Recover the committed start before resolving cancellation.
            started = await starting
            if not started:
                return
            task, run, turn = started
        if run["executor_kind"] == "cli" and getattr(self.executor, "can_reconcile", False):
            # The Go runner outlives Python; restart observes the same launch key.
            return
        await self.end_prepared_turn(turn, "interrupted", "TURN_INTERRUPTED")
        current = await self.db.call(
            lambda db: row(db, "SELECT state FROM tasks WHERE id=?", (task["id"],))
        )
        uncertain = (
            await self.db.call(
                lambda db: row(
                    db,
                    "SELECT id FROM tool_calls WHERE turn_id=? AND effect='write' AND state IN ('planned','running','unknown') LIMIT 1",
                    (turn["id"],),
                )
            )
            if turn
            else None
        )
        if uncertain:
            await self.complete(
                task,
                run,
                {
                    "state": "failed",
                    "summary": "TOOL_STOP_UNCONFIRMED",
                    "outcomeKnown": False,
                    "retryable": False,
                },
                "interrupted",
                unknown=True,
            )
        elif current["state"] == "cancelling":
            await self.tasks.report(
                task["owner_id"],
                task["id"],
                run["id"],
                task["revision"],
                {"state": "cancelled", "summary": "Cancelled"},
            )
        else:
            await self.db.call(
                lambda db: db.execute(
                    "UPDATE tasks SET state='interrupted' WHERE id=?", (task["id"],)
                ),
                write=True,
            )

    async def _finish_failure(self, task, run, turn, job, exc):
        if isinstance(exc, ToolPreflightError) and exc.code == "SWARM_COORDINATION_PAUSED":
            await self.end_prepared_turn(turn, "interrupted", exc.code)
            if await self.defer_coordination(task, run, job):
                return
        if (
            isinstance(exc, DomainError)
            and exc.code in NATIVE_ADMISSION_DEFERRED
            and run["executor_kind"] == "cli"
            and await self.defer_session_submission(task, run, job)
        ):
            return
        result = execution_failure(exc)
        await self.end_prepared_turn(turn, "failed", result["summary"])
        if isinstance(exc, ToolPreflightError):
            progress = await self.db.call(lambda db: self.attempt_progress(db, task, run, turn))
            result.update(
                errorCode=exc.code,
                executionStarted=progress["executionStarted"],
                retryable=False,
                progress=progress,
                failedStep={"phase": "preflight", "executionStarted": False},
            )
        pending = (
            await self.db.call(
                lambda db: row(
                    db,
                    "SELECT id FROM tool_calls WHERE turn_id=? AND effect='write' AND state IN ('planned','running','unknown') LIMIT 1",
                    (turn["id"],),
                )
            )
            if turn
            else None
        )
        if pending and not isinstance(exc, DomainError):
            result["summary"] = "TOOL_STOP_UNCONFIRMED"
        unknown = result["summary"] in {
            "WORKSPACE_OUTCOME_UNKNOWN",
            "NATIVE_WORKSPACE_OUTCOME_UNKNOWN",
            "NATIVE_WORKSPACE_RELEASE_UNKNOWN",
            "TOOL_OUTCOME_UNKNOWN",
            "MCP_OUTCOME_UNKNOWN",
        }
        if pending or unknown and not isinstance(exc, NativeWorkspaceRejected):
            result.update(outcomeKnown=False, retryable=False)
            await self.complete(task, run, result, "interrupted", unknown=True)
            return
        await self.tasks.report(task["owner_id"], task["id"], run["id"], task["revision"], result)

    @staticmethod
    def attempt_progress(db, task, run, turn):
        counts = row(
            db,
            "SELECT COALESCE(SUM(x.state='succeeded'),0) AS completed,"
            "COALESCE(SUM(x.state!='succeeded' AND COALESCE(json_extract(json_extract(native_content(m.content_json),'$.text'),'$.executionStarted'),1)!=0),0) AS uncertain "
            "FROM tool_calls x LEFT JOIN messages m ON m.id=x.result_message_id WHERE x.turn_id=?",
            (turn["id"] if turn else None,),
        )
        actions = row(
            db,
            "SELECT COUNT(*) AS total FROM resource_actions WHERE task_id=? AND run_id=?",
            (task["id"], run["id"]),
        )["total"]
        observations = row(
            db,
            "SELECT COUNT(*) AS total FROM resource_observations WHERE task_id=? AND run_id=?",
            (task["id"], run["id"]),
        )["total"]
        sources = rows(
            db,
            "SELECT json_extract(body_json,'$.url') AS url,MAX(captured_ms) AS retrievedMs "
            "FROM resource_observations WHERE task_id=? AND run_id=? "
            "AND length(trim(json_extract(body_json,'$.domText')))>0 "
            "AND (json_extract(body_json,'$.url') LIKE 'http://%' OR json_extract(body_json,'$.url') LIKE 'https://%') "
            "GROUP BY url ORDER BY retrievedMs DESC LIMIT 16",
            (task["id"], run["id"]),
        )
        started = bool(counts["completed"] or actions or observations)
        return {
            "executionStarted": True if started else None if counts["uncertain"] else False,
            "completedToolCount": counts["completed"],
            "resourceActionCount": actions,
            "observationCount": observations,
            "sources": sources,
        }
