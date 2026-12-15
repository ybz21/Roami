"""Change the model of a stopped Swarm member's current native session."""

import hashlib
import json
import logging

from roami_agent.dispatch.native_model_selection import (
    CANCELLED,
    MAX_MODEL_SELECTION_ATTEMPTS,
    cancel_unclaimed_selection,
    claim_model_selection,
    model_selection_job,
    model_selection_still_claimed,
    save_selection_observation,
    select_bound_model,
    selection_outcome,
    selection_request,
)
from roami_agent.dispatch.swarm_member_stop import require_stopped_member_task
from roami_agent.dispatch.task_sessions import assert_session_open
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row
from roami_agent.storage.swarm_members import (
    MEMBER_MODEL_JOB,
    pending_member_model_selection,
    selection_status,
)
from roami_agent.storage.swarm_repository import changed, group
from roami_agent.storage.swarm_scopes import require_scope

log = logging.getLogger(__name__)


class MemberModelSelections:
    def __init__(self, database, executor, wakeup):
        self.db, self.executor, self.wakeup = database, executor, wakeup

    @staticmethod
    def native_key(owner, sid, member_id, command_key):
        digest = hashlib.sha256(encoded([owner, sid, member_id, command_key]).encode())
        return "member-model:" + digest.hexdigest()

    async def request(self, owner, sid, member_id, spec):
        if not spec["commandKey"].strip() or spec["expectedModel"] == spec["model"]:
            raise DomainError("INVALID_SESSION_MODEL_SELECTION")
        if not callable(getattr(self.executor, "command", None)):
            raise DomainError("SWARM_MEMBER_MODEL_SELECTION_UNAVAILABLE", 409)
        native_key = self.native_key(owner, sid, member_id, spec["commandKey"])

        def write(db):
            team = group(db, owner, sid)
            require_scope(team)
            prior = row(db, "SELECT * FROM jobs WHERE dedupe_key=?", (native_key,))
            if prior:
                if json.loads(prior["payload_json"])["request"] != spec:
                    raise DomainError("REQUEST_KEY_CONFLICT", 409)
                return selection_status(prior)
            if pending_member_model_selection(db, spec["taskId"]):
                raise DomainError("SWARM_MEMBER_MODEL_SELECTION_PENDING", 409)
            _, work, provider = self.binding(db, owner, sid, member_id, spec)
            value = {
                "owner": owner,
                "swarmId": sid,
                "memberId": member_id,
                "workId": work["id"],
                "launchKey": provider["launch_key"],
                "request": spec,
            }
            jid = identity()
            db.execute(
                "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                "VALUES(?,?,?,?,?,'queued',?)",
                (jid, MEMBER_MODEL_JOB, spec["taskId"], native_key, encoded(value), now_ms()),
            )
            changed(db, team, "swarm.member_model_selection_updated")
            return selection_status(row(db, "SELECT * FROM jobs WHERE id=?", (jid,)))

        result = await self.db.call(write, write=True)
        self.wakeup.set()
        return result

    async def cancel(self, owner, sid, member_id, command_key):
        native_key = self.native_key(owner, sid, member_id, command_key)

        def write(db):
            team = group(db, owner, sid)
            require_scope(team)
            job = model_selection_job(db, native_key)
            result = selection_status(cancel_unclaimed_selection(db, job))
            if result.get("reason") == CANCELLED and job["state"] == "queued":
                changed(db, team, "swarm.member_model_selection_updated")
            return result

        result = await self.db.call(write, write=True)
        self.wakeup.set()
        return result

    @staticmethod
    def binding(
        db, owner, sid, member_id, spec, own_job=None, *, unsubmitted_run=None, allow_archived=False
    ):
        team = group(db, owner, sid)
        require_scope(team)
        member = row(db, "SELECT * FROM swarm_members WHERE id=? AND swarm_id=?", (member_id, sid))
        if not member:
            raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
        if (
            member["executor"] != "claude"
            or member["retired_ms"] is not None
            or (team["archived"] and not allow_archived)
        ):
            raise DomainError("SWARM_MEMBER_MODEL_SELECTION_UNAVAILABLE", 409)
        if (
            member["execution_generation"] != spec["expectedGeneration"]
            or member["model"] != spec["expectedModel"]
        ):
            raise DomainError("SWARM_MEMBER_MODEL_BINDING_CHANGED", 409)
        work = row(
            db,
            "SELECT w.* FROM swarm_work_items w JOIN swarm_member_work b ON b.work_id=w.id "
            "WHERE w.id=? AND w.swarm_id=? AND b.member_id=? AND w.task_id=? AND w.execution_generation=? "
            "AND w.executor='claude' AND w.model=?",
            (
                member["current_work_id"],
                sid,
                member_id,
                spec["taskId"],
                spec["expectedGeneration"],
                spec["expectedModel"],
            ),
        )
        task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (spec["taskId"], owner))
        if not work or not task or task["revision"] != spec["expectedTaskRevision"]:
            raise DomainError("SWARM_MEMBER_MODEL_BINDING_CHANGED", 409)
        assert_session_open(db, task["id"])
        require_stopped_member_task(
            db,
            owner,
            team,
            task,
            allow_waiting_review=True,
            own_job=own_job,
            unsubmitted_run=unsubmitted_run,
        )
        provider = row(
            db,
            "SELECT p.* FROM swarm_member_provider_generations p "
            "JOIN task_attempts a ON a.task_id=? AND a.task_revision=? AND a.id=? "
            "AND (a.session_id=p.session_id AND a.agent_conversation_id=p.provider_id OR a.id=? "
            "OR (a.finished_ms IS NOT NULL "
            "AND ((a.session_id IS NULL AND a.agent_conversation_id IS NULL) "
            "OR (a.finished_ms<=p.created_ms "
            "AND EXISTS(SELECT 1 FROM swarm_member_provider_generations old WHERE "
            "old.member_id=p.member_id AND old.swarm_id=p.swarm_id AND old.owner_id=p.owner_id "
            "AND old.generation<p.generation AND old.session_id=a.session_id "
            "AND old.provider_id=a.agent_conversation_id AND old.executor='claude'))) "
            "AND NOT EXISTS(SELECT 1 FROM task_attempts used WHERE used.session_id=p.session_id))) "
            "WHERE p.member_id=? AND p.generation=? AND p.owner_id=? AND p.swarm_id=? "
            "AND p.executor='claude' AND p.model=? AND a.executor_kind='cli' "
            "AND NOT EXISTS(SELECT 1 FROM task_attempts n WHERE n.task_id=a.task_id AND n.attempt_no>a.attempt_no)",
            (
                task["id"],
                task["revision"],
                spec["expectedRunId"],
                unsubmitted_run,
                member_id,
                spec["expectedGeneration"],
                owner,
                sid,
                spec["expectedModel"],
            ),
        )
        if not provider:
            raise DomainError("SWARM_MEMBER_MODEL_BINDING_CHANGED", 409)
        return team, work, provider

    def current(self, db, operation, value, *, allow_archived):
        team, work, provider = self.binding(
            db,
            value["owner"],
            value["swarmId"],
            value["memberId"],
            value["request"],
            operation["id"],
            allow_archived=allow_archived,
        )
        if provider["launch_key"] != value["launchKey"] or work["id"] != value["workId"]:
            raise DomainError("SWARM_MEMBER_MODEL_BINDING_CHANGED", 409)
        return team, provider

    async def reconcile(self, owner, sid, member_id, command_key):
        key = self.native_key(owner, sid, member_id, command_key)

        def read(db):
            require_scope(group(db, owner, sid))
            return model_selection_job(db, key)

        operation = await self.db.call(read)
        if selection_status(operation)["state"] == "unconfirmed":
            await self.run_selection(operation, observe=True)
            operation = await self.db.call(read)
        return selection_status(operation)

    async def advance(self, job):
        operation = await self.db.call(
            lambda db: claim_model_selection(db, job["id"], MEMBER_MODEL_JOB), write=True
        )
        if operation:
            await self.run_selection(operation, observe=operation["attempts"] > 1)

    async def run_selection(self, operation, *, observe):
        value = json.loads(operation["payload_json"])
        request = selection_request(operation, value)
        if operation["state"] == "queued" and operation["attempts"] > MAX_MODEL_SELECTION_ATTEMPTS:
            await self.db.call(
                lambda db: self.save_status(
                    db,
                    operation,
                    value,
                    value.get("reason") or "MODEL_SELECTION_RETRY_EXHAUSTED",
                    "unconfirmed",
                ),
                write=True,
            )
            self.wakeup.set()
            return
        before_input = True
        try:
            _, previous = await self.db.call(
                lambda db: self.current(db, operation, value, allow_archived=observe)
            )
            before_input = False
            selected = await select_bound_model(
                self.executor.command,
                previous,
                request,
                "SWARM_MEMBER_MODEL_SELECTION_UNCONFIRMED",
                observe=observe,
            )
            await self.db.call(
                lambda db: self.finish(db, operation, value, previous, selected), write=True
            )
        except (DomainError, OSError, TimeoutError) as error:
            code = getattr(error, "code", "CODING_EXECUTOR_UNAVAILABLE")
            log.debug("Swarm member model selection is unsettled: %s", code)
            outcome = selection_outcome(operation, code, before_input=before_input)
            await self.db.call(
                lambda db: self.save_status(db, operation, value, code, outcome), write=True
            )
        self.wakeup.set()

    def finish(self, db, operation, value, previous, selected):
        if not model_selection_still_claimed(db, operation):
            return
        # A verified in-flight selection can settle even if the team was archived meanwhile.
        team, provider = self.current(db, operation, value, allow_archived=True)
        if provider != previous:
            raise DomainError("SWARM_MEMBER_MODEL_BINDING_CHANGED", 409)
        model = selected["model"]
        db.execute("UPDATE swarm_members SET model=? WHERE id=?", (model, value["memberId"]))
        db.execute("UPDATE swarm_work_items SET model=? WHERE id=?", (model, value["workId"]))
        db.execute(
            "UPDATE swarm_member_provider_generations SET model=? WHERE launch_key=?",
            (model, provider["launch_key"]),
        )
        value.pop("reason", None)
        value.pop("reconciliationRequired", None)
        value["proofSha256"] = selected["proof"]["sourceSha256"]
        db.execute(
            "UPDATE jobs SET state='done',payload_json=? WHERE id=?",
            (encoded(value), operation["id"]),
        )
        db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (team["id"],))
        team["revision"] += 1
        changed(db, team, "swarm.member_model_changed")

    @staticmethod
    def save_status(db, operation, value, code, outcome):
        if save_selection_observation(db, operation, value, code, outcome):
            team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (value["swarmId"],))
            if team:
                changed(db, team, "swarm.member_model_selection_updated")
