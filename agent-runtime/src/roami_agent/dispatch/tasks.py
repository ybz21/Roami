"Durable delegation, native child branches and revision-bound executor reports."

import json
from pathlib import Path

from roami_agent.conversation.activity import conversation_activity
from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.conversation.activity_payloads import activity_payload
from roami_agent.dispatch.navigation_recovery import stopped_navigation
from roami_agent.dispatch.task_cancellation import request_task_cancellation
from roami_agent.dispatch.task_revisions import TaskRevisions, compose_startup_prompt
from roami_agent.dispatch.task_sessions import session_closure
from roami_agent.executors.task_directory import automatic_task_directory
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import is_executor
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import row, rows
from roami_agent.storage.native_interaction import native_interaction_code
from roami_agent.storage.native_session_registry import register as register_native_session
from roami_agent.storage.native_tool_observations import tool_diagnostic
from roami_agent.storage.request_quotes import source_quote
from roami_agent.storage.swarm_members import managed_team_task
from roami_agent.storage.swarm_state_machine import receipt_for_run, record_execution_result
from roami_agent.storage.task_context import model_task_projection
from roami_agent.storage.task_continuation import (
    continuation_candidates,
    unresolved_repeated_requests,
)
from roami_agent.storage.task_reports import reported_progress
from roami_agent.storage.task_request import task_user_request
from roami_agent.storage.transcript_repository import history, message, owned

TERMINAL = {"succeeded", "failed", "cancelled", "interrupted"}


class Tasks:
    def __init__(
        self,
        database,
        conversations,
        *,
        max_depth=0,
        max_children=0,
        wakeup=None,
    ):
        self.db, self.conversations = database, conversations
        self.max_depth, self.max_children = max_depth, max_children
        self.wakeup = wakeup
        self.revisions = TaskRevisions(database)
        self.deliverables = None

    @staticmethod
    def cancel_forgotten_in_transaction(db, owner):
        affected = rows(
            db,
            "SELECT t.id FROM tasks t JOIN context_omissions o "
            "ON o.owner_id=t.owner_id AND o.message_id=t.origin_message_id "
            "WHERE t.owner_id=? AND t.state NOT IN "
            "('succeeded','failed','cancelled','interrupted','cancelling')",
            (owner,),
        )
        for task in affected:
            current = row(db, "SELECT state FROM tasks WHERE id=?", (task["id"],))
            if current["state"] != "cancelling":
                request_task_cancellation(db, owner, task["id"])

    async def create(
        self,
        owner,
        cid,
        goal,
        *,
        key,
        parent_task_id=None,
        executor="native",
        model=None,
        free_only=False,
        target=None,
        from_message_id=None,
        origin_message_id=None,
        record_intent=False,
        source_turn_id=None,
        source_assistant_message_id=None,
        routing_decision=None,
        title=None,
        independent_project_outcome=False,
        bind_task=None,
        member_instance_id=None,
        resolve_member_instance=None,
        standalone=False,
        startup_prompt="",
    ):
        idle_standalone = standalone and not goal.strip()
        if (
            not key
            or len(key) > 200
            or (not goal.strip() and not standalone)
            or not is_executor(executor)
            or not isinstance(startup_prompt, str)
            or len(startup_prompt) > 100_000
            or (startup_prompt and not standalone)
        ):
            raise DomainError("INVALID_TASK")
        if standalone and (
            executor != "native"
            or parent_task_id
            or from_message_id
            or member_instance_id is not None
            or resolve_member_instance is not None
            or source_turn_id
            or source_assistant_message_id
        ):
            raise DomainError("INVALID_TASK")
        if model is not None and (
            target
            and target.get("kind") == "session"
            or not isinstance(model, str)
            or not model.strip()
            or len(model) > 300
        ):
            raise DomainError("INVALID_TASK_MODEL")
        if free_only and executor != "native":
            raise DomainError("INVALID_TASK_MODEL")
        if title is not None:
            if not isinstance(title, str) or not title.strip() or len(title) > 80:
                raise DomainError("INVALID_TASK")
            title = " ".join(title.split())
        target = target or {"kind": "new_session"}
        if (
            target.get("kind") == "new_session"
            and target.get("resourceOnly") is True
            and target.get("directory") == ""
        ):
            target = {key: value for key, value in target.items() if key != "directory"}
        if target.get("kind") not in {"project", "session", "new_session", "new_project"}:
            raise DomainError("INVALID_TASK_TARGET")
        if executor == "native" and target["kind"] == "session":
            raise DomainError("NATIVE_TARGET_ADAPTER_NOT_IMPLEMENTED")
        if target.get("kind") == "new_session" and "baseDir" in target:
            raise DomainError("LOOSE_SESSION_USE_DIRECTORY")
        if "resourceOnly" in target and (
            type(target["resourceOnly"]) is not bool
            or target["resourceOnly"]
            and (
                executor != "native"
                or from_message_id is not None
                or target["kind"] != "new_session"
                or target.get("nodeId", "local") != "local"
                or any(
                    target.get(name)
                    for name in [
                        "directory",
                        "workspaceId",
                        "projectId",
                        "sessionId",
                        "base",
                        "remote",
                        "name",
                        "baseDir",
                    ]
                )
            )
        ):
            raise DomainError("INVALID_RESOURCE_ONLY_TARGET")
        if is_executor(executor) and executor != "native" and target.get("kind") == "session":
            if not isinstance(target.get("sessionId"), str) or not target["sessionId"]:
                raise DomainError("CODING_SESSION_ID_REQUIRED")
            if any(target.get(k) for k in ["directory", "workspaceId", "base", "remote"]):
                raise DomainError("CODING_SESSION_TARGET_CONFLICT")
        if member_instance_id is not None and (
            executor != "native"
            or not isinstance(member_instance_id, str)
            or not member_instance_id
            or parent_task_id
            or from_message_id
        ):
            raise DomainError("MEMBER_INSTANCE_BINDING_CONFLICT", 409)
        spec = {
            "goal": goal,
            "target": target,
            "executor": executor,
            "fromMessageId": from_message_id,
            "parentTaskId": parent_task_id,
            "originMessageId": origin_message_id,
            "recordIntent": record_intent,
        }

        if member_instance_id is not None:
            spec["memberInstanceId"] = member_instance_id
        if model is not None:
            spec["model"] = model
        if free_only:
            spec["freeOnly"] = True
        if title is not None:
            spec["title"] = title
        if standalone:
            spec["standalone"] = True
        if startup_prompt:
            spec["startupPrompt"] = startup_prompt
        if routing_decision is not None:
            spec["routingDecision"] = routing_decision
        if source_turn_id or source_assistant_message_id:
            spec.update(
                sourceTurnId=source_turn_id,
                sourceAssistantMessageId=source_assistant_message_id,
            )

        def admitted(db, task):
            # Commit Swarm identity before the queued task can run or be steered.
            if bind_task:
                bind_task(db, task)
            return task

        def write(db):
            instance_id = (
                resolve_member_instance(db) if resolve_member_instance else member_instance_id
            )
            task_spec = {**spec, **({"memberInstanceId": instance_id} if instance_id else {})}
            c = None if standalone else owned(db, owner, cid)
            if source_turn_id or source_assistant_message_id:
                if not row(
                    db,
                    "SELECT m.id FROM messages m JOIN turns t ON t.id=m.turn_id "
                    "WHERE m.id=? AND t.id=? AND t.conversation_id=? AND m.role='assistant'",
                    (source_assistant_message_id, source_turn_id, cid),
                ):
                    raise DomainError("INVALID_TASK_SOURCE", 409)
                assert_context_admitted(db, {"id": source_turn_id, "owner_id": owner})
                if not row(
                    db,
                    "SELECT id FROM turns WHERE id=? AND state='running'",
                    (source_turn_id,),
                ):
                    raise DomainError("TASK_TURN_INACTIVE", 409)
            launch_id = "task:" + owner + ":" + key
            attempt = row(db, "SELECT * FROM task_attempts WHERE launch_id=?", (launch_id,))
            if attempt:
                task = row(db, "SELECT * FROM tasks WHERE id=?", (attempt["task_id"],))
                stored_spec = json.loads(task["intent_json"])
                stored_spec = dict(stored_spec.get("initialIntent", stored_spec))
                stored_spec.pop("parentTaskRevision", None)
                stored_spec.pop("pendingStartupPrompt", None)
                owner_matches = (
                    task["owner_id"] == owner
                    if standalone
                    else task["origin_conversation_id"] == cid
                )
                if stored_spec != task_spec or not owner_matches:
                    raise DomainError("TASK_KEY_CONFLICT", 409)
                return admitted(db, task)
            if (
                source_turn_id
                and not parent_task_id
                and not from_message_id
                and continuation_candidates(db, owner, cid, source_turn_id, target)
            ):
                raise DomainError("TASK_CONTINUATION_REQUIRED", 409)
            if source_turn_id:
                for rejection in rows(
                    db,
                    "SELECT x.arguments_json,m.content_json FROM tool_calls x "
                    "JOIN messages m ON m.id=x.result_message_id WHERE x.turn_id=? "
                    "AND x.tool_name IN ('delegate','session_send') AND x.state='failed'",
                    (source_turn_id,),
                ):
                    rejected_result = json.loads(json.loads(rejection["content_json"])["text"])
                    error = rejected_result.get("error")
                    if error == "TASK_SESSION_BINDING_REQUIRED":
                        raise DomainError("TASK_OUTCOME_UNRESOLVED", 409)
                    if error in {
                        "ROUTING_EXECUTOR_CONFLICT",
                        "ROUTING_EXPLICIT_UNAVAILABLE",
                    }:
                        rejected_args = json.loads(rejection["arguments_json"])
                        requested = (rejected_args.get("routing") or {}).get(
                            "explicitExecutor"
                        ) or rejected_args.get("executor")
                        if requested and executor != requested:
                            raise DomainError("ROUTING_EXECUTOR_CONFLICT", 409)
                rejected = rows(
                    db,
                    "SELECT COALESCE(json_extract(e.payload_json,'$.decision.executor'),"
                    "json_extract(x.arguments_json,'$.executor'),'native') AS executor,"
                    "COALESCE(json_extract(native_content(x.arguments_json),'$.directory'),"
                    "json_extract(native_content(x.arguments_json),'$.target.directory')) AS directory "
                    "FROM tool_calls x JOIN messages m ON m.id=x.result_message_id "
                    "LEFT JOIN events e ON e.event_key='routing:'||x.idempotency_key "
                    "WHERE x.turn_id=? AND x.tool_name='delegate' AND x.state='failed' AND "
                    "CASE WHEN json_valid(json_extract(native_content(m.content_json),'$.text')) THEN "
                    "json_extract(json_extract(native_content(m.content_json),'$.text'),'$.error') END "
                    "IN ('INVALID_EXECUTION_DIRECTORY','EXECUTION_DIRECTORY_UNAVAILABLE',"
                    "'TASK_TARGET_REVIEW_REQUIRED')",
                    (source_turn_id,),
                )
                if rejected:
                    source = row(
                        db,
                        "SELECT * FROM messages WHERE turn_id=? AND conversation_id=? "
                        "AND role='user' AND deleted_ms IS NULL ORDER BY rowid LIMIT 1",
                        (source_turn_id, cid),
                    )
                    source = task_user_request(db, source) if source else None
                    text = json.loads(source["content_json"]).get("text", "") if source else ""
                    if not (
                        executor == "native"
                        and automatic_task_directory(target)
                        and source is not None
                        and all(
                            item["executor"] == "native"
                            and not source_quote(text, item["directory"])
                            for item in rejected
                        )
                    ):
                        raise DomainError("TASK_TARGET_REVIEW_REQUIRED", 409)
                for steering in rows(
                    db,
                    "SELECT arguments_json FROM tool_calls WHERE turn_id=? "
                    "AND tool_name='task_steer' AND state='succeeded'",
                    (source_turn_id,),
                ):
                    previous_id = json.loads(steering["arguments_json"])["taskId"]
                    previous = row(
                        db,
                        "SELECT intent_json FROM tasks WHERE id=? AND owner_id=?",
                        (previous_id, owner),
                    )
                    old_target = json.loads(previous["intent_json"])["target"] if previous else {}
                    same_project = (
                        target.get("kind") == "project"
                        and target.get("projectId")
                        and target.get("projectId") == old_target.get("projectId")
                        and not target.get("workspaceId")
                    )
                    if (
                        previous_id in goal
                        or (same_project and not independent_project_outcome)
                        or any(
                            target.get(key) and target.get(key) == old_target.get(key)
                            for key in ("workspaceId", "sessionId", "directory")
                        )
                    ):
                        raise DomainError("TASK_CONTINUATION_ALREADY_REQUESTED", 409)
            path_key = {"new_session": "directory", "new_project": "baseDir"}.get(target["kind"])
            if path_key and path_key in target:
                directory = target[path_key]
                if (
                    not isinstance(directory, str)
                    or not directory
                    or not Path(directory).is_absolute()
                ):
                    raise DomainError("INVALID_EXECUTION_DIRECTORY")
                try:
                    available = Path(directory).is_dir()
                except (OSError, ValueError):
                    available = False
                if not available:
                    raise DomainError("EXECUTION_DIRECTORY_UNAVAILABLE")
            parent, depth = None, 0
            if parent_task_id:
                parent = row(
                    db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (parent_task_id, owner)
                )
                if not parent or parent["state"] != "running":
                    raise DomainError("PARENT_TASK_NOT_RUNNING", 409)
                depth = json.loads(parent["budget_json"])["depth"] + 1
                spec["parentTaskRevision"] = parent["revision"]
            if self.max_depth and depth > self.max_depth:
                raise DomainError("TASK_DEPTH_EXCEEDED", 409)
            if parent:
                active = db.execute(
                    "SELECT COUNT(*) FROM tasks WHERE parent_task_id=? AND state NOT IN "
                    "('succeeded','failed','cancelled','interrupted')",
                    (parent["id"],),
                ).fetchone()[0]
                if self.max_children and active >= self.max_children:
                    raise DomainError("TASK_CONCURRENCY_EXCEEDED", 409)
            standalone_child = standalone_branch = None
            if standalone:
                standalone_child, standalone_branch = identity(), identity()
                db.execute("INSERT OR IGNORE INTO owner_versions(owner_id) VALUES(?)", (owner,))
                db.execute(
                    "INSERT INTO conversations(id,owner_id,title,created_ms,updated_ms) VALUES(?,?,?,?,?)",
                    (standalone_child, owner, (title or goal or "Roami")[:100], now_ms(), now_ms()),
                )
                db.execute(
                    "INSERT INTO branches(id,conversation_id,parent_branch_id,fork_message_id,created_ms) VALUES(?,?,NULL,NULL,?)",
                    (standalone_branch, standalone_child, now_ms()),
                )
                db.execute(
                    "UPDATE conversations SET active_branch_id=? WHERE id=?",
                    (standalone_branch, standalone_child),
                )
                origin_cid, origin_branch_id = standalone_child, standalone_branch
                # Insert as pending first so updating to completed after register_native_session
                # emits message.committed in seq order after session.created.
                # Blank standalone sessions anchor on a hidden user message so the chat starts empty
                # while keeping the task's origin_message_id contract intact for subsequent steering.
                mid = message(
                    db,
                    standalone_child,
                    standalone_branch,
                    "user",
                    {"text": "", "hidden": True}
                    if idle_standalone
                    else {"text": goal, "displayText": goal},
                    status="pending",
                )
                origin = row(db, "SELECT * FROM messages WHERE id=?", (mid,))
                transcript = []
            else:
                origin_cid, origin_branch_id = cid, c["active_branch_id"]
                transcript = history(db, origin_branch_id)
                origin = next(
                    (
                        m
                        for m in reversed(transcript)
                        if m["role"] == "user"
                        and (not origin_message_id or m["id"] == origin_message_id)
                    ),
                    None,
                )
                if record_intent:
                    mid = message(
                        db, origin_cid, origin_branch_id, "user", {"text": goal, "taskIntent": True}
                    )
                    origin = row(db, "SELECT * FROM messages WHERE id=?", (mid,))
                    event(db, origin_cid, "task.intent", {"messageId": mid}, message_id=mid)
                if not origin:
                    raise DomainError("TASK_REQUIRES_ORIGIN_MESSAGE", 409)
            if source_turn_id and not parent_task_id:
                source_turn = row(db, "SELECT * FROM turns WHERE id=?", (source_turn_id,))
                if unresolved_repeated_requests(db, dict(source_turn, owner_id=owner), origin):
                    raise DomainError("TASK_FAILURE_REVIEW_REQUIRED", 409)
                previous = rows(
                    db,
                    "SELECT * FROM tasks WHERE owner_id=? AND origin_conversation_id=? "
                    "AND origin_message_id=? AND parent_task_id IS NULL ORDER BY created_ms DESC",
                    (owner, cid, origin["id"]),
                )
                for existing in previous:
                    intent = json.loads(existing["intent_json"])
                    if (
                        intent.get("goal", "").strip() == goal.strip()
                        and intent.get("target") == target
                    ):
                        # A new tool-call ID must not duplicate an already admitted assignment.
                        return admitted(db, existing)
                unknown = any(
                    row(
                        db,
                        "SELECT id FROM task_attempts WHERE task_id=? AND "
                        "(state='unknown' OR json_extract(result_json,'$.outcomeKnown')=0) LIMIT 1",
                        (t["id"],),
                    )
                    for t in previous
                )
                unresolved_setup = any(
                    json.loads(t["intent_json"]).get("target") == target
                    and t["state"] == "failed"
                    and row(
                        db,
                        "SELECT id FROM task_attempts WHERE task_id=? AND "
                        "json_extract(result_json,'$.summary') IN "
                        "('MODEL_HTTP_401','MODEL_HTTP_403','NATIVE_WORKSPACE_UNAVAILABLE',"
                        "'PROJECT_PROVISION_UNAVAILABLE','WORKSPACE_STALE','UNKNOWN_WORKSPACE',"
                        "'WORKSPACE_PROJECT_MISMATCH','WORKSPACE_PREPARATION_FAILED',"
                        "'UNKNOWN_PROJECT','PROJECT_CATALOG_UNAVAILABLE','PROJECT_HAS_NO_GIT',"
                        "'INVALID_PROJECT_DIRECTORY','INVALID_WORKSPACE_TARGET','WORKSPACE_BUSY',"
                        "'INVALID_EXECUTION_DIRECTORY','EXECUTION_DIRECTORY_UNAVAILABLE') "
                        "ORDER BY task_revision DESC,attempt_no DESC LIMIT 1",
                        (t["id"],),
                    )
                    for t in previous
                )
                if unknown or unresolved_setup:
                    raise DomainError("TASK_FAILURE_REVIEW_REQUIRED", 409)
            fork_point = None
            if from_message_id:
                fork_point = next((m for m in transcript if m["id"] == from_message_id), None)
                if (
                    not fork_point
                    or fork_point["role"] != "assistant"
                    or fork_point["status"] != "completed"
                    or json.loads(fork_point["content_json"]).get("tool_calls")
                    or (
                        fork_point["turn_id"]
                        and not row(
                            db,
                            "SELECT id FROM turns WHERE id=? AND state='completed'",
                            (fork_point["turn_id"],),
                        )
                    )
                ):
                    raise DomainError("FORK_REQUIRES_COMPLETED_ROUND", 409)
            tid, rid = identity(), identity()
            db.execute(
                "INSERT INTO tasks(id,owner_id,origin_conversation_id,origin_branch_id,origin_message_id,"
                "parent_task_id,intent_json,state,budget_json,created_ms,updated_ms) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
                (
                    tid,
                    owner,
                    origin_cid,
                    origin_branch_id,
                    origin["id"],
                    parent_task_id,
                    encoded(task_spec),
                    "succeeded" if idle_standalone else "queued",
                    encoded(
                        {
                            "depth": depth,
                            "maxTurns": 0,
                            "timeoutMs": 0,
                            "deadlineMs": json.loads(parent["budget_json"]).get("deadlineMs", 0)
                            if parent
                            else 0,
                        }
                    ),
                    now_ms(),
                    now_ms(),
                ),
            )
            branch_id = None
            if executor == "native":
                if standalone:
                    child, branch_id = standalone_child, standalone_branch
                    session = register_native_session(db, tid, child, branch_id)
                    resolved_startup = startup_prompt.replace(
                        "{{SESSION}}", "roami:" + session["id"]
                    ).strip()
                    if resolved_startup:
                        if idle_standalone:
                            task_spec["pendingStartupPrompt"] = resolved_startup
                            db.execute(
                                "UPDATE tasks SET intent_json=? WHERE id=?",
                                (encoded(task_spec), tid),
                            )
                        else:
                            db.execute(
                                "UPDATE messages SET content_json=? WHERE id=?",
                                (
                                    encoded(
                                        {"text": compose_startup_prompt(goal, resolved_startup)}
                                    ),
                                    origin["id"],
                                ),
                            )
                    db.execute("UPDATE messages SET status='completed' WHERE id=?", (origin["id"],))
                else:
                    if instance_id:
                        from roami_agent.storage.member_instances import native_task_instance

                        instance = native_task_instance(db, owner, origin_cid, instance_id, key)
                        if instance["task_id"] is not None:
                            raise DomainError("MEMBER_INSTANCE_BINDING_CONFLICT", 409)
                        child, branch_id = instance["conversation_id"], instance["branch_id"]
                    else:
                        child, branch_id = identity(), identity()
                        db.execute(
                            "INSERT INTO conversations(id,owner_id,title,created_ms,updated_ms) VALUES(?,?,?,?,?)",
                            (child, owner, "Task: " + goal[:100], now_ms(), now_ms()),
                        )
                        db.execute(
                            "INSERT INTO branches(id,conversation_id,parent_branch_id,fork_message_id,created_ms) VALUES(?,?,?,?,?)",
                            (
                                branch_id,
                                child,
                                fork_point["branch_id"] if fork_point else None,
                                from_message_id,
                                now_ms(),
                            ),
                        )
                        db.execute(
                            "UPDATE conversations SET active_branch_id=? WHERE id=?",
                            (branch_id, child),
                        )
                    register_native_session(db, tid, child, branch_id)
                    source_content = json.loads(origin["content_json"])
                    resource_only = (spec.get("target") or {}).get("resourceOnly")
                    child_content = {"text": goal}
                    if not fork_point or resource_only:
                        seed = (
                            "Original user request (defines the requested facts and scope):\n"
                            + source_content.get("text", "")
                            + "\n\nDelegated goal (context only; do not broaden or change the original request):\n"
                            + goal
                        )
                        child_content["text"] = seed
                        if not resource_only:
                            child_content.update(
                                text=seed
                                + "\n\nComplete only the delegated part. Original user contracts override conflicting "
                                "coordinator interpretations. If the user supplied an output schema, keep its "
                                "exact fields/types; extra factual metadata belongs in a requested report unless "
                                "the user allowed extensions. Coordinator-added formulas or checks are proposals, "
                                "not user requirements.",
                                displayText=goal,
                            )
                    if source_content.get("attachments"):
                        child_content["attachments"] = source_content["attachments"]
                    message(db, child, branch_id, "user", child_content)
            db.execute(
                "INSERT INTO task_attempts(id,task_id,task_revision,attempt_no,executor_kind,launch_id,"
                "state,result_json,native_branch_id,lease_epoch) VALUES(?,?,1,1,?,?,?,?,?,1)",
                (
                    rid,
                    tid,
                    "native" if executor == "native" else "cli",
                    launch_id,
                    "succeeded" if idle_standalone else "accepted",
                    encoded({"outcomeKnown": True, "inputStopped": True, "summary": ""})
                    if idle_standalone
                    else None,
                    branch_id,
                ),
            )
            if instance_id:
                changed = db.execute(
                    "UPDATE swarm_member_instances SET task_id=? WHERE id=? AND task_id IS NULL",
                    (tid, instance_id),
                )
                if changed.rowcount != 1:
                    raise DomainError("MEMBER_INSTANCE_BINDING_CONFLICT", 409)
            if not idle_standalone:
                db.execute(
                    "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                    "VALUES(?,'task.run',?,?,?,'queued',?)",
                    (identity(), tid, "run:" + rid, encoded({"runId": rid}), now_ms()),
                )
            event(
                db,
                origin_cid,
                "task.accepted",
                {"taskId": tid, "runId": rid},
                key="accepted:" + tid,
                task_id=tid,
            )
            return admitted(db, row(db, "SELECT * FROM tasks WHERE id=?", (tid,)))

        return await self.db.call(write, write=True)

    @staticmethod
    def _view(db, task):
        native = row(
            db, "SELECT id,conversation_id FROM native_sessions WHERE task_id=?", (task["id"],)
        )
        task["nativeSession"] = (
            {"id": native["id"], "conversationId": native["conversation_id"]} if native else None
        )
        task["sessionClosure"] = session_closure(db, task["id"])
        target = json.loads(task.get("target_json") or "null") or json.loads(
            task["intent_json"]
        ).get("target", {})
        task["projectId"] = target.get("projectId")
        task["latestAttempt"] = row(
            db,
            "SELECT id AS runId,state,session_id AS sessionId,agent_conversation_id AS agentConversationId,executor_kind AS executorKind,result_json AS inspectionResultJson,"
            "CASE WHEN task_revision=? AND json_valid(result_json) THEN CASE "
            "WHEN json_type(result_json,'$.summary')='text' THEN substr(json_extract(result_json,'$.summary'),1,240) END END AS summary "
            "FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
            (task["revision"], task["id"]),
        )
        if task["latestAttempt"]:
            result_json = task["latestAttempt"].pop("inspectionResultJson")
            result = json.loads(result_json) if result_json else {}
            if result_json:
                receipt = receipt_for_run(db, task["id"], task["latestAttempt"]["runId"])
                if receipt:
                    task["latestAttempt"]["executionReceipt"] = receipt
            task["latestAttempt"]["outcomeKnown"] = result.get(
                "outcomeKnown", False if task["latestAttempt"]["state"] == "unknown" else None
            )
            task["latestAttempt"]["stopConfirmed"] = result.get("inputStopped") is True or (
                task["latestAttempt"]["state"] in {"succeeded", "failed", "cancelled"}
                and bool(result)
                and result.get("outcomeKnown") is not False
                and result.get("inputStopped") is not False
            )
            if task["state"] == "running" and task["latestAttempt"]["state"] == "running":
                code = native_interaction_code(
                    db, task["id"], task["latestAttempt"]["runId"], task["revision"]
                )
                if code:
                    task["latestAttempt"]["interactionCode"] = code
            if task["latestAttempt"]["state"] == "unknown":
                observation = row(
                    db,
                    "SELECT payload_json FROM events WHERE task_id=? "
                    "AND kind='task.observation_unknown' AND json_extract(payload_json,'$.runId')=? "
                    "ORDER BY id DESC LIMIT 1",
                    (task["id"], task["latestAttempt"]["runId"]),
                )
                if observation:
                    task["latestAttempt"]["observationErrorCode"] = json.loads(
                        observation["payload_json"]
                    ).get("errorCode")
                run = row(
                    db,
                    "SELECT * FROM task_attempts WHERE id=?",
                    (task["latestAttempt"]["runId"],),
                )
                task["latestAttempt"]["navigationRecoveryAvailable"] = bool(
                    stopped_navigation(db, task, run)
                )
                if task["latestAttempt"]["navigationRecoveryAvailable"]:
                    task["latestAttempt"]["recovery"] = (
                        "This outcome is unknown; previous assistant success claims are not verification. "
                        "For a new user lookup request, continue this original task with task_steer "
                        "at its current revision and retrieve sources again. Status, old reports and "
                        "remembered quotas are not fresh lookup evidence."
                    )
            preparation = row(
                db,
                "SELECT payload_json FROM events WHERE event_key=?",
                ("workspace:" + task["latestAttempt"]["runId"],),
            )
            if preparation:
                task["latestAttempt"]["workspace"] = json.loads(preparation["payload_json"])[
                    "workspace"
                ]
        return task

    async def conversation(self, owner, task_id, run_id=None):
        def read(db):
            task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
            if not task:
                raise DomainError("TASK_NOT_FOUND", 404)
            owned(db, owner, task["origin_conversation_id"])
            if task["origin_message_id"] not in {
                m["id"] for m in history(db, task["origin_branch_id"])
            }:
                raise DomainError("TASK_SOURCE_FORGOTTEN", 404)
            run = row(
                db,
                "SELECT a.*,b.conversation_id FROM task_attempts a "
                "JOIN branches b ON b.id=a.native_branch_id WHERE a.task_id=? "
                + ("AND a.id=? " if run_id else "")
                + "ORDER BY a.attempt_no DESC LIMIT 1",
                (task_id, run_id) if run_id else (task_id,),
            )
            if not run:
                raise DomainError("TASK_CONVERSATION_NOT_FOUND", 404)
            conversation = owned(db, owner, run["conversation_id"])
            started = row(
                db,
                "SELECT turn_id FROM events WHERE task_id=? AND kind IN ('task.started','task.preparing') "
                "AND json_extract(payload_json,'$.runId')=? ORDER BY id LIMIT 1",
                (task_id, run["id"]),
            )
            turn_id = started["turn_id"] if started else None
            return {
                "conversation": conversation,
                "branchId": run["native_branch_id"],
                "messages": [
                    dict(m, content=json.loads(m["content_json"]))
                    for m in history(db, run["native_branch_id"])
                    if m["role"] in {"user", "assistant"} and turn_id and m["turn_id"] == turn_id
                ],
                "turns": [],
                "activities": [],
                "snapshotCursor": 0,
            }

        return await self.db.call(read)

    async def activities(self, owner, task_id, activity_id=None):
        def read(db):
            task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
            if not task:
                raise DomainError("TASK_NOT_FOUND", 404)
            cid, branch = task["origin_conversation_id"], task["origin_branch_id"]
            owned(db, owner, cid)
            if activity_id:
                return activity_payload(db, owner, cid, activity_id, branch, task_id=task_id)
            return conversation_activity(db, cid, history(db, branch), task_id=task_id)

        return await self.db.call(read)

    async def get(self, owner, task_id):
        def read(db):
            task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
            if not task:
                raise DomainError("TASK_NOT_FOUND", 404)
            attempts = rows(
                db,
                "SELECT id,attempt_no AS attemptNo,task_revision AS revision,state,session_id AS sessionId,agent_conversation_id AS agentConversationId,started_ms AS startedMs,finished_ms AS finishedMs,native_branch_id,result_json FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 21",
                (task_id,),
            )
            for attempt in attempts:
                attempt["hasConversation"] = bool(attempt.pop("native_branch_id"))
                result_json = attempt.pop("result_json")
                attempt["result"] = json.loads(result_json) if result_json else None
                attempt["progress"] = reported_progress(db, task_id, attempt["id"])
                if diagnostic := tool_diagnostic(db, task_id, attempt["id"], attempt["revision"]):
                    attempt["toolDiagnostic"] = diagnostic
            children = rows(
                db,
                "SELECT * FROM tasks WHERE parent_task_id=? AND owner_id=? ORDER BY created_ms DESC LIMIT 101",
                (task_id, owner),
            )
            verdict = row(
                db,
                "SELECT payload_json FROM events WHERE task_id=? "
                "AND kind IN ('task.succeeded','task.failed','task.waiting_user','task.cancelled','task.interrupted') "
                "ORDER BY id DESC LIMIT 1",
                (task_id,),
            )
            payload = json.loads(verdict["payload_json"]) if verdict else {}
            outcome = None
            if (
                payload.get("taskRevision") == task["revision"]
                and attempts
                and payload.get("runId") == attempts[0]["id"]
            ):
                result = payload.get("result", {})
                outcome = {"state": task["state"], "errorCode": result.get("errorCode")}
            return {
                "outcome": outcome,
                "task": self._view(db, task),
                "steering": self.revisions._receipt(steering)
                if (
                    steering := row(
                        db,
                        "SELECT * FROM jobs WHERE aggregate_id=? AND kind='task.steer' ORDER BY rowid DESC LIMIT 1",
                        (task_id,),
                    )
                )
                else None,
                "sessionClosure": session_closure(db, task_id),
                "attempts": attempts[:20],
                "attemptsTruncated": len(attempts) > 20,
                "children": [self._view(db, child) for child in children[:100]],
                "childrenTruncated": len(children) > 100,
            }

        detail = await self.db.call(read)
        if self.deliverables:
            detail["delivery"] = await self.deliverables.collect(owner, detail)
        return detail

    async def page(self, owner, cid=None, *, before=None, limit=20, state_filter="all"):
        from roami_agent.dispatch.task_list import task_page

        return await self.db.call(
            lambda db: task_page(
                db, owner, cid, before=before, limit=limit, state_filter=state_filter
            )
        )

    async def list(self, owner, cid=None, *, for_model=False, task_id=None, exclude_task_ids=()):
        def read(db):
            if cid:
                owned(db, owner, cid)
            tasks = rows(
                db,
                "SELECT * FROM tasks WHERE owner_id=?"
                + (" AND origin_conversation_id=?" if cid else "")
                + (" AND id=?" if task_id else "")
                + (" AND id NOT IN (SELECT value FROM json_each(?))" if exclude_task_ids else "")
                + " ORDER BY created_ms DESC LIMIT 200",
                (
                    owner,
                    *((cid,) if cid else ()),
                    *((task_id,) if task_id else ()),
                    *((encoded(list(exclude_task_ids)),) if exclude_task_ids else ()),
                ),
            )
            tasks = [self._view(db, task) for task in tasks]
            return model_task_projection(db, owner, tasks) if for_model else tasks

        return await self.db.call(read)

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

    async def cancel(self, owner, task_id, *, expected_revision=None):
        return await self.db.call(
            lambda db: self.cancel_in_transaction(
                db, owner, task_id, expected_revision=expected_revision
            ),
            write=True,
        )

    @staticmethod
    def cancel_in_transaction(db, owner, task_id, *, expected_revision=None):
        if expected_revision is not None:
            current = row(
                db, "SELECT revision FROM tasks WHERE id=? AND owner_id=?", (task_id, owner)
            )
            if not current or current["revision"] != expected_revision:
                raise DomainError("TASK_REVISION_CHANGED", 409)
        result = request_task_cancellation(db, owner, task_id)
        pending = rows(
            db,
            "WITH RECURSIVE tree(id) AS (SELECT ? UNION SELECT t.id FROM tasks t JOIN tree ON t.parent_task_id=tree.id) SELECT * FROM jobs WHERE kind='task.steer' AND aggregate_id IN (SELECT id FROM tree) AND state='queued'",
            (task_id,),
        )
        for job in pending:
            payload = json.loads(job["payload_json"])
            payload["status"] = "cancelled"
            db.execute(
                "UPDATE jobs SET state='done',payload_json=? WHERE id=?",
                (encoded(payload), job["id"]),
            )
            task = row(
                db,
                "SELECT origin_conversation_id FROM tasks WHERE id=?",
                (job["aggregate_id"],),
            )
            event(
                db,
                task["origin_conversation_id"],
                "task.steer_cancelled",
                {"taskId": job["aggregate_id"], "operationId": job["id"]},
                task_id=job["aggregate_id"],
            )
        return result
