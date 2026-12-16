"Thin local CLI adapter; Go owns sessions, process supervision and launch receipts."

import asyncio
import json
import logging
import math
from pathlib import Path
from time import monotonic

from roami_agent.context.execution_brief import (
    execution_guide,
    managed_handoff,
    managed_setup,
    swarm_handoff,
)
from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.executors.professional_brief import professional_brief
from roami_agent.executors.project import provision_project
from roami_agent.executors.task_directory import automatic_task_directory, prepare_task_directory
from roami_agent.protocol.errors import (
    NATIVE_ADMISSION_DEFERRED,
    DomainError,
    ToolPreflightError,
    public_error_code,
)
from roami_agent.protocol.executor_kind import is_cli_executor
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.providers.native_revival import (
    MISSING,
    REBUILD_SESSION_TITLE,
    RESTORE_SESSION_TITLE,
    TURN_BINDING_REJECTIONS,
)
from roami_agent.storage.database import row, rows
from roami_agent.storage.native_interaction import retain_native_interaction
from roami_agent.storage.native_tool_observations import (
    retain_tool_activity,
    retain_tool_diagnostic,
)
from roami_agent.storage.swarm_coordination_tasks import prepared_authority
from roami_agent.storage.task_instruction import current_instruction
from roami_agent.storage.task_reports import retain_reported_progress
from roami_agent.tools.process import execute

log = logging.getLogger(__name__)

SESSION_REJECTIONS = {
    "MCODE_DRAFT_PENDING",
    "ROLLOVER_SOURCE_CHANGED",
    "ROLLOVER_TRANSCRIPT_UNAVAILABLE",
    "ROLLOVER_STOP_UNCONFIRMED",
    "SESSION_PROVIDER_BINDING_CHANGED",
    "SESSION_BINDING_UNAVAILABLE",
    "SESSION_LIFECYCLE_UNAVAILABLE",
    "SESSION_DIRECTORY_CHANGED",
    "SESSION_TARGET_AMBIGUOUS",
    "SESSION_TARGET_NOT_FOUND",
    "SESSION_PANE_AMBIGUOUS",
    "SESSION_PROCESS_OBSERVATION_UNAVAILABLE",
    "INVALID_SESSION_EXECUTION_SPEC",
    "SESSION_RECOVERY_BINDING_CONFLICT",
    "SESSION_RECOVERY_SOURCE_CHANGED",
    "SESSION_RECOVERY_EXPLICITLY_CLOSED",
    "SESSION_RECOVERY_OUTCOME_UNRESOLVED",
    "SESSION_RECOVERY_STOP_UNCONFIRMED",
    "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE",
    "SESSION_RECOVERY_WORKSPACE_CHANGED",
    "SESSION_RECOVERY_ALREADY_CLAIMED",
    "SESSION_RECOVERY_TARGET_OBSERVATION_FAILED",
    "SESSION_RECOVERY_HOOKS_UNAVAILABLE",
    "SESSION_RECOVERY_UNCONFIRMED",
    "SESSION_RECOVERY_UNAVAILABLE",
    "SESSION_RECOVERY_CLASSIFIER_REQUIRED",
    "SESSION_RECOVERY_GATEWAY_PROFILE_REQUIRED",
    "SESSION_RECOVERY_GATEWAY_UNAVAILABLE",
    "SESSION_RECOVERY_MODEL_NOT_AVAILABLE",
    "SESSION_MODEL_SELECTION_PENDING",
    "TASK_SESSION_CLOSED",
    "TASK_SESSION_CLOSING",
} | NATIVE_ADMISSION_DEFERRED


def observation_code(exc):
    if isinstance(exc, DomainError) and (code := public_error_code(exc.code)):
        return code
    return (
        "CODING_EXECUTOR_TIMEOUT"
        if isinstance(exc, TimeoutError)
        else "CODING_EXECUTOR_OBSERVATION_FAILED"
    )


class ObservationChanged(Exception):
    """A read-only observation found a change to commit."""


class CodingExecutor:
    can_reconcile = True

    def __init__(self, database, settings, *, persistent=True):
        self.db, self.settings = database, settings
        self.persistent = persistent
        self.artifacts = None
        self.capabilities = None
        self.catalog = None
        self.project_workspace = None
        self.check_reserved_provider = None
        self._reconciliation_retries = {}
        self._reconciliation_budget = 0
        self._last_polled = {}
        self._interrupted_retries = {}

    async def reconcile_observation(self, task, run, receipt):
        if (
            receipt.get("result") is not None
            or receipt.get("state") not in {"unknown", "cancelling"}
            or not is_cli_executor(json.loads(task["intent_json"]).get("executor"))
        ):
            self._reconciliation_retries.pop(run["id"], None)
            return receipt
        due, delay = self._reconciliation_retries.get(run["id"], (0, 0))
        if monotonic() < due or self._reconciliation_budget <= 0:
            return receipt

        def bound_run(db):
            return row(
                db,
                "SELECT a.id FROM task_attempts a JOIN tasks t ON t.id=a.task_id "
                "WHERE a.id=? AND t.revision=a.task_revision "
                "AND a.attempt_no=(SELECT MAX(attempt_no) FROM task_attempts WHERE task_id=t.id) "
                "AND t.state IN ('preparing','running','cancelling','interrupted') "
                "AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.kind='task.run' "
                "AND j.aggregate_id=t.id AND j.state IN ('queued','running'))",
                (run["id"],),
            )

        if not await self.db.call(bound_run):
            self._reconciliation_retries.pop(run["id"], None)
            return receipt
        if self._reconciliation_budget <= 0:
            return receipt
        self._reconciliation_budget -= 1
        delay = min(delay * 2, 60) if delay else 5
        self._reconciliation_retries[run["id"]] = (monotonic() + delay, delay)
        try:
            checked = await self.command("reconcile-session", "--key", run["launch_id"])
            result = self.result(checked)
            if result and result.get("inputStopped") is True and result.get("outcomeKnown") is True:
                if not await self.db.call(bound_run):
                    self._reconciliation_retries.pop(run["id"], None)
                    return receipt
                await self.record(task, run, checked)
                self._reconciliation_retries.pop(run["id"], None)
                return checked
        except (DomainError, OSError, TimeoutError):
            # Keep the status observation's reason; a failed check is not new execution evidence.
            pass
        finally:
            if run["id"] in self._reconciliation_retries:
                self._reconciliation_retries[run["id"]] = (monotonic() + delay, delay)
        return receipt

    async def command(self, sub, *args, spec=None):
        timeouts = {"launch": self.settings.launch_timeout_seconds, "select-model": 40}
        response = await execute(
            [self.settings.cli_bin, "agent", "execution", sub, *args],
            timeout=timeouts.get(sub, 15),
            excluded_env=self.settings.provider_key_environments(),
            input_data=encoded(spec).encode() if spec is not None else None,
        )
        if response["exitCode"]:
            # CLI diagnostics may contain paths or account details; keep them out of model context.
            if sub in {"select-model", "observe-model"} and response["stderr"].strip() in {
                "SESSION_MODEL_SELECTION_TARGET_UNCONFIRMED",
                "SESSION_MODEL_PICKER_NOT_OPENED",
                "SESSION_MODEL_SELECTION_ORIGIN_UNCONFIRMED",
                "SESSION_MODEL_SELECTION_KEY_CONFLICT",
                "INVALID_SESSION_MODEL_SELECTION",
                "SESSION_MODEL_SELECTION_UNCONFIRMED",
                "SESSION_MODEL_SELECTION_PENDING",
                "SESSION_BINDING_UNAVAILABLE",
            }:
                raise DomainError(response["stderr"].strip(), 409)
            if sub == "prepared" and response["stderr"].strip() in {
                "SESSION_PREPARATION_UNCONFIRMED",
                "SESSION_BINDING_UNAVAILABLE",
                "SESSION_LIFECYCLE_UNAVAILABLE",
                "SESSION_MODEL_SELECTION_PENDING",
                "SESSION_NOT_IDLE",
            }:
                raise DomainError(response["stderr"].strip(), 409)
            if sub == "recovery-status":
                code = response["stderr"].strip()
                if code in {
                    "SESSION_RECOVERY_BINDING_CONFLICT",
                    "SESSION_RECOVERY_TARGET_OBSERVATION_FAILED",
                    "SESSION_RECOVERY_OUTCOME_UNRESOLVED",
                    "SESSION_RECOVERY_STOP_UNCONFIRMED",
                    "SESSION_RECOVERY_SOURCE_CHANGED",
                    "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE",
                    "SESSION_RECOVERY_EXPLICITLY_CLOSED",
                    "SESSION_RECOVERY_WORKSPACE_CHANGED",
                    "SESSION_RECOVERY_HOOKS_UNAVAILABLE",
                    "SESSION_DIRECTORY_CHANGED",
                    "SESSION_MODEL_SELECTION_PENDING",
                    "SESSION_LIFECYCLE_UNAVAILABLE",
                    "SESSION_PREPARATION_UNCONFIRMED",
                    "SESSION_BINDING_UNAVAILABLE",
                    "SESSION_NOT_IDLE",
                    "WORKSPACE_BUSY",
                    "WORKSPACE_OUTCOME_UNKNOWN",
                }:
                    raise DomainError(code, 409)
                raise DomainError("SESSION_RECOVERY_UNCONFIRMED", 409)
            if (
                sub == "launch"
                and spec
                and spec.get("title") in (REBUILD_SESSION_TITLE, RESTORE_SESSION_TITLE)
                and response["stderr"].strip() == "LAUNCH_KEY_CONFLICT"
            ):
                raise DomainError("LAUNCH_KEY_CONFLICT", 409)
            if sub in {"launch", "close", "cleanup"} and response[
                "stderr"
            ].strip() in SESSION_REJECTIONS | {
                "SESSION_BINDING_CONFLICT",
                "WORKSPACE_BUSY",
                "WORKSPACE_OUTCOME_UNKNOWN",
                "WORKSPACE_CLEANUP_UNAVAILABLE",
                "WORKTREE_DIRTY",
                "WORKSPACE_STALE",
                "SESSIONS_INSIDE",
            }:
                raise DomainError(response["stderr"].strip())
            raise DomainError("CODING_EXECUTOR_UNAVAILABLE", 503)
        try:
            value = json.loads(response["stdout"])
        except (ValueError, TypeError) as exc:
            raise DomainError("INVALID_EXECUTOR_RECEIPT") from exc
        if not isinstance(value, dict) or (
            value.get("session") is not None and not isinstance(value["session"], str)
        ):
            raise DomainError("INVALID_EXECUTOR_RECEIPT")
        return value

    async def run(self, task, run):
        spec = json.loads(task["intent_json"])
        target = spec["target"]
        if target["kind"] == "new_session" and "baseDir" in target:
            raise DomainError("LOOSE_SESSION_USE_DIRECTORY")
        if target["kind"] == "new_project":
            target = await provision_project(self.settings, task, run)
        if target["kind"] not in {"new_session", "project", "session"}:
            raise DomainError("CODING_TARGET_ADAPTER_NOT_IMPLEMENTED")
        if spec.get("fromMessageId"):
            raise DomainError("CODING_CHECKPOINT_FORK_NOT_IMPLEMENTED")
        if (deadline := json.loads(task["budget_json"]).get("deadlineMs")) and deadline <= now_ms():
            raise DomainError("TASK_BUDGET_EXCEEDED")
        persistent = self.persistent or spec["executor"] == "mcode"
        if self.catalog:
            catalog = await self.catalog()
            candidate = next(
                (item for item in catalog["candidates"] if item["kind"] == spec["executor"]), None
            )
            if not candidate:
                raise DomainError("INVALID_EXECUTOR")
            persistent = persistent and candidate.get("interactive", True)
        launch = {
            "persistent": persistent,
            "promptFormat": "markdown-session",
            "shortExecutionLabel": True,
            "key": run["launch_id"],
            "executor": spec["executor"],
            "title": spec.get("title")
            or spec.get("initialIntent", {}).get("title")
            or spec["goal"].splitlines()[0][:80],
            "prompt": current_instruction(spec),
            "timeoutSeconds": max(
                1, math.ceil((json.loads(task["budget_json"])["deadlineMs"] - now_ms()) / 1000)
            )
            if json.loads(task["budget_json"]).get("deadlineMs")
            else 0,
        }
        swarm = await self.db.call(
            lambda db: row(
                db,
                "SELECT swarm_id,member_name,acceptance FROM swarm_work_items WHERE task_id=?",
                (task["id"],),
            )
        )
        if target["kind"] != "session":
            launch["permission"] = "auto"
        if spec.get("model") and target["kind"] != "session":
            launch["model"] = spec["model"]
        continuing_session = target["kind"] == "session" and spec.get("continuation", {}).get(
            "text"
        )
        continuation = spec.get("continuation", {})
        swarm_chat_turn = bool(swarm) and (
            continuation.get("promptMode") == "chat"
            or (bool(continuing_session) and continuation.get("instructionAuthor") != "main")
            or (
                not continuing_session
                and swarm.get("acceptance")
                == "Respond clearly to the message and share verifiable outputs in the group."
            )
        )
        if swarm_chat_turn:
            launch["promptFormat"] = "chat"
            launch["shortExecutionLabel"] = False
            launch["prompt"] = launch["prompt"].strip()
        else:
            launch["prompt"] = (
                "# 任务：\n\n"
                + launch["prompt"].strip()
                + "\n\n# 开工准备\n\n"
                + managed_setup(target)
                + "\n\n"
                + execution_guide()
                + "\n\n"
                + managed_handoff(run)
            )
            if swarm:
                launch["prompt"] += "\n\n" + swarm_handoff(self.settings.cli_bin, swarm, task, run)
            if self.artifacts:
                launch["prompt"] += await professional_brief(
                    self.db, self.artifacts, task, run, continuation=bool(continuing_session)
                )
            if self.capabilities:
                launch["prompt"] += await self.capabilities.brief(task, run)
        if target.get("nodeId", "local") != "local":
            raise DomainError("CODING_NODE_UNAVAILABLE")
        if target["kind"] == "session":
            if not isinstance(target.get("sessionId"), str) or not target["sessionId"]:
                raise DomainError("CODING_SESSION_ID_REQUIRED")
            if any(target.get(key) for key in ["directory", "workspaceId", "base", "remote"]):
                raise DomainError("CODING_SESSION_TARGET_CONFLICT")
            launch["sessionId"] = target["sessionId"]
            if target.get("providerLaunchKey"):
                launch["preparedFrom"] = target["providerLaunchKey"]
        elif target["kind"] == "project":
            if not isinstance(target.get("projectId"), str) or not target["projectId"]:
                raise DomainError("CODING_PROJECT_ID_REQUIRED")
            if target.get("directory"):
                raise DomainError("CODING_PROJECT_WORKSPACE_OVERRIDE_UNSUPPORTED")
            launch.update(
                projectId=target["projectId"],
                base=target.get("base", ""),
                remote=target.get("remote", ""),
            )
            if "workspaceId" in target:
                if not isinstance(target["workspaceId"], str) or not target["workspaceId"]:
                    raise DomainError("CODING_WORKSPACE_ID_REQUIRED")
                if target.get("base") or target.get("remote"):
                    raise DomainError("CODING_WORKSPACE_REUSE_CONFLICT")
                launch["workspaceId"] = target["workspaceId"]
        elif automatic_task_directory(target):
            workspace = await prepare_task_directory(self.db.data_root, task["id"])
            launch["directory"] = workspace["directory"]
        else:
            directory = target.get("directory") or self.settings.coding_directory
            if not isinstance(directory, (str, Path)) or not Path(directory).is_absolute():
                raise DomainError("CODING_DIRECTORY_REQUIRED")
            launch["directory"] = str(Path(directory).resolve())
        try:
            receipt = await self.launch(task, run, launch)
        except ToolPreflightError:
            raise
        except DomainError as exc:
            if exc.code in NATIVE_ADMISSION_DEFERRED:
                # Go rejects this before journaling or sending the new prompt.
                raise
            if exc.code in SESSION_REJECTIONS:
                return {
                    "state": "failed",
                    "summary": exc.code,
                    "executionStarted": False,
                    "inputStopped": True,
                    "outcomeKnown": True,
                }
            await self.record(
                task, run, {"state": "unknown", "observationErrorCode": observation_code(exc)}
            )
            return None
        except (OSError, TimeoutError) as exc:
            await self.record(
                task, run, {"state": "unknown", "observationErrorCode": observation_code(exc)}
            )
            return None
        await self.record(task, run, receipt)
        return self.result(receipt)

    async def launch(self, task, run, launch):
        from roami_agent.dispatch.swarm_context_rollover import with_handoff

        await prepared_authority(self.db, task, run, self.project_workspace)
        launch = await with_handoff(self, task, launch)
        try:
            return await self.command("launch", "--file", "-", spec=launch)
        except DomainError as exc:
            if not launch.get("sessionId"):
                raise
            if launch.get("preparedFrom") and exc.code in TURN_BINDING_REJECTIONS:
                from roami_agent.dispatch.swarm_member_revival import revive_member

                rebound = await revive_member(self, task, run, launch, exc.code)
                await prepared_authority(self.db, task, run, self.project_workspace)
                return await self.command("launch", "--file", "-", spec=rebound)
            if exc.code != MISSING:
                raise
            source = await self.recovery_source(task, run, launch["sessionId"])
            if not source:
                raise
        await prepared_authority(self.db, task, run, self.project_workspace)
        return await self.command(
            "launch",
            "--file",
            "-",
            spec={
                **launch,
                "resumeFrom": source["launch_id"],
                "resumeProviderId": source["agent_conversation_id"],
            },
        )

    async def recovery_source(self, task, run, session_id):
        from roami_agent.dispatch.task_sessions import assert_session_open
        from roami_agent.storage.task_provider import provider_binding

        intent = json.loads(task["intent_json"])
        continuation = intent.get("continuation", {})
        source_id = continuation.get("providerRunId") or continuation.get("runId")

        def read(db):
            assert_session_open(db, task["id"])
            source = provider_binding(db, task, source_id, run["attempt_no"] - 1)
            latest = row(
                db,
                "SELECT a.id,t.revision FROM task_attempts a JOIN tasks t ON t.id=a.task_id "
                "WHERE a.task_id=? ORDER BY a.attempt_no DESC LIMIT 1",
                (task["id"],),
            )
            if (
                not source
                or not latest
                or latest["id"] != run["id"]
                or latest["revision"] != run["task_revision"]
                or source["session_id"] != session_id
            ):
                return None
            return source

        return await self.db.call(read)

    async def record(self, task, run, receipt):
        state = {"running": "running", "cancelling": "stopping"}.get(receipt.get("state"))
        if receipt.get("result") is None and state is None:
            state = "unknown"
        observation_error = (
            public_error_code(receipt.get("observationErrorCode"))
            or "CODING_EXECUTOR_OBSERVATION_UNKNOWN"
        )

        def check(db, *, write=False):
            def change(operation, *args, **kwargs):
                if not write:
                    raise ObservationChanged
                return operation(*args, **kwargs)

            def emit(*args, **kwargs):
                return change(event, *args, **kwargs)

            current = row(
                db,
                "SELECT a.*,t.state AS current_task_state,t.revision AS current_task_revision,"
                "t.target_json AS current_target_json FROM task_attempts a "
                "JOIN tasks t ON t.id=a.task_id WHERE a.id=?",
                (run["id"],),
            )
            if not current:
                return
            current_revision = current["current_task_revision"] == run["task_revision"]
            retain_reported_progress(db, task, run, receipt, emit=emit)
            retain_tool_diagnostic(db, task, current, receipt, emit=emit)
            retain_tool_activity(db, task, current, receipt, emit=emit)
            if current["result_json"]:
                return
            binding = receipt.get("sessionBinding")
            if binding:
                if not isinstance(binding, dict):
                    raise DomainError("INVALID_SESSION_BINDING")
                provider_id = binding.get("providerConversationId")
                if (
                    not isinstance(provider_id, str)
                    or not provider_id
                    or binding.get("id") != receipt.get("session")
                ):
                    raise DomainError("INVALID_SESSION_BINDING")
                if current["agent_conversation_id"] not in {None, provider_id} or current[
                    "session_id"
                ] not in {None, receipt["session"]}:
                    raise DomainError("SESSION_BINDING_CONFLICT", 409)
                if current["agent_conversation_id"] != provider_id:
                    change(
                        db.execute,
                        "UPDATE task_attempts SET agent_conversation_id=? WHERE id=?",
                        (provider_id, run["id"]),
                    )
            if receipt.get("workspace"):
                workspace_key = "workspace:" + run["id"]
                existing = row(
                    db, "SELECT payload_json FROM events WHERE event_key=?", (workspace_key,)
                )
                workspace = {
                    "taskId": task["id"],
                    "runId": run["id"],
                    "workspace": receipt["workspace"],
                }
                if existing and json.loads(existing["payload_json"]) != workspace:
                    raise DomainError("WORKSPACE_BINDING_CONFLICT", 409)
                if not existing:
                    emit(
                        db,
                        task["origin_conversation_id"],
                        "task.workspace_prepared",
                        workspace,
                        task_id=task["id"],
                        key=workspace_key,
                    )
                target = encoded(
                    {
                        "nodeId": "local",
                        "projectId": receipt["workspace"].get("projectId"),
                        "workspaceId": receipt["workspace"].get("workspaceId"),
                        "workdir": receipt["workspace"].get("directory"),
                        "sessionId": receipt.get("session"),
                        "workspace": receipt["workspace"],
                    }
                )
                if current_revision and current["current_target_json"] != target:
                    change(
                        db.execute,
                        "UPDATE tasks SET target_json=? WHERE id=? AND revision=?",
                        (target, task["id"], run["task_revision"]),
                    )
            was_preparing = (
                state == "running"
                and receipt.get("session")
                and current_revision
                and current["current_task_state"] == "preparing"
            )
            if was_preparing:
                change(
                    db.execute,
                    "UPDATE tasks SET state='running',updated_ms=? WHERE id=?",
                    (now_ms(), task["id"]),
                )
                emit(
                    db,
                    task["origin_conversation_id"],
                    "task.started",
                    {"taskId": task["id"], "runId": run["id"]},
                    task_id=task["id"],
                )
            session = receipt.get("session")
            if (session is not None and session != current["session_id"]) or (
                state is not None and state != current["state"]
            ):
                change(
                    db.execute,
                    "UPDATE task_attempts SET session_id=COALESCE(?,session_id),state=? WHERE id=?",
                    (session, state or current["state"], run["id"]),
                )
            retain_native_interaction(db, task, run, receipt, emit=emit)
            recovered = (
                state == "running"
                and current["state"] == "unknown"
                and bool(receipt.get("session") or current["session_id"])
                and not was_preparing
            )
            uncertain = state == "unknown" and current["state"] != "unknown"
            last_observation = (
                row(
                    db,
                    "SELECT kind,payload_json FROM events WHERE task_id=? "
                    "AND kind IN ('task.observation_unknown','task.observation_recovered') "
                    "AND json_extract(payload_json,'$.runId')=? ORDER BY id DESC LIMIT 1",
                    (task["id"], run["id"]),
                )
                if state == "unknown"
                else None
            )
            changed_reason = state == "unknown" and (
                not last_observation
                or last_observation["kind"] != "task.observation_unknown"
                or json.loads(last_observation["payload_json"]).get("errorCode")
                != observation_error
            )
            if (
                (recovered or uncertain or changed_reason)
                and current_revision
                and current["current_task_state"] in {"preparing", "running", "cancelling"}
            ):
                updated = change(
                    db.execute,
                    "UPDATE tasks SET updated_ms=? WHERE id=? AND revision=? "
                    "AND state IN ('preparing','running','cancelling')",
                    (now_ms(), task["id"], run["task_revision"]),
                )
                if updated.rowcount != 1:
                    return
                emit(
                    db,
                    task["origin_conversation_id"],
                    "task.observation_recovered" if recovered else "task.observation_unknown",
                    {
                        "taskId": task["id"],
                        "runId": run["id"],
                        **({"errorCode": observation_error} if state == "unknown" else {}),
                    },
                    task_id=task["id"],
                )

        try:
            await self.db.call(check)
        except ObservationChanged:
            await self.db.call(lambda db: check(db, write=True), write=True)

    @staticmethod
    def result(receipt):
        if receipt.get("state") == "not_started":
            return {"state": "failed", "summary": "CODING_EXECUTOR_NOT_STARTED"}
        result = receipt.get("result")
        if result is None:
            return None
        if not isinstance(result, dict) or result.get("state") not in {
            "succeeded",
            "failed",
            "cancelled",
        }:
            raise DomainError("INVALID_EXECUTOR_RESULT")
        return {
            **result,
            "sessionId": receipt.get("session"),
            "workspace": receipt.get("workspace"),
            "executor": "roami-cli",
        }

    async def poll(self, tasks):
        pending = await self.db.call(
            lambda db: rows(
                db,
                "SELECT a.*,t.owner_id,t.state AS task_state FROM tasks t JOIN task_attempts a ON a.task_id=t.id "
                "WHERE t.state IN ('preparing','running','cancelling','interrupted') AND a.executor_kind='cli' AND a.task_revision=t.revision AND ("
                "(a.result_json IS NULL AND t.state IN ('preparing','running','cancelling')) OR "
                "(t.state='interrupted' AND a.state='unknown' AND json_extract(a.result_json,'$.outcomeKnown')=0) OR "
                "(t.state='cancelling' AND a.state='unknown' AND EXISTS(SELECT 1 FROM jobs y "
                "WHERE y.kind='task.yield' AND y.state='done' AND y.aggregate_id=t.id "
                "AND json_extract(y.payload_json,'$.runId')=a.id "
                "AND EXISTS(SELECT 1 FROM events e WHERE e.id=json_extract(y.payload_json,'$.cancellationEventId') "
                "AND e.task_id=t.id AND e.kind='task.cancelling')))) "
                "AND a.attempt_no=(SELECT MAX(attempt_no) FROM task_attempts WHERE task_id=t.id) "
                "AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.kind='task.run' AND j.aggregate_id=t.id AND j.state IN ('queued','running')) "
                "ORDER BY a.started_ms,a.id",
            )
        )
        pending_ids = {run["id"] for run in pending}
        for history in (self._last_polled, self._interrupted_retries, self._reconciliation_retries):
            for key in history.keys() - pending_ids:
                del history[key]
        self._reconciliation_budget = 2
        stamp = monotonic()
        pending.sort(key=lambda run: self._last_polled.get(run["id"], 0))
        active = [run for run in pending if run["task_state"] != "interrupted"][:32]
        interrupted = [
            run
            for run in pending
            if run["task_state"] == "interrupted"
            and self._interrupted_retries.get(run["id"], (0, 0))[0] <= stamp
        ][:2]

        async def observe(lane, concurrency):
            queue = iter(lane)
            expired = []

            async def worker():
                for run in queue:
                    self._last_polled[run["id"]] = monotonic()
                    try:
                        result = await self._poll_run(tasks, run)
                        if result:
                            expired.append(result)
                    except Exception:
                        log.exception("Could not observe execution %s", run["id"])
                    if run["task_state"] == "interrupted":
                        _, delay = self._interrupted_retries.get(run["id"], (0, 1))
                        delay = min(300, delay * 2)
                        self._interrupted_retries[run["id"]] = (monotonic() + delay, delay)

            async with asyncio.TaskGroup() as group:
                for _ in range(min(concurrency, len(lane))):
                    group.create_task(worker())
            return expired

        async with asyncio.TaskGroup() as group:
            active_poll = group.create_task(observe(active, 8))
            group.create_task(observe(interrupted, 2))
        return active_poll.result()

    async def _poll_run(self, tasks, run):
        task = await self.db.call(
            lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (run["task_id"],))
        )
        if not task or task["revision"] != run["task_revision"]:
            return None
        try:
            if task["state"] == "cancelling":
                await self.cancel(task, run)
            receipt = await self.command("status", "--key", run["launch_id"])
            await self.record(task, run, receipt)
            receipt = await self.reconcile_observation(task, run, receipt)
            result = self.result(receipt)
            if (
                task["state"] == "interrupted"
                and result
                and (
                    receipt.get("result") is None
                    or result.get("inputStopped") is False
                    or result.get("outcomeKnown") is False
                )
            ):
                return None
            if result is not None:
                await tasks.report(
                    run["owner_id"], run["task_id"], run["id"], run["task_revision"], result
                )
                return None
        except (DomainError, OSError, TimeoutError) as exc:
            # An observation failure only changes the observation state.
            await self.record(
                task, run, {"state": "unknown", "observationErrorCode": observation_code(exc)}
            )
        if (
            task["state"] != "interrupted"
            and (deadline := json.loads(task["budget_json"]).get("deadlineMs"))
            and deadline <= now_ms()
        ):
            await self.cancel(task, run)
            return task, run
        return None

    async def cancel(self, task, run):
        try:
            receipt = await self.command("cancel", "--key", run["launch_id"])
            await self.record(task, run, receipt)
        except (DomainError, OSError, TimeoutError) as exc:
            await self.record(
                task, run, {"state": "unknown", "observationErrorCode": observation_code(exc)}
            )
