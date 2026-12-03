"""Scoped reads and control receipts for coordinator extensions."""

import json

from roami_agent.coordinator.main_execution import main_binding
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_delegations import current_delegation, user_source, visible_source
from roami_agent.storage.swarm_repository import changed, group
from roami_agent.storage.swarm_schedule_trigger import KIND
from roami_agent.storage.transcript_repository import owned


class ScopeAccess:
    @staticmethod
    def team(db, owner, sid):
        return group(db, owner, sid)

    @staticmethod
    def binding(db, owner, cid, *, canonical=False):
        owned(db, owner, cid)
        project = row(
            db,
            "SELECT b.project_id,m.conversation_id AS canonical FROM project_conversations b "
            "LEFT JOIN project_mains m ON m.owner_id=b.owner_id AND m.project_id=b.project_id "
            "WHERE b.owner_id=? AND b.conversation_id=?",
            (owner, cid),
        )
        if project and canonical and project["canonical"] != cid:
            raise DomainError("SCOPE_MAIN_CONFLICT", 403)
        return project["project_id"] if project else None

    @staticmethod
    async def memory_changed(swarms, owner, sid):
        await swarms.db.call(
            lambda db: changed(db, group(db, owner, sid), "swarm.memory_changed"), write=True
        )

    @staticmethod
    def delegation(db, owner, cid):
        owned(db, owner, cid)
        team = row(
            db,
            "SELECT g.id,g.scope_kind,g.scope_id,d.id AS delegation_id,d.member_ids_json "
            "FROM swarm_groups g JOIN swarm_goal_delegations d ON d.swarm_id=g.id AND d.revoked_ms IS NULL "
            "WHERE g.owner_id=? AND g.conversation_id=? AND g.archived=0 ORDER BY g.id LIMIT 1",
            (owner, cid),
        )
        if not team:
            raise DomainError("SWARM_DELEGATION_REQUIRED", 409)
        return current_delegation(
            db, owner, team["id"], team["delegation_id"], allow_paused=True
        ), team

    @staticmethod
    def execution_bindings(db, owner, cid, team):
        members = rows(
            db,
            "SELECT m.id AS member_id,m.executor,p.* FROM swarm_members m "
            "LEFT JOIN swarm_member_provider_generations p ON p.member_id=m.id "
            "AND p.generation=m.execution_generation AND p.executor=m.executor "
            "AND p.model=m.model AND p.owner_id=? AND p.swarm_id=m.swarm_id "
            "WHERE m.swarm_id=? AND m.retired_ms IS NULL "
            "AND m.id IN (SELECT value FROM json_each(?)) ORDER BY m.id",
            (owner, team["id"], team["member_ids_json"]),
        )
        return main_binding(db, owner, cid), members

    @staticmethod
    def schedule_receipt(db, job_id):
        wake = row(
            db,
            "SELECT j.aggregate_id AS swarm_id,j.payload_json,g.conversation_id FROM jobs j "
            "JOIN swarm_groups g ON g.id=j.aggregate_id WHERE j.id=? AND j.kind=?",
            (job_id, KIND),
        )
        if wake:
            return {**wake, "payload": json.loads(wake["payload_json"])}
        return None

    @staticmethod
    def enqueue_check(db, kind, aggregate, *, delay_ms):
        db.execute(
            "INSERT OR IGNORE INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES(?,?,?,?,?,'queued',?)",
            (identity(), kind, aggregate, f"{kind}:{aggregate}", "{}", now_ms() + delay_ms),
        )

    @staticmethod
    def finish_check(db, ident, *, retry_after_ms=None):
        db.execute(
            "UPDATE jobs SET state=?,attempts=attempts+1,available_ms=? WHERE id=? AND state='queued'",
            (
                "queued" if retry_after_ms is not None else "done",
                now_ms() + (retry_after_ms or 0),
                ident,
            ),
        )

    @staticmethod
    def visible_user_sources(db, owner, conversation):
        branch = owned(db, owner, conversation)["active_branch_id"]
        for item in rows(
            db,
            "SELECT id FROM messages WHERE conversation_id=? AND role='user' "
            "AND status='completed' ORDER BY created_ms,seq,id",
            (conversation,),
        ):
            source = user_source(db, owner, conversation, item["id"])
            if source and visible_source(db, branch, source):
                yield source

    @staticmethod
    def execution(db, owner, task, run):
        task_record = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task, owner))
        if not task_record:
            return None, None
        return task_record, row(
            db, "SELECT * FROM task_attempts WHERE id=? AND task_id=?", (run, task)
        )

    @staticmethod
    def workspace_observation(db, event_key, task_id):
        return row(
            db,
            "SELECT payload_json FROM events WHERE event_key=? AND task_id=?",
            (event_key, task_id),
        )

    @staticmethod
    def current_member_result(
        db, member_id, swarm_id, task_id, owner, conversation, revision, run_id
    ):
        return row(
            db,
            "SELECT t.id,t.revision,t.state,a.id AS run_id,a.state AS run_state FROM swarm_members m JOIN "
            "swarm_member_work b ON b.member_id=m.id AND b.work_id=m.current_work_id JOIN swarm_work_items w "
            "ON w.id=b.work_id AND w.swarm_id=m.swarm_id JOIN tasks t ON t.id=w.task_id JOIN task_attempts a "
            "ON a.task_id=t.id AND a.task_revision=t.revision WHERE m.id=? AND m.swarm_id=? AND t.id=? AND "
            "t.owner_id=? AND t.origin_conversation_id=? AND t.revision=? AND a.id=? AND NOT EXISTS(SELECT 1 "
            "FROM task_attempts newer WHERE newer.task_id=a.task_id AND newer.task_revision=a.task_revision "
            "AND newer.attempt_no>a.attempt_no)",
            (member_id, swarm_id, task_id, owner, conversation, revision, run_id),
        )

    @staticmethod
    def run_result(db, run_id):
        return row(
            db,
            "SELECT result_json FROM task_attempts WHERE id=?",
            (run_id,),
        )

    @staticmethod
    def current_member_task(db, member_id, swarm_id, task_id, owner, conversation):
        return row(
            db,
            "SELECT t.* FROM swarm_members m JOIN swarm_member_work b ON b.member_id=m.id AND "
            "b.work_id=m.current_work_id JOIN swarm_work_items w ON w.id=b.work_id AND w.swarm_id=m.swarm_id "
            "JOIN tasks t ON t.id=w.task_id WHERE m.id=? AND m.swarm_id=? AND t.id=? AND t.owner_id=? AND "
            "t.origin_conversation_id=?",
            (member_id, swarm_id, task_id, owner, conversation),
        )

    @staticmethod
    def latest_attempt(db, task_id, revision):
        return row(
            db,
            "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
            (task_id, revision),
        )

    @staticmethod
    def applied_steer(db, operation_id, task_id):
        return row(
            db,
            "SELECT * FROM jobs WHERE id=? AND kind='task.steer' AND aggregate_id=? AND state='done'",
            (operation_id, task_id),
        )
