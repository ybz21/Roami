"""Task creation, standalone origin setup, and native branch provisioning."""

import json

from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.dispatch.task_admission import (
    check_origin_failure_guards,
    check_turn_dispatch_guards,
    lookup_idempotent_task,
    resolve_fork_point,
    resolve_parent_budget,
    validate_and_build_spec,
    validate_execution_directory,
    validate_source_turn,
)
from roami_agent.dispatch.task_revisions import compose_startup_prompt
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row
from roami_agent.storage.native_session_registry import register as register_native_session
from roami_agent.storage.transcript_repository import history, message, owned


def _create_standalone_origin(db, owner, title, goal, *, idle_standalone):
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
    # Insert as pending first so updating to completed after register_native_session
    # emits message.committed in seq order after session.created.
    # Blank standalone sessions anchor on a hidden user message so the chat starts empty
    # while keeping the task's origin_message_id contract intact for subsequent steering.
    mid = message(
        db,
        standalone_child,
        standalone_branch,
        "user",
        {"text": "", "hidden": True} if idle_standalone else {"text": goal, "displayText": goal},
        status="pending",
    )
    origin = row(db, "SELECT * FROM messages WHERE id=?", (mid,))
    return standalone_child, standalone_branch, origin


def _resolve_conversation_origin(db, cid, branch_id, origin_message_id, goal, *, record_intent):
    transcript = history(db, branch_id)
    origin = next(
        (
            m
            for m in reversed(transcript)
            if m["role"] == "user" and (not origin_message_id or m["id"] == origin_message_id)
        ),
        None,
    )
    if record_intent:
        mid = message(db, cid, branch_id, "user", {"text": goal, "taskIntent": True})
        origin = row(db, "SELECT * FROM messages WHERE id=?", (mid,))
        event(db, cid, "task.intent", {"messageId": mid}, message_id=mid)
    if not origin:
        raise DomainError("TASK_REQUIRES_ORIGIN_MESSAGE", 409)
    return origin, transcript


def _provision_native_branch(
    db,
    *,
    owner,
    tid,
    origin_cid,
    origin,
    goal,
    key,
    spec,
    task_spec,
    standalone,
    idle_standalone,
    startup_prompt,
    session_id,
    standalone_child,
    standalone_branch,
    instance_id,
    fork_point,
    from_message_id,
):
    if standalone:
        child, branch_id = standalone_child, standalone_branch
        session = register_native_session(db, tid, child, branch_id, session_id=session_id)
        resolved_startup = startup_prompt.replace("{{SESSION}}", "roami:" + session["id"]).strip()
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
                        encoded({"text": compose_startup_prompt(goal, resolved_startup)}),
                        origin["id"],
                    ),
                )
        db.execute("UPDATE messages SET status='completed' WHERE id=?", (origin["id"],))
        return branch_id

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
    return branch_id


class TaskCreationMixin:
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
        session_id=None,
    ):
        target, spec, title, idle_standalone = validate_and_build_spec(
            goal,
            key=key,
            parent_task_id=parent_task_id,
            executor=executor,
            model=model,
            free_only=free_only,
            target=target,
            from_message_id=from_message_id,
            origin_message_id=origin_message_id,
            record_intent=record_intent,
            source_turn_id=source_turn_id,
            source_assistant_message_id=source_assistant_message_id,
            routing_decision=routing_decision,
            title=title,
            member_instance_id=member_instance_id,
            resolve_member_instance=resolve_member_instance,
            standalone=standalone,
            startup_prompt=startup_prompt,
            session_id=session_id,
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
            validate_source_turn(db, owner, cid, source_turn_id, source_assistant_message_id)
            launch_id = "task:" + owner + ":" + key
            existing = lookup_idempotent_task(
                db, owner, cid, launch_id, task_spec, standalone=standalone
            )
            if existing is not None:
                return admitted(db, existing)
            check_turn_dispatch_guards(
                db,
                owner,
                cid,
                source_turn_id,
                goal,
                target,
                executor=executor,
                parent_task_id=parent_task_id,
                from_message_id=from_message_id,
                independent_project_outcome=independent_project_outcome,
            )
            validate_execution_directory(target)
            parent, depth = resolve_parent_budget(
                db,
                owner,
                parent_task_id,
                max_depth=self.max_depth,
                max_children=self.max_children,
            )
            if parent:
                spec["parentTaskRevision"] = parent["revision"]
            standalone_child = standalone_branch = None
            if standalone:
                standalone_child, standalone_branch, origin = _create_standalone_origin(
                    db, owner, title, goal, idle_standalone=idle_standalone
                )
                origin_cid, origin_branch_id = standalone_child, standalone_branch
                transcript = []
            else:
                origin_cid, origin_branch_id = cid, c["active_branch_id"]
                origin, transcript = _resolve_conversation_origin(
                    db,
                    origin_cid,
                    origin_branch_id,
                    origin_message_id,
                    goal,
                    record_intent=record_intent,
                )
            if source_turn_id and not parent_task_id:
                duplicate = check_origin_failure_guards(
                    db, owner, cid, source_turn_id, origin, goal, target
                )
                if duplicate is not None:
                    return admitted(db, duplicate)
            fork_point = resolve_fork_point(db, transcript, from_message_id)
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
                branch_id = _provision_native_branch(
                    db,
                    owner=owner,
                    tid=tid,
                    origin_cid=origin_cid,
                    origin=origin,
                    goal=goal,
                    key=key,
                    spec=spec,
                    task_spec=task_spec,
                    standalone=standalone,
                    idle_standalone=idle_standalone,
                    startup_prompt=startup_prompt,
                    session_id=session_id,
                    standalone_child=standalone_child,
                    standalone_branch=standalone_branch,
                    instance_id=instance_id,
                    fork_point=fork_point,
                    from_message_id=from_message_id,
                )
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
