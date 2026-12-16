"""Revision-bound executor result reporting, reconciliation, and completion routing."""

import json

from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.dispatch.task_cancellation import TERMINAL
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row
from roami_agent.storage.swarm_members import managed_team_task
from roami_agent.storage.swarm_state_machine import receipt_for_run, record_execution_result


class TaskReportingMixin:
    async def report(self, owner, task_id, run_id, revision, result, *, authenticated_host=True):
        if result.get("state") not in {"succeeded", "failed", "cancelled"}:
            raise DomainError("INVALID_TASK_RESULT")
        unconfirmed = result.get("outcomeKnown") is False or result.get("inputStopped") is False

        def write(db):
            task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
            run = row(
                db,
                "SELECT * FROM task_attempts WHERE id=? AND task_id=? AND task_revision=?",
                (run_id, task_id, revision),
            )
            if not task or not run:
                raise DomainError("TASK_RUN_NOT_FOUND", 404)
            if not authenticated_host and managed_team_task(db, task_id):
                raise DomainError("SWARM_HOST_CREDENTIAL_REQUIRED", 403)
            from roami_agent.storage.swarm_member_yield import yield_stop_request

            yielding = (
                task["state"] == "cancelling"
                and run["executor_kind"] == "cli"
                and yield_stop_request(db, task, run) is not None
            )
            stop_unconfirmed = unconfirmed or (
                yielding
                and (
                    result.get("inputStopped") is not True or result.get("outcomeKnown") is not True
                )
            )
            if run["result_json"]:
                previous = json.loads(run["result_json"])
                if previous == result:
                    record_execution_result(db, task_id, run_id)
                    return task, False
                if (
                    run["state"] != "unknown"
                    or not (
                        previous.get("outcomeKnown") is False
                        or previous.get("inputStopped") is False
                        or yielding
                        and (
                            previous.get("inputStopped") is not True
                            or previous.get("outcomeKnown") is not True
                        )
                    )
                    or stop_unconfirmed
                ):
                    raise DomainError("TASK_RESULT_CONFLICT", 409)
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.execution_reconciled",
                    {
                        "taskId": task_id,
                        "runId": run_id,
                        "result": result,
                        "previousResult": previous,
                    },
                    task_id=task_id,
                    key="execution-reconciled:" + run_id,
                )
            db.execute(
                "UPDATE task_attempts SET state=?,result_json=?,finished_ms=? WHERE id=?",
                (
                    "unknown" if stop_unconfirmed else result["state"],
                    encoded(result),
                    now_ms(),
                    run_id,
                ),
            )
            execution_receipt = record_execution_result(db, task_id, run_id)
            result_suffix = ":" + str(execution_receipt["receiptId"]) if run["result_json"] else ""
            # A late old revision is evidence, never authority over the current task.
            if task["revision"] == revision and task["state"] not in TERMINAL:
                state = "cancelling" if task["state"] == "cancelling" else "verifying"
                db.execute(
                    "UPDATE tasks SET state=?,updated_ms=? WHERE id=?", (state, now_ms(), task_id)
                )
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.result",
                    {"taskId": task_id, "runId": run_id, "state": state},
                    key="result:" + run_id + result_suffix,
                    task_id=task_id,
                )
                db.execute(
                    "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                    "VALUES(?,'task.verify',?,?,?,'queued',?)",
                    (
                        identity(),
                        task_id,
                        "verify:" + run_id + result_suffix,
                        encoded({"runId": run_id}),
                        now_ms(),
                    ),
                )
            current = row(db, "SELECT * FROM tasks WHERE id=?", (task_id,))
            if current["state"] in {
                "interrupted",
                "failed",
                "cancelled",
                "waiting_user",
                "succeeded",
            }:
                from roami_agent.dispatch.swarm_completion_bridge import (
                    drain_member_inbox,
                    route,
                )

                receipt = receipt_for_run(db, task_id, run_id)
                if receipt:
                    route(
                        db,
                        current,
                        run,
                        {
                            "taskId": task_id,
                            "taskRevision": revision,
                            "runId": run_id,
                            "state": current["state"],
                            "result": result,
                            "executionReceipt": receipt,
                        },
                        "task.completion:" + run_id + ":" + current["state"],
                    )
                if current["state"] in {"succeeded", "waiting_user"}:
                    drain_member_inbox(db, task_id)
            return current, True

        result_task, changed = await self.db.call(write, write=True)
        if changed and self.wakeup is not None:
            self.wakeup.set()
        if self.deliverables:
            await self.get(owner, task_id)
        return result_task
