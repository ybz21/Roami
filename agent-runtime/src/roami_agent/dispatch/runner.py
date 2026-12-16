"""Task preparation, inherited budgets, verification and recovery."""

import asyncio
import json
import logging

import httpx

from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.dispatch.web_evidence import retrieved_sources
from roami_agent.executors.workspace import NativeWorkspaceRejected
from roami_agent.protocol.errors import (
    NATIVE_ADMISSION_DEFERRED,
    DomainError,
    ToolPreflightError,
    public_error_code,
)
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event as record_event
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_coordination_tasks import assert_dispatch_authorized
from roami_agent.storage.swarm_private_rounds import (
    PRIVATE_VERIFICATION,
    private_round,
    public_completion,
)
from roami_agent.storage.swarm_state_machine import receipt_for_run, record_execution_result

log = logging.getLogger(__name__)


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


class TaskDispatcher:
    def __init__(
        self,
        database,
        tasks,
        executor,
        verifier,
        native_executor,
        wakeup,
        active,
        *,
        verification_timeout=None,
    ):
        self.db, self.tasks, self.executor, self.verifier = database, tasks, executor, verifier
        self.native_executor, self.wakeup, self.active = native_executor, wakeup, active
        self.verification_timeout = verification_timeout
        self.stopping = False
        self.verifying = set()

    async def charge_budget(self, task_id):
        def write(db):
            task = row(db, "SELECT * FROM tasks WHERE id=?", (task_id,))
            current = task
            while current:
                budget = json.loads(current["budget_json"])
                budget["usedSteps"] = budget.get("usedSteps", 0) + 1
                if (budget.get("maxTurns") and budget["usedSteps"] > budget["maxTurns"]) or (
                    budget.get("deadlineMs") and now_ms() >= budget["deadlineMs"]
                ):
                    raise DomainError("TASK_BUDGET_EXCEEDED")
                if current["state"] == "cancelling":
                    raise DomainError("TASK_CANCELLING")
                db.execute(
                    "UPDATE tasks SET budget_json=? WHERE id=?", (encoded(budget), current["id"])
                )
                current = (
                    row(db, "SELECT * FROM tasks WHERE id=?", (current["parent_task_id"],))
                    if current["parent_task_id"]
                    else None
                )

        await self.db.call(write, write=True)

    async def run(self, job):
        def start(db):
            task = row(db, "SELECT * FROM tasks WHERE id=?", (job["aggregate_id"],))
            run = row(
                db,
                "SELECT * FROM task_attempts WHERE id=?",
                (json.loads(job["payload_json"])["runId"],),
            )
            if task["state"] != "queued" or run["state"] != "accepted":
                db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],))
                return None
            from roami_agent.storage.swarm_work_pause import task_paused

            if task_paused(db, task):
                db.execute(
                    "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 1000, job["id"])
                )
                return None
            try:
                assert_dispatch_authorized(db, task, run)
            except ToolPreflightError as exc:
                if exc.code == "SWARM_COORDINATION_PAUSED":
                    db.execute(
                        "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 1000, job["id"])
                    )
                    return None
            db.execute(
                "UPDATE jobs SET state='running',attempts=attempts+1 WHERE id=?", (job["id"],)
            )
            preparing = (
                run["executor_kind"] == "cli" and getattr(self.executor, "can_reconcile", False)
            ) or (
                run["executor_kind"] == "native"
                and getattr(self.native_executor, "requires_workspace", lambda task: False)(task)
            )
            db.execute(
                "UPDATE tasks SET state=?,updated_ms=? WHERE id=?",
                ("preparing" if preparing else "running", now_ms(), task["id"]),
            )
            started_ms = run["started_ms"] or now_ms()
            db.execute(
                "UPDATE task_attempts SET state=?,started_ms=? WHERE id=?",
                ("starting" if preparing else "running", started_ms, run["id"]),
            )
            run = dict(run, started_ms=started_ms)
            turn = None
            if run["executor_kind"] == "native":
                b = row(db, "SELECT * FROM branches WHERE id=?", (run["native_branch_id"],))
                tid = identity()
                db.execute(
                    "INSERT INTO turns(id,conversation_id,branch_id,trigger_kind,state,created_ms) VALUES(?,?,?,'user','running',?)",
                    (tid, b["conversation_id"], b["id"], now_ms()),
                )
                db.execute(
                    "UPDATE messages SET turn_id=? WHERE branch_id=? AND turn_id IS NULL",
                    (tid, b["id"]),
                )
                turn = dict(
                    row(db, "SELECT * FROM turns WHERE id=?", (tid,)), owner_id=task["owner_id"]
                )
            if not json.loads(job["payload_json"]).get("waitingForSession"):
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.preparing" if preparing else "task.started",
                    {
                        "taskId": task["id"],
                        "runId": run["id"],
                        "nativeTurnId": turn["id"] if turn else None,
                    },
                    task_id=task["id"],
                    turn_id=turn["id"] if turn else None,
                )
            return task, run, turn

        starting = asyncio.create_task(self.db.call(start, write=True))
        task = run = turn = None
        try:
            started = await asyncio.shield(starting)
            if not started:
                return
            task, run, turn = started
            forgotten = await self.db.call(
                lambda db: row(
                    db,
                    "SELECT 1 FROM context_omissions WHERE owner_id=? AND message_id=?",
                    (task["owner_id"], task["origin_message_id"]),
                )
            )
            if forgotten:
                if turn:
                    await self.db.call(
                        lambda db: db.execute(
                            "UPDATE turns SET state='failed',finished_ms=? WHERE id=?",
                            (now_ms(), turn["id"]),
                        ),
                        write=True,
                    )
                raise DomainError("TASK_SOURCE_FORGOTTEN")
            from roami_agent.storage.swarm_repository import dependency_ready

            admitted = await self.db.call(
                lambda db: all(
                    dependency_ready(db, dep)
                    for dep in rows(
                        db,
                        "SELECT d.* FROM swarm_dependencies d JOIN swarm_work_items w ON w.id=d.work_id WHERE w.task_id=?",
                        (task["id"],),
                    )
                )
            )
            if not admitted:
                raise DomainError("SWARM_DEPENDENCY_NOT_VERIFIED")
            await self.db.call(lambda db: assert_dispatch_authorized(db, task, run))
            if turn:
                result = await self.native_executor.run(task, run, turn=turn)
            elif self.executor:
                if not json.loads(job["payload_json"]).get("waitingForSession"):
                    await self.charge_budget(task["id"])
                result = await self.executor.run(task, run)
                if result is None:  # External TUI is alive; report arrives via the CLI callback.
                    return
            else:
                raise DomainError("EXTERNAL_EXECUTOR_NOT_CONFIGURED")
        except asyncio.CancelledError:
            if not self.stopping:
                await self._settle(self._finish_cancellation(starting, task, run, turn))
            raise
        except (DomainError, OSError, ValueError, httpx.HTTPError, TimeoutError) as exc:
            if task is None:
                raise
            await self._settle(self._finish_failure(task, run, turn, job, exc))
            return
        await self.tasks.report(task["owner_id"], task["id"], run["id"], task["revision"], result)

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

    async def defer_coordination(self, task, run, job):
        def write(db):
            current = row(db, "SELECT state,revision FROM tasks WHERE id=?", (task["id"],))
            if current["revision"] != run["task_revision"] or current["state"] not in {
                "preparing",
                "running",
            }:
                return False
            db.execute("UPDATE tasks SET state='queued' WHERE id=?", (task["id"],))
            db.execute(
                "UPDATE task_attempts SET state='accepted' WHERE id=? AND result_json IS NULL",
                (run["id"],),
            )
            db.execute(
                "UPDATE jobs SET state='queued',available_ms=? WHERE id=?",
                (now_ms() + 1000, job["id"]),
            )
            return True

        return await self.db.call(write, write=True)

    async def defer_session_submission(self, task, run, job):
        def write(db):
            current = row(db, "SELECT * FROM tasks WHERE id=?", (task["id"],))
            if current["revision"] != run["task_revision"] or current["state"] not in {
                "preparing",
                "running",
            }:
                return False
            pending = row(db, "SELECT * FROM jobs WHERE id=?", (job["id"],))
            payload = json.loads(pending["payload_json"])
            first = not payload.get("waitingForSession")
            payload["waitingForSession"] = True
            delay = min(30_000, 1000 * 2 ** min(pending["attempts"] - 1, 5))
            db.execute(
                "UPDATE jobs SET state='queued',payload_json=?,available_ms=? WHERE id=?",
                (encoded(payload), now_ms() + delay, job["id"]),
            )
            db.execute("UPDATE tasks SET state='queued' WHERE id=?", (task["id"],))
            db.execute(
                "UPDATE task_attempts SET state='accepted' WHERE id=? AND result_json IS NULL",
                (run["id"],),
            )
            if first:
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.activity",
                    {"taskId": task["id"], "runId": run["id"]},
                    task_id=task["id"],
                )
            return True

        return await self.db.call(write, write=True)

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

    async def end_prepared_turn(self, turn, state, code):
        if turn is None:
            return

        def write(db):
            changed = db.execute(
                "UPDATE turns SET state=?,finished_ms=? WHERE id=? AND state='running'",
                (state, now_ms(), turn["id"]),
            )
            if changed.rowcount:
                event(
                    db,
                    turn["conversation_id"],
                    "turn." + state,
                    {"turnId": turn["id"], "error": code},
                    turn_id=turn["id"],
                )

        await self.db.call(write, write=True)

    async def verify(self, job):
        task = await self.db.call(
            lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (job["aggregate_id"],))
        )
        run = await self.db.call(
            lambda db: row(
                db,
                "SELECT * FROM task_attempts WHERE id=?",
                (json.loads(job["payload_json"])["runId"],),
            )
        )
        if (
            not task
            or not run
            or task["revision"] != run["task_revision"]
            or task["state"] not in {"verifying", "cancelling"}
        ):
            await self.db.call(
                lambda db: db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],)),
                write=True,
            )
            return
        children = await self.db.call(
            lambda db: rows(
                db,
                "SELECT * FROM tasks WHERE parent_task_id=? AND COALESCE(json_extract(intent_json,'$.parentTaskRevision'),1)=?",
                (task["id"], task["revision"]),
            )
        )
        if any(
            c["state"] not in {"succeeded", "failed", "cancelled", "interrupted"} for c in children
        ):
            await self.db.call(
                lambda db: db.execute(
                    "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 100, job["id"])
                ),
                write=True,
            )
            return
        result = json.loads(run["result_json"])
        if children:
            result["children"] = [
                {
                    "taskId": c["id"],
                    "state": c["state"],
                    "goal": json.loads(c["intent_json"])["goal"],
                    "result": await self.db.call(
                        lambda db, c=c: row(
                            db,
                            "SELECT result_json FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
                            (c["id"],),
                        )
                    ),
                }
                for c in children
            ]
            if (
                task["state"] != "cancelling"
                and result["state"] != "cancelled"
                and any(c["state"] != "succeeded" for c in children)
            ):
                result["state"] = "failed"
        verified = False
        uncertain_result = (
            result.get("outcomeKnown") is False or result.get("inputStopped") is False
        )
        if (
            result["state"] == "succeeded"
            and task["state"] != "cancelling"
            and not uncertain_result
        ):
            if self.verifier:
                self.verifying.add(task["id"])
                try:
                    verified = await asyncio.wait_for(
                        self.verifier(task, result), self.verification_timeout
                    )
                except asyncio.CancelledError:
                    if self.stopping:
                        raise
                    current = await self.db.call(
                        lambda db: row(db, "SELECT state FROM tasks WHERE id=?", (task["id"],))
                    )
                    if current["state"] != "cancelling":
                        raise
                    await self.complete(task, run, result, "cancelled", job_id=job["id"])
                    return
                except Exception as exc:  # noqa: BLE001 — injected verifier boundary
                    # Verifier diagnostics may contain provider credentials or private evidence.
                    log.warning("Task verifier unavailable: %s", type(exc).__name__)
                    result = {
                        **result,
                        "verification": {
                            "state": "unavailable",
                            "errorCode": "VERIFICATION_TIMEOUT"
                            if isinstance(exc, TimeoutError)
                            else "VERIFICATION_FAILED",
                        },
                    }
                finally:
                    self.verifying.discard(task["id"])
            elif (
                run["executor_kind"] == "native"
                and json.loads(task["intent_json"])["target"].get("resourceOnly") is True
            ):
                sources = await self.db.call(
                    lambda db: retrieved_sources(db, task, run, result.get("summary", ""))
                )
                verified = bool(sources) and await self.native_result_verified(task, run, result)
                result["verification"] = {
                    "kind": "browser_retrieval",
                    "state": "retrieved" if sources else "missing",
                    "sources": sources,
                }
                if not sources:
                    result = {
                        **result,
                        "state": "failed",
                        "errorCode": "WEB_RETRIEVAL_EVIDENCE_MISSING",
                    }
            else:
                verified = await self.native_result_verified(task, run, result)
        from roami_agent.storage.swarm_evidence import validate_evidence

        declared = await validate_evidence(self.db, task, run)
        if declared and result["state"] == "succeeded":
            result["verification"] = declared
            verified = False
        state = (
            "interrupted"
            if uncertain_result
            else result["state"]
            if result["state"] != "succeeded"
            else "succeeded"
            if verified
            else "waiting_user"
        )
        await self.complete(task, run, result, state, job_id=job["id"])

    async def native_result_verified(self, task, run, result):
        # Native read-only answers can finish; writes require explicit acceptance.
        continuation = json.loads(task["intent_json"]).get("continuation", {})
        verified_through = continuation.get("verifiedThroughRevision", 0)
        retrieval = json.loads(task["intent_json"]).get("target", {}).get("resourceOnly") is True

        def written(db):
            return row(
                db,
                "SELECT x.id FROM tool_calls x JOIN turns t ON t.id=x.turn_id "
                "WHERE t.branch_id=? AND x.effect='write' AND x.tool_name!='delegate' "
                "AND (?=0 OR (x.tool_name!='browser_open' AND (x.tool_name!='browser_act' "
                "OR COALESCE(json_extract(x.arguments_json,'$.kind'),'')!='goto'))) "
                "AND (?=0 OR EXISTS(SELECT 1 FROM events e JOIN task_attempts a "
                "ON a.id=json_extract(e.payload_json,'$.runId') "
                "WHERE e.turn_id=x.turn_id AND e.kind IN ('task.started','task.preparing') "
                "AND a.task_id=? AND a.task_revision>?)) LIMIT 1",
                (
                    run["native_branch_id"],
                    retrieval,
                    verified_through,
                    task["id"],
                    verified_through,
                ),
            )

        writes = await self.db.call(written)
        return (
            run["executor_kind"] == "native"
            and not continuation.get("requiresAcceptance", False)
            and not writes
            and bool(result.get("summary", "").strip())
        )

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

    async def confirm(
        self,
        owner,
        task_id,
        accepted,
        *,
        revision=None,
        run_id=None,
        evidence=None,
        prepare_confirmation=None,
    ):
        task = await self.db.call(
            lambda db: row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
        )
        if not task:
            raise DomainError("TASK_NOT_FOUND", 404)
        if revision is not None and task["revision"] != revision:
            raise DomainError("TASK_REVISION_CHANGED", 409)
        run = await self.db.call(
            lambda db: row(
                db,
                "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
                (task_id, task["revision"]),
            )
        )
        if run_id is not None and (not run or run["id"] != run_id):
            raise DomainError("TASK_RESULT_SUPERSEDED", 409)
        if (
            accepted
            and task["state"] in {"preparing", "running"}
            and run
            and run["state"] == "unknown"
            and run["executor_kind"] == "cli"
            and revision is not None
            and run_id is not None
            and getattr(self.executor, "can_reconcile", False)
        ):
            from roami_agent.dispatch.task_confirmation import reconcile_confirmation

            await reconcile_confirmation(self, owner, task, run)
            settled = await self.db.call(
                lambda db: row(
                    db,
                    "SELECT t.state FROM tasks t JOIN task_attempts a ON a.task_id=t.id "
                    "WHERE t.id=? AND t.revision=? AND a.id=? AND a.attempt_no="
                    "(SELECT MAX(attempt_no) FROM task_attempts WHERE task_id=t.id)",
                    (task_id, revision, run_id),
                )
            )
            if settled and settled["state"] == "succeeded":
                return {"taskId": task_id, "state": "succeeded"}
            return await self.confirm(
                owner, task_id, accepted, revision=revision, run_id=run_id, evidence=evidence
            )
        if task["state"] != "waiting_user":
            raise DomainError("TASK_NOT_WAITING_VERIFICATION", 409)
        result = json.loads(run["result_json"])
        if accepted:
            from roami_agent.storage.swarm_evidence import validate_evidence

            declared = await validate_evidence(self.db, task, run, acceptance=evidence)
            if declared:
                if declared["missing"] or declared["externalAction"] == "unconfirmed":
                    raise DomainError("SWARM_DELIVERABLE_EVIDENCE_REQUIRED", 409)
                result["verification"] = {**declared, "state": "accepted", "actor": owner}
        await self.complete(
            task,
            run,
            result,
            "succeeded" if accepted else "failed",
            confirmation=True,
            prepare_confirmation=prepare_confirmation,
        )
        self.wakeup.set()
        return {"taskId": task_id, "state": "succeeded" if accepted else "failed"}

    async def cancel(self):
        cancelling = await self.db.call(
            lambda db: rows(db, "SELECT * FROM tasks WHERE state='cancelling'")
        )
        for task in cancelling:
            active_jobs = [
                a
                for a in self.active.values()
                if a["task"] == task["id"]
                and (a.get("kind") != "task.verify" or task["id"] in self.verifying)
            ]
            active = next(iter(active_jobs), None)
            if (
                active
                and active.get("kind", "task.run") == "task.run"
                and getattr(self.executor, "can_reconcile", False)
            ):
                attempt = await self.db.call(
                    lambda db, task=task: row(
                        db,
                        "SELECT executor_kind FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
                        (task["id"],),
                    )
                )
                if attempt and attempt["executor_kind"] == "cli":
                    continue
            if active:
                for item in active_jobs:
                    if not item["handle"].cancelling():
                        item["handle"].cancel()
            else:
                run = await self.db.call(
                    lambda db, task=task: row(
                        db,
                        "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
                        (task["id"], task["revision"]),
                    )
                )
                if run["state"] == "accepted":
                    await self.tasks.report(
                        task["owner_id"],
                        task["id"],
                        run["id"],
                        task["revision"],
                        {
                            "state": "cancelled",
                            "summary": "Cancelled before start",
                            "executionStarted": False,
                        },
                    )
                elif (
                    run["executor_kind"] == "cli"
                    and self.executor
                    and not getattr(self.executor, "can_reconcile", False)
                ):
                    await self.executor.cancel(task, run)

    async def recover(self):
        def write(db):
            for attempt in rows(
                db,
                "SELECT t.id AS task_id,a.id AS run_id FROM tasks t JOIN task_attempts a "
                "ON a.id=(SELECT latest.id FROM task_attempts latest WHERE latest.task_id=t.id "
                "AND latest.task_revision=t.revision ORDER BY latest.attempt_no DESC LIMIT 1) "
                "WHERE t.state IN ('verifying','cancelling') AND a.result_json IS NOT NULL",
            ):
                job = row(
                    db,
                    "SELECT id,state FROM jobs WHERE kind='task.verify' AND aggregate_id=? "
                    "AND json_extract(payload_json,'$.runId')=? ORDER BY rowid DESC LIMIT 1",
                    (attempt["task_id"], attempt["run_id"]),
                )
                if not job:
                    db.execute(
                        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                        "VALUES(?,'task.verify',?,?,?,'queued',?)",
                        (
                            identity(),
                            attempt["task_id"],
                            "verify:" + attempt["run_id"],
                            encoded({"runId": attempt["run_id"]}),
                            now_ms(),
                        ),
                    )
                elif job["state"] != "queued":
                    db.execute(
                        "UPDATE jobs SET state='queued',available_ms=? WHERE id=?",
                        (now_ms(), job["id"]),
                    )
            for task in rows(db, "SELECT * FROM tasks WHERE state='cancelling'"):
                run = row(
                    db,
                    "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? "
                    "ORDER BY attempt_no DESC LIMIT 1",
                    (task["id"], task["revision"]),
                )
                if (
                    not run
                    or run["executor_kind"] != "cli"
                    or not getattr(self.executor, "can_reconcile", False)
                ):
                    continue
                # The native runner survives; discard only its interrupted Python admission job.
                db.execute(
                    "UPDATE jobs SET state='done' WHERE kind='task.run' AND aggregate_id=? "
                    "AND json_extract(payload_json,'$.runId')=? AND state IN ('queued','running')",
                    (task["id"], run["id"]),
                )
            for task in rows(
                db,
                "SELECT * FROM tasks WHERE state IN ('preparing','running') OR "
                "(state='cancelling' AND EXISTS(SELECT 1 FROM task_attempts a WHERE a.task_id=tasks.id "
                "AND a.task_revision=tasks.revision AND a.state IN ('starting','running','unknown') "
                "AND a.result_json IS NULL))",
            ):
                submission = row(
                    db,
                    "SELECT j.id,a.id AS run_id FROM jobs j JOIN task_attempts a "
                    "ON a.id=json_extract(j.payload_json,'$.runId') "
                    "WHERE j.kind='task.run' AND j.aggregate_id=? "
                    "AND j.state IN ('queued','running') "
                    "AND json_extract(j.payload_json,'$.waitingForSession')=1 "
                    "AND a.executor_kind='cli' AND a.task_revision=? AND a.result_json IS NULL",
                    (task["id"], task["revision"]),
                )
                if submission and task["state"] != "cancelling":
                    # The same Go launch key reconciles an admission interrupted by restart.
                    db.execute("UPDATE tasks SET state='queued' WHERE id=?", (task["id"],))
                    db.execute(
                        "UPDATE task_attempts SET state='accepted' WHERE id=?",
                        (submission["run_id"],),
                    )
                    db.execute("UPDATE jobs SET state='queued' WHERE id=?", (submission["id"],))
                    continue
                external = row(
                    db,
                    "SELECT id FROM task_attempts WHERE task_id=? AND task_revision=? AND executor_kind='cli' AND result_json IS NULL",
                    (task["id"], task["revision"]),
                )
                if external and getattr(self.executor, "can_reconcile", False):
                    db.execute(
                        "UPDATE task_attempts SET state='unknown' WHERE id=?", (external["id"],)
                    )
                    db.execute(
                        "UPDATE jobs SET state='done' WHERE kind='task.run' AND aggregate_id=? "
                        "AND json_extract(payload_json,'$.runId')=? AND state IN ('queued','running')",
                        (task["id"], external["id"]),
                    )
                    continue
                db.execute(
                    "UPDATE task_attempts SET state='unknown' WHERE task_id=? AND task_revision=? "
                    "AND state IN ('starting','running')",
                    (task["id"], task["revision"]),
                )
                db.execute("UPDATE tasks SET state='interrupted' WHERE id=?", (task["id"],))
                db.execute(
                    "UPDATE jobs SET state='done' WHERE kind='task.run' AND aggregate_id=? "
                    "AND state IN ('queued','running')",
                    (task["id"],),
                )
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.interrupted",
                    {"taskId": task["id"], "reason": "runtime_restart"},
                    task_id=task["id"],
                )

            db.execute(
                "UPDATE jobs SET state='done' WHERE kind='task.run' AND state='running' "
                "AND EXISTS(SELECT 1 FROM tasks WHERE id=jobs.aggregate_id "
                "AND state IN ('verifying','waiting_user','succeeded','failed','cancelled','interrupted'))"
            )

        await self.db.call(write, write=True)
