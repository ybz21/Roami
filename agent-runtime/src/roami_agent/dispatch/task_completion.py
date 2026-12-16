"""Durable task completion transitions, receipt attachment, and completion routing."""

import json

from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event as record_event
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_private_rounds import (
    PRIVATE_VERIFICATION,
    private_round,
    public_completion,
)
from roami_agent.storage.swarm_state_machine import receipt_for_run, record_execution_result


class TaskCompletionMixin:
    async def complete(
        self,
        task,
        run,
        result,
        state,
        *,
        job_id=None,
        unknown=False,
        confirmation=False,
        prepare_confirmation=None,
    ):
        drained = [False]

        def write(db, result=result, state=state):
            current = row(db, "SELECT * FROM tasks WHERE id=?", (task["id"],))
            if confirmation:
                latest = row(
                    db,
                    "SELECT id FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
                    (task["id"], run["task_revision"]),
                )
                if (
                    not current
                    or current["revision"] != run["task_revision"]
                    or current["state"] != "waiting_user"
                    or not latest
                    or latest["id"] != run["id"]
                    or row(
                        db,
                        "SELECT id FROM jobs WHERE kind='task.steer' AND aggregate_id=? AND state='queued'",
                        (task["id"],),
                    )
                ):
                    raise DomainError("TASK_RESULT_SUPERSEDED", 409)
            if current["revision"] != run["task_revision"] or current["state"] in {
                "cancelled",
                "interrupted",
            }:
                if job_id:
                    db.execute("UPDATE jobs SET state='done' WHERE id=?", (job_id,))
                return
            if unknown:
                attempt = row(db, "SELECT result_json FROM task_attempts WHERE id=?", (run["id"],))
                if (
                    current["state"] not in {"preparing", "running", "cancelling"}
                    or attempt["result_json"] is not None
                ):
                    return
                db.execute(
                    "UPDATE task_attempts SET state='unknown',result_json=? WHERE id=? AND task_revision=?",
                    (encoded(result), run["id"], run["task_revision"]),
                )
                record_execution_result(db, task["id"], run["id"])
            elif current["state"] == "cancelling":
                proven_yield_stop = (
                    result.get("inputStopped") is True and result.get("outcomeKnown") is True
                )
                from roami_agent.storage.swarm_member_yield import (
                    current_yield_request,
                    yield_stop_request,
                )

                yielding = yield_stop_request(db, current, run)
                if yielding and not proven_yield_stop:
                    # Keep directory admission reserved until the original input is proven stopped.
                    db.execute("UPDATE task_attempts SET state='unknown' WHERE id=?", (run["id"],))
                    if job_id:
                        db.execute("UPDATE jobs SET state='done' WHERE id=?", (job_id,))
                    return
                children = rows(
                    db,
                    "SELECT state FROM tasks WHERE parent_task_id=? AND COALESCE(json_extract(intent_json,'$.parentTaskRevision'),1)=?",
                    (task["id"], task["revision"]),
                )
                if any(
                    c["state"] not in {"succeeded", "failed", "cancelled", "interrupted"}
                    for c in children
                ):
                    if job_id:
                        db.execute(
                            "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 100, job_id)
                        )
                    return
                uncertain = (
                    any(c["state"] == "interrupted" for c in children)
                    or result.get("outcomeKnown") is False
                    or result.get("inputStopped") is False
                )
                if yielding and uncertain:
                    if job_id:
                        db.execute(
                            "UPDATE jobs SET state='queued',available_ms=? WHERE id=?",
                            (now_ms() + 1000, job_id),
                        )
                    return
                state = "interrupted" if uncertain else "cancelled"
                result = {
                    **result,
                    "cancellationRequested": True,
                    "inputStopped": not uncertain,
                }
                if uncertain:
                    result.update(outcomeKnown=False, retryable=False)
                else:
                    if proven_yield_stop and (
                        current_yield := current_yield_request(db, current, run)
                    ):
                        state = "interrupted"
                        result.update(yieldedToMain=current_yield)
            if state == "succeeded":
                from roami_agent.storage.swarm_repository import task_dependencies_ready

                if not task_dependencies_ready(db, current):
                    if confirmation:
                        raise DomainError("SWARM_DEPENDENCY_NOT_VERIFIED", 409)
                    state = "waiting_user"
            completion = {
                "taskId": task["id"],
                "taskRevision": run["task_revision"],
                "runId": run["id"],
                "state": state,
                "result": result,
            }
            execution_receipt = receipt_for_run(
                db,
                task["id"],
                run["id"],
                expected_result_json=run.get("result_json"),
                reconcile=True,
            )
            if execution_receipt:
                completion["executionReceipt"] = execution_receipt
            db.execute(
                "UPDATE tasks SET state=?,updated_ms=? WHERE id=?", (state, now_ms(), task["id"])
            )
            key = "task.completion:" + run["id"] + ":" + state
            if private_round(db, task["id"], run["task_revision"]):
                if isinstance(result.get("verification"), dict):
                    record_event(
                        db,
                        task["origin_conversation_id"],
                        PRIVATE_VERIFICATION,
                        {
                            "taskId": task["id"],
                            "taskRevision": run["task_revision"],
                            "runId": run["id"],
                            "verification": result["verification"],
                        },
                        task_id=task["id"],
                        key=key + ":verification",
                    )
                record_event(
                    db,
                    task["origin_conversation_id"],
                    "task." + state,
                    public_completion(completion),
                    task_id=task["id"],
                    key=key,
                )
            elif task["parent_task_id"]:
                event(
                    db,
                    task["origin_conversation_id"],
                    "task." + state,
                    completion,
                    task_id=task["id"],
                )
            # Acceptance records the user's decision without repeating the result in Main.
            # Standalone native sessions have no parent Main conversation to notify.
            elif (
                (confirmation and state == "succeeded")
                or json.loads(task["intent_json"]).get("standalone")
                or row(
                    db,
                    "SELECT id FROM jobs WHERE kind='task.steer' AND aggregate_id=? AND state='queued'",
                    (task["id"],),
                )
            ):
                event(
                    db,
                    task["origin_conversation_id"],
                    "task." + state,
                    completion,
                    task_id=task["id"],
                    key=key,
                )
            else:
                from roami_agent.dispatch.swarm_completion_bridge import route

                if not route(db, current, run, completion, key) and not row(
                    db, "SELECT id FROM jobs WHERE dedupe_key=?", (key,)
                ):
                    tid = identity()
                    db.execute(
                        "INSERT INTO turns(id,conversation_id,branch_id,trigger_kind,state,created_ms) VALUES(?,?,?,'completion','queued',?)",
                        (
                            tid,
                            task["origin_conversation_id"],
                            task["origin_branch_id"],
                            now_ms(),
                        ),
                    )
                    db.execute(
                        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) VALUES(?,'turn.run',?,?,?,'queued',?)",
                        (identity(), tid, key, encoded({"completion": completion}), now_ms()),
                    )
                    event(
                        db,
                        task["origin_conversation_id"],
                        "task." + state,
                        completion,
                        task_id=task["id"],
                    )
            if state in {"succeeded", "waiting_user"}:
                from roami_agent.dispatch.swarm_completion_bridge import drain_member_inbox

                if drain_member_inbox(db, task["id"]):
                    drained[0] = True
            if job_id:
                db.execute("UPDATE jobs SET state='done' WHERE id=?", (job_id,))

        def commit(db):
            record = prepare_confirmation(db) if prepare_confirmation else None
            write(db)
            if record:
                record(db)

        await self.db.call(commit if prepare_confirmation else write, write=True)
        if drained[0] and self.wakeup is not None:
            self.wakeup.set()
