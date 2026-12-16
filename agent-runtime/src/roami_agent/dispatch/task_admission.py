"""Task admission validation, idempotency lookup, and dispatch guards."""

import json
from pathlib import Path

from roami_agent.executors.task_directory import automatic_task_directory
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import is_executor
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import row, rows
from roami_agent.storage.native_session_files import SESSION_ID
from roami_agent.storage.request_quotes import source_quote
from roami_agent.storage.task_continuation import (
    continuation_candidates,
    unresolved_repeated_requests,
)
from roami_agent.storage.task_request import task_user_request


def validate_and_build_spec(
    goal,
    *,
    key,
    parent_task_id,
    executor,
    model,
    free_only,
    target,
    from_message_id,
    origin_message_id,
    record_intent,
    source_turn_id,
    source_assistant_message_id,
    routing_decision,
    title,
    member_instance_id,
    resolve_member_instance,
    standalone,
    startup_prompt,
    session_id=None,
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
        or (
            session_id is not None
            and (
                not standalone
                or executor != "native"
                or not isinstance(session_id, str)
                or not SESSION_ID.fullmatch(session_id)
            )
        )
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
        target = {k: v for k, v in target.items() if k != "directory"}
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
    if session_id is not None:
        spec["sessionId"] = session_id
    if routing_decision is not None:
        spec["routingDecision"] = routing_decision
    if source_turn_id or source_assistant_message_id:
        spec.update(
            sourceTurnId=source_turn_id,
            sourceAssistantMessageId=source_assistant_message_id,
        )
    return target, spec, title, idle_standalone


def validate_source_turn(db, owner, cid, source_turn_id, source_assistant_message_id):
    if not (source_turn_id or source_assistant_message_id):
        return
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


def lookup_idempotent_task(db, owner, cid, launch_id, task_spec, *, standalone):
    attempt = row(db, "SELECT * FROM task_attempts WHERE launch_id=?", (launch_id,))
    if not attempt:
        return None
    task = row(db, "SELECT * FROM tasks WHERE id=?", (attempt["task_id"],))
    stored_spec = json.loads(task["intent_json"])
    stored_spec = dict(stored_spec.get("initialIntent", stored_spec))
    stored_spec.pop("parentTaskRevision", None)
    stored_spec.pop("pendingStartupPrompt", None)
    owner_matches = (
        task["owner_id"] == owner if standalone else task["origin_conversation_id"] == cid
    )
    if stored_spec != task_spec or not owner_matches:
        raise DomainError("TASK_KEY_CONFLICT", 409)
    return task


def check_turn_dispatch_guards(
    db,
    owner,
    cid,
    source_turn_id,
    goal,
    target,
    *,
    executor,
    parent_task_id,
    from_message_id,
    independent_project_outcome,
):
    if (
        source_turn_id
        and not parent_task_id
        and not from_message_id
        and continuation_candidates(db, owner, cid, source_turn_id, target)
    ):
        raise DomainError("TASK_CONTINUATION_REQUIRED", 409)
    if not source_turn_id:
        return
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
                item["executor"] == "native" and not source_quote(text, item["directory"])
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
                target.get(k) and target.get(k) == old_target.get(k)
                for k in ("workspaceId", "sessionId", "directory")
            )
        ):
            raise DomainError("TASK_CONTINUATION_ALREADY_REQUESTED", 409)


def validate_execution_directory(target):
    path_key = {"new_session": "directory", "new_project": "baseDir"}.get(target["kind"])
    if not (path_key and path_key in target):
        return
    directory = target[path_key]
    if not isinstance(directory, str) or not directory or not Path(directory).is_absolute():
        raise DomainError("INVALID_EXECUTION_DIRECTORY")
    try:
        available = Path(directory).is_dir()
    except (OSError, ValueError):
        available = False
    if not available:
        raise DomainError("EXECUTION_DIRECTORY_UNAVAILABLE")


def resolve_parent_budget(db, owner, parent_task_id, *, max_depth, max_children):
    parent, depth = None, 0
    if parent_task_id:
        parent = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (parent_task_id, owner))
        if not parent or parent["state"] != "running":
            raise DomainError("PARENT_TASK_NOT_RUNNING", 409)
        depth = json.loads(parent["budget_json"])["depth"] + 1
    if max_depth and depth > max_depth:
        raise DomainError("TASK_DEPTH_EXCEEDED", 409)
    if parent:
        active = db.execute(
            "SELECT COUNT(*) FROM tasks WHERE parent_task_id=? AND state NOT IN "
            "('succeeded','failed','cancelled','interrupted')",
            (parent["id"],),
        ).fetchone()[0]
        if max_children and active >= max_children:
            raise DomainError("TASK_CONCURRENCY_EXCEEDED", 409)
    return parent, depth


def check_origin_failure_guards(db, owner, cid, source_turn_id, origin, goal, target):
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
        if intent.get("goal", "").strip() == goal.strip() and intent.get("target") == target:
            # A new tool-call ID must not duplicate an already admitted assignment.
            return existing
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
    return None


def resolve_fork_point(db, transcript, from_message_id):
    if not from_message_id:
        return None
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
    return fork_point
