"""Coordinate a confirmed native model change with the original project Main queue."""

import hashlib
import json
import logging

from roami_agent.conversation.idle import assert_main_idle
from roami_agent.coordinator.main import assert_main_identity
from roami_agent.dispatch.native_model_selection import (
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
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event, row
from roami_agent.storage.transcript_repository import owned

log = logging.getLogger(__name__)
JOB_KIND = "project.main.select_model"


def pending_model_selection(db, cid):
    return row(
        db,
        "SELECT * FROM jobs WHERE kind=? AND aggregate_id=? AND "
        "(state='queued' OR (state='failed' AND json_extract(payload_json,'$.reconciliationRequired')=1))",
        (JOB_KIND, cid),
    )


def main_model_selection_status(job):
    value = json.loads(job["payload_json"])
    result = {
        "commandKey": value["request"]["commandKey"],
        "model": value["request"]["model"],
        "state": "unconfirmed"
        if value.get("reconciliationRequired")
        else {"queued": "pending", "done": "applied", "failed": "rejected"}[job["state"]],
    }
    if value["request"].get("allowMetered"):
        result["allowMetered"] = True
    if value.get("reason"):
        result["reason"] = value["reason"]
    return result


def expedite_route_retry(db, binding):
    ready_at = now_ms()
    db.execute(
        "UPDATE jobs SET available_ms=? WHERE id IN ("
        "SELECT j.id FROM jobs j JOIN turns t ON t.id=j.aggregate_id "
        "JOIN conversations c ON c.id=t.conversation_id AND c.active_branch_id=t.branch_id "
        "JOIN swarm_coordination_batches b ON b.turn_id=t.id "
        "JOIN swarm_groups g ON g.id=b.swarm_id AND g.conversation_id=c.id "
        "JOIN swarm_goal_delegations d ON d.id=b.delegation_id AND d.swarm_id=g.id "
        "JOIN events e ON e.id=(SELECT MAX(id) FROM events WHERE kind='turn.deferred' "
        "AND turn_id=t.id) "
        "WHERE c.owner_id=? AND c.id=? AND c.deleted_ms IS NULL "
        "AND g.owner_id=c.owner_id AND g.paused=0 AND g.archived=0 "
        "AND d.revoked_ms IS NULL AND t.trigger_kind='continuation' AND t.state='queued' "
        "AND j.kind='turn.run' AND j.state='queued' AND j.available_ms>? "
        "AND json_extract(j.payload_json,'$.coordinationBatchId')=b.id "
        "AND j.attempts=json_extract(j.payload_json,'$.nativeRouteRetry') AND j.attempts>0 "
        "AND j.attempts=json_extract(e.payload_json,'$.retryGeneration') "
        "AND j.available_ms=json_extract(e.payload_json,'$.retryAtMs'))",
        (
            ready_at,
            binding["owner_id"],
            binding["conversation_id"],
            ready_at,
        ),
    )


class MainModelSelections:
    def __init__(self, executions, wakeup):
        self.executions = executions
        self.db, self.wakeup = executions.db, wakeup

    @staticmethod
    def native_key(owner, cid, project, command_key):
        return (
            "model-selection:"
            + hashlib.sha256(encoded([owner, project, cid, command_key]).encode()).hexdigest()
        )

    async def request(self, owner, cid, spec):
        from roami_agent.coordinator.main_execution import main_binding

        if not spec["commandKey"].strip():
            raise DomainError("INVALID_REQUEST_KEY")
        project = spec.get("projectId")
        native_key = self.native_key(owner, cid, project, spec["commandKey"])

        def write(db):
            assert_main_identity(db, owner, cid, project)
            prior = row(db, "SELECT * FROM jobs WHERE dedupe_key=?", (native_key,))
            if prior:
                if json.loads(prior["payload_json"])["request"] != spec:
                    raise DomainError("REQUEST_KEY_CONFLICT", 409)
                return main_model_selection_status(prior)
            if pending_model_selection(db, cid):
                raise DomainError("PROJECT_MAIN_MODEL_SELECTION_PENDING", 409)
            binding = main_binding(db, owner, cid)
            if not binding or binding["executor"] != "claude":
                raise DomainError("PROJECT_MAIN_MODEL_SELECTION_UNAVAILABLE", 409)
            if binding["generation"] != spec["expectedGeneration"]:
                raise DomainError("PROJECT_MAIN_GENERATION_CHANGED", 409)
            if binding["model"] != spec["expectedModel"] or spec["model"] == spec["expectedModel"]:
                raise DomainError("PROJECT_MAIN_MODEL_CONFLICT", 409)
            assert_main_idle(db, owned(db, owner, cid), allow_queued=True)
            if row(db, "SELECT id FROM turns WHERE conversation_id=? AND state='running'", (cid,)):
                raise DomainError("MAIN_BUSY", 409)
            job_id = identity()
            value = {"owner": owner, "request": spec, "launchKey": binding["launch_key"]}
            db.execute(
                "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                "VALUES(?,?,?,?,?,'queued',?)",
                (job_id, JOB_KIND, cid, native_key, encoded(value), now_ms()),
            )
            return main_model_selection_status(row(db, "SELECT * FROM jobs WHERE id=?", (job_id,)))

        result = await self.db.call(write, write=True)
        self.wakeup.set()
        return result

    async def cancel(self, owner, cid, project, command_key):
        native_key = self.native_key(owner, cid, project, command_key)

        def write(db):
            assert_main_identity(db, owner, cid, project)
            job = model_selection_job(db, native_key)
            return main_model_selection_status(cancel_unclaimed_selection(db, job))

        result = await self.db.call(write, write=True)
        self.wakeup.set()
        return result

    async def reconcile(self, owner, cid, project, command_key):
        key = self.native_key(owner, cid, project, command_key)

        def read(db):
            assert_main_identity(db, owner, cid, project)
            return model_selection_job(db, key)

        operation = await self.db.call(read)
        if main_model_selection_status(operation)["state"] == "unconfirmed":
            await self.run_selection(operation, observe=True)
            operation = await self.db.call(read)
        return main_model_selection_status(operation)

    async def advance(self, job):
        operation = await self.db.call(
            lambda db: claim_model_selection(db, job["id"], JOB_KIND), write=True
        )
        if operation:
            await self.run_selection(operation, observe=operation["attempts"] > 1)

    async def run_selection(self, operation, *, observe):
        value = json.loads(operation["payload_json"])
        request = selection_request(operation, value)
        if operation["state"] == "queued" and operation["attempts"] > MAX_MODEL_SELECTION_ATTEMPTS:
            await self.db.call(
                lambda db: save_selection_observation(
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
            previous = await self.db.call(lambda db: self.binding(db, operation, value))
            before_input = False
            selected = await select_bound_model(
                self.executions.executor.command,
                previous,
                request,
                "PROJECT_MAIN_MODEL_SELECTION_UNCONFIRMED",
                observe=observe,
            )
            await self.db.call(
                lambda db: self.finish(db, operation, value, previous, selected), write=True
            )
        except (DomainError, OSError, TimeoutError) as error:
            code = getattr(error, "code", "CODING_EXECUTOR_UNAVAILABLE")
            log.debug("Project Main model selection is unsettled: %s", code)
            outcome = selection_outcome(operation, code, before_input=before_input)
            await self.db.call(
                lambda db: save_selection_observation(db, operation, value, code, outcome),
                write=True,
            )
        self.wakeup.set()

    @staticmethod
    def binding(db, operation, value):
        from roami_agent.coordinator.main_execution import main_binding

        owner, cid, spec = value["owner"], operation["aggregate_id"], value["request"]
        assert_main_identity(db, owner, cid, spec.get("projectId"))
        binding = main_binding(db, owner, cid)
        if (
            not binding
            or binding["executor"] != "claude"
            or binding["generation"] != spec["expectedGeneration"]
            or binding["launch_key"] != value["launchKey"]
            or binding["model"] != spec["expectedModel"]
        ):
            raise DomainError("PROJECT_MAIN_MODEL_SELECTION_UNCONFIRMED", 409)
        return binding

    def finish(self, db, operation, value, previous, selected):
        if not model_selection_still_claimed(db, operation):
            return
        current = self.binding(db, operation, value)
        if current != previous:
            raise DomainError("PROJECT_MAIN_MODEL_SELECTION_UNCONFIRMED", 409)
        db.execute(
            "UPDATE coordinator_providers SET model=? WHERE launch_key=?",
            (selected["model"], current["launch_key"]),
        )
        expedite_route_retry(db, current)
        value.pop("reason", None)
        value.pop("reconciliationRequired", None)
        db.execute(
            "UPDATE jobs SET state='done',payload_json=? WHERE id=?",
            (encoded(value), operation["id"]),
        )
        event(
            db,
            current["conversation_id"],
            "project.main.execution.changed",
            {
                "generation": current["generation"],
                "model": selected["model"],
                "previousModel": current["model"],
                "sessionId": current["session_id"],
                "commandKey": value["request"]["commandKey"],
                "proofSha256": selected["proof"]["sourceSha256"],
            },
        )
