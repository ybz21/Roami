"""Persistent role identities and immutable requests for each execution revision."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import is_executor
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.swarm_provider import provider_summary as public_provider_summary
from roami_agent.storage.database import row, rows

MEMBER_MODEL_JOB = "swarm.member.select_model"
WORKING_CHAT_STATES = {"queued", "preparing", "running", "verifying", "cancelling"}
OFFLINE_CHAT_STATES = {"blocked", "unknown", "failed", "interrupted"}


def member_chat_state(member, item=None):
    if member.get("retiredAtMs") is not None or member.get("retired_ms") is not None:
        return "retired"
    state = item["state"] if item else "unassigned"
    if state in WORKING_CHAT_STATES:
        return "working"
    if (
        bool(member.get("intakePaused") or member.get("intake_paused"))
        or state in OFFLINE_CHAT_STATES
    ):
        return "offline"
    return "idle"


def selection_status(job):
    value = json.loads(job["payload_json"])
    spec = value["request"]
    return {
        "commandKey": spec["commandKey"],
        "memberId": value["memberId"],
        "taskId": spec["taskId"],
        "model": spec["model"],
        "state": "unconfirmed"
        if value.get("reconciliationRequired")
        else {"queued": "pending", "done": "applied", "failed": "rejected"}[job["state"]],
        **({"reason": value["reason"]} if value.get("reason") else {}),
    }


def pending_member_model_selection(db, task_id):
    return row(
        db,
        "SELECT id FROM jobs WHERE kind=? AND aggregate_id=? AND "
        "(state='queued' OR (state='failed' AND json_extract(payload_json,'$.reconciliationRequired')=1))",
        (MEMBER_MODEL_JOB, task_id),
    )


def require_member_model_settled(db, task_id):
    if pending_member_model_selection(db, task_id):
        raise DomainError("SWARM_MEMBER_MODEL_SELECTION_PENDING", 409)


def member_for_plan(db, group, name, executor, duty, member_id=None, *, model=None):
    if (
        not isinstance(name, str)
        or not name.strip()
        or len(name.strip()) > 80
        or name.strip().casefold() in {"main", "leader"}
        or not isinstance(executor, str)
        or not is_executor(executor)
        or not isinstance(duty, str)
        or not duty.strip()
        or len(duty) > 8000
        or model is not None
        and (not isinstance(model, str) or not model.strip() or len(model.strip()) > 300)
    ):
        raise DomainError("INVALID_SWARM_MEMBER")
    name = name.strip()
    model = model.strip() if isinstance(model, str) else None
    member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=? AND name=?", (group["id"], name))
    if member_id and (not member or member["id"] != member_id):
        raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
    if member:
        if member["retired_ms"] is not None:
            raise DomainError("SWARM_MEMBER_RETIRED", 409)
        if member["executor"] != executor:
            raise DomainError("SWARM_MEMBER_EXECUTOR_CONFLICT", 409)
        from roami_agent.storage.member_instances import ensure_native_instance

        ensure_native_instance(db, member)
        return member
    ident = identity()
    db.execute(
        "INSERT INTO swarm_members(id,swarm_id,name,executor,model,duty,created_ms) VALUES(?,?,?,?,?,?,?)",
        (ident, group["id"], name, executor, model, duty.strip(), now_ms()),
    )
    member = row(db, "SELECT * FROM swarm_members WHERE id=?", (ident,))
    from roami_agent.storage.member_instances import ensure_native_instance

    ensure_native_instance(db, member)
    return member


def provider_summary(db, member):
    provider = row(
        db,
        "SELECT generation,session_id AS sessionId,executor,model,launch_key AS launchKey FROM swarm_member_provider_generations WHERE member_id=? AND generation=?",
        (member["id"], member["execution_generation"]),
    )
    return public_provider_summary(provider, member)


def member_list(db, sid, work):
    from roami_agent.storage.member_instances import instance_summaries

    instances = instance_summaries(db, sid)
    by_id = {item["id"]: item for item in work}
    members = rows(
        db,
        "SELECT m.id,m.swarm_id,m.name,m.executor,m.model,m.execution_generation,m.created_ms,m.legacy,m.retired_ms AS retiredAtMs,m.intake_paused AS intakePaused,substr(m.duty,1,200) AS dutyPreview,b.work_id AS workId,(SELECT COUNT(*) FROM swarm_member_rounds r WHERE r.member_id=m.id) AS roundCount "
        "FROM swarm_members m LEFT JOIN swarm_member_work b ON b.member_id=m.id AND b.work_id=m.current_work_id WHERE m.swarm_id=? ORDER BY m.rowid",
        (sid,),
    )
    for member in members:
        item = by_id.get(member["workId"])
        member.update(
            intakePaused=bool(member["intakePaused"]),
            taskId=item["task_id"] if item else None,
            taskRevision=item["revision"] if item else None,
            state=item["state"] if item else "unassigned",
            chatState=member_chat_state(member, item),
            memoryPath="members/" + member["id"] + "/memory.md",
            instance=instances.get(member["id"]),
            provider=provider_summary(db, member),
        )
        if item:
            selection = row(
                db,
                "SELECT * FROM jobs WHERE kind=? AND aggregate_id=? "
                "AND json_extract(payload_json,'$.memberId')=? "
                "ORDER BY (state='queued' OR json_extract(payload_json,'$.reconciliationRequired')=1) DESC,"
                "rowid DESC LIMIT 1",
                (MEMBER_MODEL_JOB, item["task_id"], member["id"]),
            )
            if selection:
                member["modelSelection"] = selection_status(selection)
            item["memberId"] = member["id"]
    return members


def managed_team_task(db, task_id):
    return (
        row(
            db,
            "WITH RECURSIVE parents(id,parent_task_id) AS ("
            "SELECT id,parent_task_id FROM tasks WHERE id=? UNION "
            "SELECT t.id,t.parent_task_id FROM tasks t JOIN parents p ON t.id=p.parent_task_id) "
            "SELECT 1 FROM parents p WHERE EXISTS "
            "(SELECT 1 FROM swarm_work_items w WHERE w.task_id=p.id) OR EXISTS "
            "(SELECT 1 FROM swarm_member_rounds r WHERE r.task_id=p.id) LIMIT 1",
            (task_id,),
        )
        is not None
    )


def require_member_intake(member):
    if member["retired_ms"] is not None:
        raise DomainError("SWARM_MEMBER_RETIRED", 409)
    if member["intake_paused"]:
        raise DomainError("SWARM_MEMBER_INTAKE_PAUSED", 409)


def require_task_member_intake(db, task_id):
    member = row(
        db,
        "WITH RECURSIVE parents(id,parent_task_id) AS ("
        "SELECT id,parent_task_id FROM tasks WHERE id=? UNION "
        "SELECT t.id,t.parent_task_id FROM tasks t JOIN parents p ON t.id=p.parent_task_id) "
        "SELECT m.retired_ms,m.intake_paused FROM parents p JOIN swarm_members m "
        "ON (m.retired_ms IS NOT NULL OR m.intake_paused=1) WHERE "
        "EXISTS (SELECT 1 FROM swarm_member_rounds r WHERE r.member_id=m.id AND r.task_id=p.id) "
        "OR EXISTS (SELECT 1 FROM swarm_work_items w WHERE w.id=m.current_work_id AND w.task_id=p.id) "
        "ORDER BY m.retired_ms IS NULL LIMIT 1",
        (task_id,),
    )
    if member:
        require_member_intake(member)


def visible_source(db, owner, message_id):
    return bool(
        row(
            db,
            "SELECT m.id FROM messages m JOIN conversations c ON c.id=m.conversation_id "
            "WHERE m.id=? AND c.owner_id=? AND c.deleted_ms IS NULL AND m.deleted_ms IS NULL AND m.status!='deleted' "
            "AND NOT EXISTS(SELECT 1 FROM context_omissions o WHERE o.owner_id=? AND o.message_id=m.id)",
            (message_id, owner, owner),
        )
    )


def round_page(db, team, member_id, before=None, limit=20, *, include_private_requests=True):
    from roami_agent.storage.swarm_evidence import evidence
    from roami_agent.storage.swarm_private_rounds import PRIVATE_VERIFICATION
    from roami_agent.storage.swarm_scopes import task_in_team
    from roami_agent.storage.swarm_state_machine import receipt_for_run

    owner = team["owner_id"]
    page = rows(
        db,
        "SELECT r.*, EXISTS(SELECT 1 FROM task_attempts a JOIN jobs j "
        "ON j.id=substr(a.launch_id,length('task-revision:')+1) "
        "WHERE a.task_id=r.task_id AND a.task_revision=r.revision AND j.kind='task.steer' "
        "AND j.aggregate_id=r.task_id AND j.state='done' "
        "AND json_extract(j.payload_json,'$.runId')=a.id "
        "AND json_extract(j.payload_json,'$.privateMemberId')=r.member_id) AS private_request "
        "FROM swarm_member_rounds r WHERE member_id=? AND (? IS NULL OR id<?) ORDER BY id DESC LIMIT ?",
        (member_id, before, before, limit + 1),
    )
    more = len(page) > limit
    page = page[:limit]
    for entry in page:
        task = row(db, "SELECT * FROM tasks WHERE id=?", (entry["task_id"],))
        if not task_in_team(team, task):
            raise DomainError("SWARM_MEMBER_BINDING_CONFLICT", 409)
        if entry.pop("private_request") and not include_private_requests:
            entry["request_text"] = None
        if (
            not visible_source(db, owner, task["origin_message_id"])
            or not entry["legacy"]
            and not entry["source_message_id"]
            or entry["source_message_id"]
            and not visible_source(db, owner, entry["source_message_id"])
        ):
            entry["request_text"] = None
            entry.update(
                sourceUnavailable=True,
                attempts=[],
                artifacts=[],
                state="unknown",
                attemptsTruncated=False,
                artifactsTruncated=False,
            )
            continue
        attempts = rows(
            db,
            "SELECT id AS runId,attempt_no AS attemptNo,state,session_id AS sessionId,agent_conversation_id AS providerConversationId,native_branch_id AS branchId,started_ms AS startedMs,finished_ms AS finishedMs "
            "FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 21",
            (entry["task_id"], entry["revision"]),
        )
        entry["attemptsTruncated"] = len(attempts) > 20
        entry["attempts"] = attempts[:20]
        artifacts = evidence(db, task, {"id": attempts[0]["runId"]}, limit=51) if attempts else []
        entry["artifacts"] = artifacts[:50]
        entry["artifactsTruncated"] = len(artifacts) > 50
        final = (
            row(
                db,
                "SELECT kind,event_key,payload_json FROM events WHERE task_id=? AND conversation_id=? "
                "AND json_extract(payload_json,'$.runId')=? "
                "AND kind IN ('task.succeeded','task.waiting_user','task.failed','task.cancelled','task.interrupted') ORDER BY id DESC LIMIT 1",
                (entry["task_id"], team["conversation_id"], attempts[0]["runId"]),
            )
            if attempts
            else None
        )
        if attempts and (receipt := receipt_for_run(db, task["id"], attempts[0]["runId"])):
            entry["executionReceipt"] = receipt
        if final:
            result = json.loads(final["payload_json"])
            if result.get("taskRevision") == entry["revision"]:
                verification = (result.get("result") or {}).get("verification")
                if not verification:
                    private = row(
                        db,
                        "SELECT json_extract(payload_json,'$.verification') AS verification "
                        "FROM events WHERE task_id=? AND conversation_id=? AND kind=? "
                        "AND json_extract(payload_json,'$.runId')=? "
                        "AND json_extract(payload_json,'$.taskRevision')=? AND event_key=?",
                        (
                            entry["task_id"],
                            team["conversation_id"],
                            PRIVATE_VERIFICATION,
                            attempts[0]["runId"],
                            entry["revision"],
                            final["event_key"] + ":verification",
                        ),
                    )
                    if private and private["verification"]:
                        verification = json.loads(private["verification"])
                if (
                    isinstance(verification, dict)
                    and verification.get("kind") == "declared_deliverables"
                ):
                    entry["verification"] = verification
        entry["state"] = (
            "unknown"
            if attempts and attempts[0]["state"] == "unknown"
            else task["state"]
            if task and task["revision"] == entry["revision"]
            else final["kind"].removeprefix("task.")
            if final
            else "unknown"
        )
    return {"items": page, "hasMore": more, "nextBefore": page[-1]["id"] if more else None}
