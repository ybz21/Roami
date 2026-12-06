"""Validated tool execution with durable receipts, progress and unknown outcomes."""

import asyncio
import json
import math
import time
from pathlib import PurePath

import httpx
from jsonschema import ValidationError

from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.protocol.delivery_receipts import delivery_receipt
from roami_agent.protocol.errors import (
    ArtifactReviewRequired,
    DomainError,
    GoalWorkUnsettled,
    TaskVerificationRecorded,
    ToolCancellation,
    ToolFinalizationRequired,
    ToolInputError,
    ToolPreflightError,
)
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.tool_arguments import ToolArgumentsError
from roami_agent.replies.source_review import DraftReviewRejected, ReplyReviewUnavailable
from roami_agent.replies.task_progress import task_progress
from roami_agent.storage.approval_gate import reconcile_submission
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import row
from roami_agent.storage.external_action_reconciliation import (
    NativeActionStop,
    action_digest,
    reconcile_native_action_stop,
    reconcile_tool,
    uncertain_tool_result,
)
from roami_agent.storage.task_context import model_task_projection
from roami_agent.storage.task_handoff import request_handoff_complete
from roami_agent.storage.transcript_repository import message
from roami_agent.tools.request_coverage_recovery import request_coverage_recovery
from roami_agent.tools.review_input_recovery import review_input_recovery
from roami_agent.tools.workspace_images import WorkspaceImageReadError


class ToolGateway:
    def __init__(self, database, tools, wakeup, *, error_recovery=None):
        self.error_recovery = error_recovery
        self.db, self.tools, self.wakeup = database, tools, wakeup

    async def reply_error(self, turn, text):
        try:
            await self.tools.registry["reply"].handler(
                {"text": text},
                {
                    "owner": turn["owner_id"],
                    "conversation": turn["conversation_id"],
                    "turnId": turn["id"],
                    "leaseEpoch": turn.get("lease_epoch"),
                    "role": "main",
                    "finalReplyCandidate": turn.get("finalReplyCandidate", False),
                },
            )
        except DomainError as exc:
            return exc.code
        return None

    @staticmethod
    def activity(db, turn, binding, kind, payload):
        event(db, turn["conversation_id"], kind, payload, turn_id=turn["id"])
        task_id, seen = binding.get("taskId"), {turn["conversation_id"]}
        for _ in range(4):
            task = row(db, "SELECT * FROM tasks WHERE id=?", (task_id,)) if task_id else None
            if not task:
                break
            if task["origin_conversation_id"] not in seen:
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.activity",
                    {**payload, "taskId": binding["taskId"]},
                    task_id=task["id"],
                )
                seen.add(task["origin_conversation_id"])
            task_id = task["parent_task_id"]

    async def reject(self, turn, mid, call, role, binding, error):
        return await self.invoke(turn, mid, call, role, binding, rejection=error)

    async def invoke(self, turn, mid, call, role, binding, *, rejection=None):
        validation_error = None
        try:
            tool, args = self.tools.validate(call, role)
        except (DomainError, KeyError, TypeError) as exc:
            validation_error = (
                exc if isinstance(exc, DomainError) else DomainError("INVALID_TOOL_ARGUMENTS")
            )
            tool = None
            try:
                attempted = json.loads(call["function"]["arguments"])
            except (ValueError, KeyError, TypeError):
                attempted = None
            # Keep rejected inputs as evidence, never as executable normalized arguments.
            args = attempted if isinstance(attempted, dict) else {}
        tool_id = identity()
        operation_name = tool.name if tool else call["function"]["name"]
        if tool and not validation_error and getattr(self.tools, "admission", None):
            try:
                args, binding = await self.tools.admission(tool, args, dict(binding, role=role))
                tool.validate(args)
            except DomainError as exc:
                validation_error = exc

        def plan(db):
            assert_context_admitted(db, turn)
            run = (
                row(
                    db,
                    "SELECT a.task_revision FROM task_attempts a JOIN tasks t ON t.id=a.task_id "
                    "WHERE a.id=? AND a.task_id=? AND t.owner_id=?",
                    (binding["runId"], binding.get("taskId"), turn["owner_id"]),
                )
                if tool and tool.effect == "write" and binding.get("runId")
                else None
            )
            db.execute(
                "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,effect,state,"
                "idempotency_key,created_ms,updated_ms,lease_epoch,native_launch_key,action_revision,action_sha256) "
                "VALUES(?,?,?,?,?,?,'planned',?,?,?,?,?,?,?)",
                (
                    tool_id,
                    turn["id"],
                    mid,
                    operation_name,
                    encoded(args),
                    tool.effect if tool else "read",
                    turn["id"] + ":" + call["id"],
                    now_ms(),
                    now_ms(),
                    turn.get("lease_epoch") or 0,
                    binding.get("nativeLaunchKey"),
                    run["task_revision"] if run else turn.get("revision"),
                    action_digest(operation_name, args)
                    if tool and tool.effect == "write"
                    else None,
                ),
            )

        await self.db.call(plan, write=True)
        preflight_error = None
        timed_out = False
        try:
            if rejection:
                raise DomainError(rejection, 409)
            if validation_error:
                raise validation_error
            if binding.get("finalizing"):
                raise DomainError("TOOL_FINALIZING_READ_ONLY", 409)
            if role == "main" and tool and tool.effect == "write":
                callback = await self.db.call(
                    lambda db: row(
                        db,
                        "SELECT j.payload_json FROM jobs j JOIN turns t ON t.id=j.aggregate_id "
                        "WHERE t.id=? AND t.trigger_kind='completion' AND j.kind='turn.run'",
                        (turn["id"],),
                    )
                )
                if callback:
                    completion = json.loads(callback["payload_json"]).get("completion", {})
                    final_handoff = operation_name in {
                        "delegate",
                        "task_steer",
                    } and await self.db.call(
                        lambda db: request_handoff_complete(db, binding.get("originMessageId"))
                    )
                    if (
                        final_handoff
                        or completion.get("state") == "cancelled"
                        or (
                            completion.get("state") in {"failed", "interrupted"}
                            and (completion.get("result") or {}).get("retryable") is False
                        )
                    ):
                        raise DomainError("TASK_COMPLETION_RESTART_FORBIDDEN", 409)

            def start(db):
                assert_context_admitted(db, turn)
                db.execute("UPDATE tool_calls SET state='running' WHERE id=?", (tool_id,))
                self.activity(
                    db,
                    turn,
                    binding,
                    "tool.started",
                    {
                        "toolCallId": tool_id,
                        "toolName": operation_name,
                        "state": "running",
                    },
                )

            await self.db.call(start, write=True)
            self.wakeup.set()

            progress_count, last_progress = 0, float("-inf")

            async def progress(current, total=None, _message=None):
                nonlocal progress_count, last_progress
                timestamp = time.monotonic()
                if progress_count >= 64 or timestamp - last_progress < 0.2:
                    return
                if (
                    not isinstance(current, (int, float))
                    or not math.isfinite(current)
                    or current < 0
                ):
                    return
                if total is not None and (
                    not isinstance(total, (int, float)) or not math.isfinite(total) or total < 0
                ):
                    return

                progress_count += 1
                last_progress = timestamp

                def write_progress(db):
                    if row(
                        db,
                        "SELECT id FROM turns WHERE id=? AND state='running' AND lease_epoch=?",
                        (turn["id"], turn["lease_epoch"]),
                    ):
                        event(
                            db,
                            turn["conversation_id"],
                            "tool.progress",
                            {"toolCallId": tool_id, "progress": current, "total": total},
                            turn_id=turn["id"],
                        )

                await self.db.call(write_progress, write=True)

            value = await self.tools.invoke(
                call,
                role,
                dict(
                    binding, progress=progress, assistantMessageId=mid, approvalToolCallId=tool_id
                ),
            )
            if (
                operation_name == "file_read"
                and isinstance(value, dict)
                and PurePath(args["path"]).suffix.lower()
                in {".png", ".jpg", ".jpeg", ".webp", ".gif"}
            ):
                value = {
                    **value,
                    "data": "",
                    "contentOmitted": True,
                    "recovery": "Up to six recent distinct workspace image snapshots are attached for comparison within the model's combined image payload budget. Re-reading an unchanged path replaces its snapshot; do not page binary bytes."
                    if value.get("fileImage", {}).get("artifactId")
                    else "This image file read returns metadata, not a visual observation. Do not read more byte pages to inspect it: base64 text is not image input. Report the visual limitation unless another configured image-capable role has independently inspected the file.",
                }
            state = (
                "failed"
                if isinstance(value, dict)
                and isinstance(value.get("exitCode"), int)
                and value["exitCode"] != 0
                else "succeeded"
            )
        except (DomainError, TimeoutError, OSError, httpx.HTTPError) as exc:
            timed_out = isinstance(exc, (TimeoutError, httpx.TimeoutException))
            value = {"error": exc.code if isinstance(exc, DomainError) else "TOOL_FAILED"}
            recovery = review_input_recovery(value["error"])
            if recovery is None and self.error_recovery:
                recovery = self.error_recovery(value["error"])
            if recovery:
                value["recovery"] = recovery
            if isinstance(exc, ArtifactReviewRequired):
                value["unreviewedArtifacts"] = exc.artifacts
            if value["error"] == "SWARM_GOAL_NEXT_STEP_REQUIRED":
                value["recovery"] = (
                    "The original ongoing goal still needs a next step. In this SAME Main turn, "
                    "read the latest selected original task status and use task_steer for bounded "
                    "remaining work, or wait for real admitted original work. When current work is settled, "
                    "use registered swarm_goal_wait to verify the existing schedule and runner; "
                    "do not create housekeeping tasks just to keep busy. For a genuine capability "
                    "blocker, call swarm_goal_checkpoint with the failed current-turn tool ID or "
                    "a selected member's confirmed model failure and a concrete reason. "
                    "Do not ask the user to say continue, invent permission "
                    "problems, repeat external actions, create replacements or claim the goal finished."
                )
            if isinstance(exc, GoalWorkUnsettled):
                value["unsettledWork"] = exc.work
                value["recovery"] = (
                    "Start with unsettledWork. Read task_status for the named original task or swarm_inbox "
                    "for the named post. Verify the current attempt before choosing verification, "
                    "reconciliation, task_steer or waiting for admitted work. If a member task is unavailable, "
                    "read the current swarm roster. Use the registered schedule only after current work is settled."
                )
                if exc.work.get("canRecoverReply"):
                    value["recovery"] = (
                        "This unanswered post was admitted in a finished Main turn for the same "
                        "current member run. Read it in swarm_inbox_read, then use swarm_post "
                        "kind=reply with that original postId when canRecoverReply=true. "
                        "Keep any recorded results and do not rerun the member task."
                    )
            if value["error"] in {
                "GOAL_SCHEDULE_UNAVAILABLE",
                "GOAL_SCHEDULE_DRIVER_UNAVAILABLE",
                "GOAL_SCHEDULE_RUNNER_UNAVAILABLE",
            }:
                value["recovery"] = (
                    "The host could not verify the existing schedule or live runner. "
                    "Keep the original plan and report this actual dependency failure; use "
                    "swarm_goal_checkpoint with this current-turn failed tool ID if no bounded "
                    "work can proceed. Do not invent a due time, create a second timer, replace "
                    "members, or generate housekeeping work merely to keep the loop busy."
                )
            if isinstance(exc, DraftReviewRejected):
                value.update(
                    executionStarted=False, failurePhase="validation", feedback=exc.feedback
                )
            if value["error"] == "MAIN_FINAL_TOOL_REQUIRED":
                value["recovery"] = (
                    "Submit the final answer by making a real reply tool call. "
                    "Use its json argument for requested JSON or text for prose. "
                    "Do not print tool-call markup or a preamble; preserve the requested content."
                )
            if tool is None:
                value["executionStarted"] = False
            if rejection or validation_error:
                value["executionStarted"] = False
                value["failurePhase"] = (
                    "batch"
                    if rejection and rejection != "MAIN_FINAL_TOOL_REQUIRED"
                    else "validation"
                )
            if value["error"] == "USE_REGISTERED_CLI_CAPABILITY":
                value.update(executionStarted=False, failurePhase="command_admission")
            if isinstance(exc, WorkspaceImageReadError):
                value["fileImage"] = {"path": exc.path, "unavailable": exc.code}
            if value["error"] in {
                "REQUEST_COVERAGE_REQUIRED",
                "REQUEST_COVERAGE_SOURCE_REQUIRED",
                "REQUEST_OUTCOME_DROPPED",
                "REQUEST_OUTCOMES_PENDING",
                "REQUEST_HANDOFF_REQUIRED",
                "REQUEST_BLOCKER_REQUIRED",
                "REQUEST_HANDOFF_SCOPE_REQUIRED",
            }:
                value.update(
                    executionStarted=False,
                    recovery=request_coverage_recovery(operation_name),
                )
            if value["error"] == "FILE_CHANGED":
                value["recovery"] = (
                    "Read the same file again, reconcile its current contents, then retry write or edit with the corrected content. The host binds the last read's version. Preserve unrelated changes; do not retry the stale edit or bypass the check with shell redirection."
                )
                if operation_name in {"file_write", "file_patch"}:
                    value["writePublished"] = False
            if value["error"] == "QUESTION_MUST_BE_ONLY_TOOL":
                value.update(
                    executionStarted=False,
                    retryable=False,
                    recovery="No tools in this batch executed. Call ask_user, task_reply, task_queue_reply or reply alone. Run any required reads or actions in a separate batch before the final response.",
                )
            if value["error"] in {"TASK_RESULT_REQUIRED", "TASK_REPLY_TASK_MISMATCH"}:
                value["recovery"] = (
                    "This is a completion report for one task. Deliver its actual requested findings, "
                    "verified result or actionable blocker with reply, rather than a generic completion label "
                    "or whole-queue overview. Do not rerun the task."
                )
            if value["error"] == "TASK_COMPLETION_RESTART_FORBIDDEN":
                value.update(
                    executionStarted=False,
                    retryable=False,
                    recovery="This completion report is not a new user request. Do not restart, steer or replace accepted work, send session instructions or change configuration. Report the committed outcome and any blocker; a new user turn is required for further work.",
                )
            if value["error"] in {
                "REPLY_BOILERPLATE",
                "REPLY_INTERNAL_FIELDS",
                "REPLY_LANGUAGE_MISMATCH",
                "REPLY_SCOPE_QUOTE_REQUIRED",
            }:
                value["recovery"] = (
                    "The answer was not delivered. Correct this reply: omit optional offers and machine fields in brief mode, "
                    "use the original user's language, and preserve requested details/raw records with an exact scopeQuote. "
                    "Do not repeat work or create tasks. Send the corrected answer with reply."
                )
            if value["error"] == "BROWSER_TAB_BUDGET_EXCEEDED":
                value["recovery"] = (
                    "This task has an explicitly configured tab budget. Changing the URL does not free a tab. "
                    "Reuse a task-owned resource: browser_observe(resourceId), then browser_act goto with its observationId. "
                    "Never close/adopt another task's or the user's tabs. Report partial results if no owned source is usable."
                )
            if isinstance(exc, ToolPreflightError):
                preflight_error = exc
                value.update(
                    executionStarted=False,
                    retryable=False,
                    recovery="This tool call failed readiness before its browser action. Earlier calls in this attempt may have executed; preserve their results and sources. End this attempt and "
                    "report the dependency failure to Main; do not retry different URLs or probe shell commands.",
                )
                if isinstance(exc, ReplyReviewUnavailable):
                    value["recovery"] = (
                        "The reply review did not complete. No reply or question was delivered. "
                        "Preserve prior work and report this dependency failure; do not repeat "
                        "model requests as an argument repair."
                    )
                has_research_evidence = (
                    role == "research"
                    and binding.get("taskId")
                    and binding.get("runId")
                    and await self.db.call(
                        lambda db: row(
                            db,
                            "SELECT id FROM resource_observations WHERE task_id=? AND run_id=? "
                            "AND json_extract(body_json,'$.url') LIKE 'http%' AND length(trim(json_extract(body_json,'$.domText')))>0 LIMIT 1",
                            (binding["taskId"], binding["runId"]),
                        )
                    )
                )
                if isinstance(exc, ToolFinalizationRequired) or (
                    exc.code == "BROWSER_DRIVER_UNAVAILABLE" and has_research_evidence
                ):
                    preflight_error = None
                    value.update(
                        finalizeFromEvidence=True,
                        recovery="No further tools are permitted in this attempt. Finish now using only sources already read in this attempt: give verified partial findings and explicitly name unconfirmed items. Do not fabricate missing facts or retry/delegate. If nothing was verified, say so plainly.",
                    )
            if (
                role == "research"
                and not isinstance(exc, ToolPreflightError)
                and value["error"]
                in {
                    "BROWSER_SOURCE_UNAVAILABLE",
                    "BROWSER_DRIVER_UNAVAILABLE",
                    "CHROME_OBSERVATION_TIMEOUT",
                }
            ):
                value["recovery"] = (
                    "This source could not be read. Do not reopen the same URL or repeat identical failed observations. "
                    "If its read-only navigation input has stopped, use another relevant public URL in a task-owned tab, or an enabled MCP or CLI. "
                    "Keep unknown outcomes and source limitations explicit; human takeover and unknown writes still stop input."
                )
            if isinstance(exc, ToolArgumentsError):
                value["executionStarted"] = False
                value["argumentIssues"] = exc.issues
                value["issuesTruncated"] = exc.truncated
                if call["function"]["name"] in {"write", "file_write"} and any(
                    issue["path"] == ["expectedSha256"] for issue in exc.issues
                ):
                    value["executionStarted"] = False
                    value["recovery"] = (
                        "For a NEW file, correct expectedSha256 to actual JSON null, without quotes: "
                        '{"path":"the same requested path","expectedSha256":null,"content":"the requested content"}. '
                        "For an EXISTING file, read it and use its exact "
                        "returned sha256. Preserve the requested path and content; never guess a hash "
                        "or overwrite a changed file. Correct this call instead of repeating it unchanged."
                    )
            if tool is None and value["error"] == "TOOL_DISABLED":
                value["recovery"] = (
                    "This call was rejected before execution because the capability is disabled. "
                    "Do not repeat it or bypass the disabled capability; report the limitation."
                )
            elif (
                tool is None
                and value["error"] in {"TOOL_UNAVAILABLE", "INVALID_CLI_ARGUMENTS"}
                or value["error"] == "USE_REGISTERED_CLI_CAPABILITY"
            ):
                value["recovery"] = (
                    "This call was rejected before execution. "
                    "Use tool_list to find a registered operation available in this role. "
                    "Use the command string returned by tool_list or command-family help. Correct the intended "
                    "call instead of repeating the rejected command. Submit each managed command alone, "
                    "without shell pipes, redirections, chaining or a cd prefix. Read its structured result directly."
                )
            if (
                self.tools.directory
                and call["function"]["name"] == "bash"
                and value["error"]
                in {
                    "INVALID_CLI_ARGUMENTS",
                    "INVALID_TOOL_ARGUMENTS",
                }
            ):
                value.update(self.tools.directory.command_hint(args, role))
                if self.tools.directory.wrapped_command(args):
                    value["recovery"] = (
                        "Rejected before execution: submit the registered command alone, without cd, "
                        "pipes, redirections, chaining, env or shell wrappers. Read its structured result "
                        "directly. The host supplies the real turn/call identity; do not invent those flags."
                    )
                elif value.get("expectedCommand"):
                    value["recovery"] = (
                        "This registered command was rejected before execution because its arguments "
                        "do not match its usage. Use expectedCommand and its options/inputSchema. "
                        "Ordinary scalar flags and --input JSON are supported. Pass the entire JSON "
                        "object as ONE argument: wrap it in single quotes in command, or use argv "
                        "with the serialized JSON in one array element. Do not pass unquoted JSON "
                        "after --input. No arguments means an empty input object. "
                        "The host supplies conversation and request identity. "
                        "Submit this command alone, without shell pipes, redirections or chaining. "
                        "Correct the original call; do not probe writes with test content."
                    )
            if isinstance(exc, TaskVerificationRecorded):
                value.update(
                    executionStarted=False,
                    verificationAlreadyRecorded=True,
                    recordedVerification=exc.verification,
                    recovery="This exact current task revision/run already has the recorded Main decision. "
                    "This repeated request made no new decision and did not overwrite the original. "
                    "Use recordedVerification; do not report an earlier acceptance as missing or rejected, "
                    "repeat the review, or steer another check merely because this call was refused. "
                    "Task verification does not approve new material or prove an external action.",
                )
            if isinstance(exc, ToolInputError):
                value.update(
                    executionStarted=False,
                    failurePhase="validation",
                    expectedInputSchema=exc.schema,
                    recovery=exc.recovery,
                )
            if value["error"] == "TASK_ALREADY_HANDED_OFF":
                value.update(
                    executionStarted=False,
                    recovery="This task already accepted work from this user turn. Do not restart or steer it again; "
                    "completion will arrive automatically. Handle other requested parts, or end this turn.",
                )
            validation = exc.__cause__
            if (
                isinstance(validation, ValidationError)
                and validation.validator == "required"
                and isinstance(validation.instance, dict)
            ):
                value["missingFields"] = [
                    ".".join([*map(str, validation.absolute_path), key])
                    for key in validation.validator_value
                    if key not in validation.instance
                ]
            if role == "main" and value["error"] in {
                "WORKSPACE_REQUIRED",
                "WORKSPACE_OUTSIDE_CONFIGURED_ROOTS",
            }:
                value["recovery"] = (
                    "Main has no shell workspace for this operation. Do not retry shell commands or guess cwd. "
                    "For a user-authorized local machine operation independent of project files, "
                    "use bash with command only; the host supplies cwd and scope. "
                    "An error affects only this attempted operation: preserve every other part of the current request. "
                    "Resolve project/session metadata through target_search/target_resolve; a project edit still needs its own handoff. "
                    "Handle all requested parts before ending the turn. Do not reduce a mixed request to its lookup part. "
                    "Do not search projects to read a webpage. For changes or missing deliverables of an existing task, "
                    "use task_steer with taskId and text; preserve the original executor and workspace, even after completion. "
                    "For bounded public lookups use delegate executor=native "
                    "with the current user's goal. Complex work uses the configured professional executor. "
                    "Set directory only when the user selected one. "
                    "The worker loads the requested Skills and executes the task."
                )
            if value["error"] in {
                "HOST_SCOPE_UNAVAILABLE",
                "HOST_SCOPE_CWD_NOT_ALLOWED",
                "HOST_SCOPE_REGISTERED_COMMAND",
            }:
                value.update(
                    executionStarted=False,
                    recovery="Host scope is available only in Main without a task, workspace or cwd. "
                    "Keep task work in its bound workspace; report a profile mismatch to Main. "
                    "For registered Roami operations omit scope=host and use their admitted command schemas. "
                    "Do not change scope to bypass a denied or disabled operation.",
                )
            state = (
                "unknown"
                if value["error"] in {"MCP_OUTCOME_UNKNOWN", "TOOL_OUTCOME_UNKNOWN"}
                else "failed"
            )
            if state == "unknown":
                value.update(outcomeKnown=False, retryable=False)
            if role == "main" and value["error"] in {
                "INVALID_EXECUTION_DIRECTORY",
                "EXECUTION_DIRECTORY_UNAVAILABLE",
                "TASK_TARGET_REVIEW_REQUIRED",
            }:
                value["recovery"] = (
                    "No task was accepted. This does not establish that other directories are unwritable. "
                    "Preserve any user-selected destination and executor. If the rejected path was guessed by you "
                    "for new native work, omit directory so the runtime "
                    "allocates a private task directory. Do not substitute another guessed path, a project, "
                    "resourceOnly or another executor. For a user-selected path, ask for its correction."
                )
            if role == "main" and value["error"] == "TASK_CONTINUATION_ALREADY_REQUESTED":
                value["recovery"] = (
                    "Continuation is already queued on the original task. End this turn; do not poll or create a replacement task."
                )
            if role == "main" and value["error"] in {
                "ROUTING_EXECUTOR_CONFLICT",
                "ROUTING_EXPLICIT_UNAVAILABLE",
            }:
                value["recovery"] = (
                    "Do not change or drop the rejected executor choice to bypass this error. "
                    "Use delegate.executor for the requested executor. If unavailable, explain and ask the user without dispatching; never use a native shell wrapper."
                )
            if role == "main" and value["error"] == "ROUTING_EXPLICIT_SOURCE_REQUIRED":
                value["recovery"] = (
                    "Executor metadata is not a new user executor choice. If continuing a tracked task "
                    "found by task_status, use task_steer with taskId and text; do not search for "
                    "a similarly named session or switch to session_send. For a genuinely new dispatch, "
                    "use delegate with goal and optional executor; omit legacy routing metadata."
                )
            if role == "main" and value["error"] == "INVALID_RESOURCE_ONLY_TARGET":
                value["recovery"] = (
                    "resourceOnly skips coding-workspace preparation and cannot include a directory, "
                    "project or workspace. External lookups can use enabled MCP, CLI or browser tools; keep resourceOnly=true "
                    "and remove directory/workspace fields instead of adding an unrelated coding workspace. "
                    "Use a regular Native workspace only for actual filesystem work authorized by the user."
                )
            if role == "main" and value["error"] in {
                "CODING_PROJECT_ID_REQUIRED",
                "CODING_SESSION_ID_REQUIRED",
            }:
                value["recovery"] = (
                    "An existing target requires its actual projectId/sessionId. Resolve the unique "
                    "target with target_search, then retry with that ID. Do not invent an ID or "
                    "switch to a different target/profile to repair the missing field."
                )
            if role == "main" and value["error"] == "ROUTING_EXECUTOR_INTENT_REQUIRED":
                value["recovery"] = (
                    "This is a tool-argument inconsistency, not a missing user decision. If the user did not "
                    "choose an executor, omit executor to use the configured default. Otherwise set executor "
                    "to the user's choice and omit legacy routing metadata. Correct the arguments; do not ask the user to repair them."
                )
            if (
                role == "main"
                and value["error"] == "INVALID_TOOL_ARGUMENTS"
                and call["function"]["name"] == "bash"
            ):
                value["recovery"] = (
                    "bash requires a command string. Example: "
                    + encoded({"command": "roami agent task status --input '{}'"})
                    + ". Use tool_list or registered command-family help "
                    "for the exact command and input schema; internal operation names are not CLI commands. "
                    "Task queries and continuation need no shell workspace. Repair the same intended "
                    "operation and preserve task identity; do not substitute session discovery or ask "
                    "the user to fix internal arguments."
                )
            if (
                role == "main"
                and value["error"] == "INVALID_TOOL_ARGUMENTS"
                and call["function"]["name"] == "delegate"
            ):
                value["recovery"] = (
                    (
                        "Missing required fields: " + ", ".join(value["missingFields"]) + ". "
                        if value.get("missingFields")
                        else ""
                    )
                    + "delegate requires goal. Optionally set executor, directory, projectId or sessionId; "
                    "the host supplies routing and execution bookkeeping. "
                    "Correct arguments within the user's scope; never create test/probe tasks or ask the user to fix internal parameters."
                )
            if (
                role == "main"
                and isinstance(exc, ToolArgumentsError)
                and any("requestComplete" in issue.get("missingFields", []) for issue in exc.issues)
            ):
                value.update(
                    executionStarted=False,
                    recovery="No task was created or continued. Correct this same intended call by adding "
                    "requestComplete=true if all parts of the user request are handled/delegated, "
                    "or false only if other requested parts still need handling. Do not wait or poll "
                    "for accepted work. Preserve its goal, target and routing.",
                )
            if (
                role == "main"
                and not binding.get("workspace")
                and value["error"] == "INVALID_TOOL_ARGUMENTS"
                and call["function"]["name"] in {"write", "edit", "file_write", "file_patch"}
            ):
                value["recovery"] = (
                    "Main has no bound file workspace for this turn. Dispatch the original file work "
                    "in the user-selected workspace. For new native file work without a selected destination, "
                    "use target={kind:new_session} without directory; a private writable task directory is prepared. "
                    "Use a prepared workspace for local file edits. Preserve explicit executor choices; complex "
                    "work stays with a professional. Keep the exact requested file and read-back scope; "
                    "never guess hashes, substitute paths or create an unrelated project."
                )
            if role == "main" and value["error"] == "TASK_STEER_USER_REQUEST_REQUIRED":
                value["recovery"] = (
                    "A completion report is not a new user continuation request. Do not steer or retry "
                    "the task, create a replacement, or claim a retry happened. Briefly report the actual "
                    "outcome and necessary recovery action. A later explicit user request can continue "
                    "the original task through task_steer."
                )
            if role == "main" and value["error"] == "TASK_REVISION_CHANGED":
                value.update(
                    executionStarted=False,
                    recovery="No continuation was accepted at that revision. Read task_status for the same taskId, "
                    "review the current revision and pending user requirements, then correct this request if still applicable. "
                    "Do not silently substitute a revision, create a replacement task, or change its executor/workspace.",
                )
            if role == "main" and value["error"] == "TASK_STEER_PENDING":
                value.update(
                    executionStarted=False,
                    recovery="The original task already has a pending continuation. Preserve these additional user requirements "
                    "and report the pending operation; do not repeatedly steer, poll, or create a replacement session.",
                )
            if role == "main" and value["error"] == "SESSION_TARGET_NOT_FOUND":
                value.update(
                    executionStarted=False,
                    recovery="This target session was not found; this call submitted no input. Read the original task's "
                    "task_status for its actual sessionId, or use target_search for a uniquely identified live target. "
                    "Do not guess a session from project membership or create another task/executor to bypass the failure.",
                )
            if role == "main" and value["error"] in {
                "TASK_SESSION_BINDING_REQUIRED",
                "TASK_OUTCOME_UNRESOLVED",
            }:
                value.update(executionStarted=False, retryable=False)
                value["recovery"] = (
                    "The original execution is unresolved. Do not message guessed sessions based on project membership "
                    "or create a replacement task. Read task_status and distinguish inputStopped/stopConfirmed from outcomeKnown. "
                    "If stop is unconfirmed, wait for actual stop evidence. If inputStopped=true but the outcome is unknown, "
                    "reconcile the existing result and external effects; waiting alone does not establish that outcome. "
                    "Only an explicitly offered navigationRecoveryAvailable permits the limited read-only recovery; never replay unknown writes."
                )
            if (
                role == "main"
                and operation_name in {"session_send", "delegate", "task_steer"}
                and value["error"]
                in {
                    "ATTACHMENT_NOT_FOUND",
                    "ATTACHMENT_INPUTS_UNAVAILABLE",
                    "ARTIFACT_FILE_MISSING",
                    "ARTIFACT_INTEGRITY_FAILED",
                }
            ):
                value.update(
                    executionStarted=False,
                    recovery="This handoff did not start because a source attachment is unavailable or changed. "
                    "Preserve the original task/session and other user requirements. Ask for the original file again "
                    "or repair its storage; do not silently omit the image, substitute another conversation's file, "
                    "or resend an earlier unknown dispatch.",
                )
        except asyncio.CancelledError as exc:
            stopped = tool and (
                tool.cancellation_stops_execution
                or isinstance(exc, ToolCancellation)
                and exc.input_stopped
            )
            proof = exc.native_action_stop if isinstance(exc, ToolCancellation) else None

            def cancelled(db):
                state = "cancelled" if stopped else "unknown"
                db.execute(
                    "UPDATE tool_calls SET state=?,updated_ms=? WHERE id=?",
                    (state, now_ms(), tool_id),
                )
                self.activity(
                    db,
                    turn,
                    binding,
                    "tool.completed",
                    {"toolCallId": tool_id, "toolName": operation_name, "state": state},
                )
                if tool and tool.effect == "write":
                    if (
                        isinstance(proof, NativeActionStop)
                        and proof.binding.tool_call_id == tool_id
                        and reconcile_native_action_stop(db, proof)
                    ):
                        return
                    reconcile_tool(db, tool_id, uncertain=True)

            await self.db.call(cancelled, write=True)
            self.wakeup.set()
            raise

        memory_ids = []
        if operation_name in {"memory_get", "memory_search"}:
            hits = (
                value
                if isinstance(value, list)
                else value.get("hits", [value])
                if isinstance(value, dict)
                else []
            )
            memory_ids = [
                hit["id"]
                for hit in hits
                if isinstance(hit, dict) and isinstance(hit.get("id"), str)
            ][:8]

        def finish(db):
            committed_value, committed_state, committed_memories = value, state, memory_ids
            if state == "succeeded" and operation_name in {
                "task_status",
                "task_reply",
                "task_queue_reply",
            }:
                committed_value = model_task_projection(db, binding["owner"], value)
                if operation_name in {"task_reply", "task_queue_reply"}:
                    committed_value = {
                        "reply": task_progress(
                            committed_value,
                            args.get("language", "zh"),
                            single=bool(args.get("taskId")),
                        ),
                        "tasks": committed_value,
                    }
            if state == "succeeded" and operation_name == "artifact_read":
                source = row(
                    db,
                    "SELECT sha256 FROM artifacts WHERE id=? AND owner_id=? AND deleted_ms IS NULL",
                    (args["id"], binding["owner"]),
                )
                if not source or row(
                    db,
                    "SELECT 1 FROM memory_tombstones WHERE owner_id=? AND source_fingerprint=?",
                    (binding["owner"], source["sha256"]),
                ):
                    committed_value, committed_state = (
                        {"error": "ARTIFACT_SOURCE_UNAVAILABLE"},
                        "failed",
                    )
            if (
                state == "succeeded"
                and memory_ids
                and any(
                    not row(
                        db,
                        "SELECT id FROM memory_records WHERE id=? AND owner_id=? AND state='active'",
                        (memory_id, binding["owner"]),
                    )
                    for memory_id in memory_ids
                )
            ):
                committed_value, committed_state, committed_memories = (
                    {"error": "MEMORY_SOURCE_CHANGED"},
                    "failed",
                    [],
                )
            result_id = message(
                db,
                turn["conversation_id"],
                turn["branch_id"],
                "tool",
                {
                    "text": encoded(
                        delivery_receipt(operation_name, committed_value)
                        if committed_state == "succeeded"
                        else committed_value
                    ),
                    "tool_call_id": call["id"],
                    **({"memoryIds": committed_memories} if committed_memories else {}),
                },
                turn_id=turn["id"],
            )
            db.execute(
                "UPDATE tool_calls SET state=?,result_message_id=?,updated_ms=? WHERE id=?",
                (committed_state, result_id, now_ms(), tool_id),
            )
            self.activity(
                db,
                turn,
                binding,
                "tool.completed",
                {
                    "toolCallId": tool_id,
                    "toolName": operation_name,
                    "state": committed_state,
                },
            )
            if tool and tool.effect == "write":
                if operation_name == "swarm_action_approval" and args.get("operation") == "execute":
                    reconcile_submission(db, tool_id)
                reconcile_tool(
                    db,
                    tool_id,
                    uncertain=timed_out
                    or committed_state == "unknown"
                    or uncertain_tool_result(committed_value),
                )
            return committed_state, committed_value

        state, value = await self.db.call(finish, write=True)
        self.wakeup.set()
        if state == "unknown":
            raise DomainError("TOOL_OUTCOME_UNKNOWN")
        if preflight_error is not None:
            raise preflight_error
        return value
