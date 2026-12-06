"""Ordered, host-owned recovery before a persistent goal may dispatch."""

import asyncio
import logging
from functools import partial
from weakref import WeakValueDictionary

from roami_agent.coordinator.main_execution import (
    main_binding,
    main_configuration,
    require_project_provider_available,
)
from roami_agent.coordinator.main_model_selection import pending_model_selection
from roami_agent.dispatch.swarm_provider_generations import (
    bind_prepared_member,
    require_member_provider_available,
)
from roami_agent.dispatch.workspace_queue import directory_key
from roami_agent.protocol.errors import DomainError, public_error_code
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.providers.gateway_preflight import check_route, configured_route
from roami_agent.providers.native_revival import assert_revival_safe, prepare_revival
from roami_agent.storage import approval_gate
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage import workspace_reservations as leases
from roami_agent.storage.database import event, row, rows
from roami_agent.storage.external_action_reconciliation import (
    has_unresolved_actions,
    recover_unsettled_actions,
)
from roami_agent.storage.swarm_delegations import current_delegation
from roami_agent.storage.swarm_repository import changed, group
from roami_agent.storage.swarm_work_pause import active_pause
from roami_agent.storage.task_session_closures import assert_session_open
from roami_agent.storage.transcript_repository import pending_question

log = logging.getLogger(__name__)
EVIDENCE_PENDING = "SWARM_RECOVERY_EVIDENCE_PENDING"
BINDING_CHANGED = "SESSION_RECOVERY_BINDING_CONFLICT"
UNCONFIRMED = "SWARM_PREFLIGHT_UNCONFIRMED"
RETRYABLE = {
    "MAIN_BUSY",
    "SESSION_NOT_IDLE",
    "WORKSPACE_BUSY",
    leases.WAIT_REASON,
    "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
    "MODEL_GATEWAY_PREFLIGHT_FAILED",
}


def _conversations(db, team):
    return [
        team["conversation_id"],
        *(
            item["conversation_id"]
            for item in rows(
                db,
                "SELECT i.conversation_id FROM swarm_member_instances i JOIN swarm_members m "
                "ON m.id=i.member_id WHERE m.swarm_id=? AND i.owner_id=? ORDER BY i.member_id",
                (team["id"], team["owner_id"]),
            )
        ),
    ]


def _evidence(db, team, *, reconcile=False):
    conversations = _conversations(db, team)
    scope = encoded(conversations)
    if reconcile:
        recover_unsettled_actions(db, scope)
    if any(has_unresolved_actions(db, cid) for cid in conversations) or row(
        db,
        "SELECT 1 FROM tool_calls x JOIN turns t ON t.id=x.turn_id "
        "WHERE t.conversation_id IN (SELECT value FROM json_each(?)) "
        "AND x.effect='write' AND x.state IN ('running','unknown','planned') "
        "UNION ALL SELECT 1 FROM session_dispatches d "
        "WHERE d.conversation_id IN (SELECT value FROM json_each(?)) "
        "AND (d.delivery_state IN ('unknown','prepared') OR "
        "(d.delivery_state='delivered' AND d.final_status IS NULL)) "
        "UNION ALL SELECT 1 FROM swarm_work_items w JOIN task_attempts a ON a.task_id=w.task_id "
        "WHERE w.swarm_id=? AND (a.state='unknown' OR "
        "json_extract(native_content(a.result_json),'$.outcomeKnown')=0 OR "
        "json_extract(native_content(a.result_json),'$.inputStopped')=0) LIMIT 1",
        (scope, scope, team["id"]),
    ):
        return EVIDENCE_PENDING
    return None


def _bindings(db, team):
    cid = team["conversation_id"]
    main = main_binding(db, team["owner_id"], cid)
    members = rows(
        db,
        "SELECT p.*,m.current_work_id,w.task_id,t.state AS task_state,t.revision AS task_revision,"
        "w.executor AS work_executor,w.model AS work_model,w.execution_generation AS work_generation "
        "FROM swarm_members m JOIN swarm_member_provider_generations p "
        "ON p.member_id=m.id AND p.generation=m.execution_generation "
        "LEFT JOIN swarm_work_items w ON w.id=m.current_work_id LEFT JOIN tasks t ON t.id=w.task_id "
        "WHERE m.swarm_id=? AND m.retired_ms IS NULL AND p.owner_id=? AND p.swarm_id=? "
        "ORDER BY m.id",
        (team["id"], team["owner_id"], team["id"]),
    )
    return ([main] if main else []) + members


def _check_binding(db, team, binding):
    cid = team["conversation_id"]
    if binding.get("member_id"):
        if binding["task_state"] in {"preparing", "running", "cancelling"}:
            raise DomainError(leases.WAIT_REASON, 409)
    elif pending_model_selection(db, cid):
        raise DomainError("SESSION_MODEL_SELECTION_PENDING", 409)
    assert_revival_safe(db, cid, binding["session_id"], task_id=binding.get("task_id"))


def _bind(db, team, original, proof):
    owner, cid = team["owner_id"], team["conversation_id"]
    generation = original["generation"] + 1
    if member := original.get("member_id"):
        task = original.get("task_id")
        if task:
            assert_session_open(db, task)
        if (
            db.execute(
                "UPDATE swarm_members SET execution_generation=? WHERE id=? AND execution_generation=? "
                "AND retired_ms IS NULL",
                (generation, member, original["generation"]),
            ).rowcount
            != 1
        ):
            raise DomainError(BINDING_CHANGED, 409)
        bind_prepared_member(
            db,
            team,
            {"id": member},
            generation,
            proof,
            check_reserved_provider=require_project_provider_available,
        )
        pending_work = (
            original["current_work_id"]
            and (not task or original["task_state"] == "queued")
            and original["work_executor"] == original["executor"]
            and original["work_model"] == original["model"]
            and original["work_generation"] == original["generation"]
        )
        if pending_work:
            db.execute(
                "UPDATE swarm_work_items SET execution_generation=? WHERE id=? AND execution_generation=?",
                (generation, original["current_work_id"], original["generation"]),
            )
        if pending_work and task:
            db.execute(
                "UPDATE tasks SET intent_json=json_set(intent_json,'$.target.sessionId',?,"
                "'$.target.providerLaunchKey',?) WHERE id=? AND revision=? AND state='queued'",
                (proof["sessionId"], proof["launchKey"], task, original["task_revision"]),
            )
        db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (team["id"],))
        changed(db, {**team, "revision": team["revision"] + 1}, "swarm.member_provider_recovered")
    else:
        require_member_provider_available(
            db, proof["sessionId"], original["provider_id"], launch_key=proof["launchKey"]
        )
        db.execute(
            "INSERT INTO coordinator_providers VALUES(?,?,?,?,?,?,?,?,?,?)",
            (
                owner,
                cid,
                generation,
                original["executor"],
                original["model"],
                proof["launchKey"],
                proof["sessionId"],
                original["provider_id"],
                encoded(proof["sessionBinding"]),
                now_ms(),
            ),
        )
        event(db, cid, "project.main.execution.changed", main_configuration(db, owner, cid))


def _workspace_available(db, team, bindings):
    directories = {
        directory_key({"native_binding_json": binding["binding_json"]}) for binding in bindings
    }
    if None in directories:
        raise DomainError(UNCONFIRMED, 409)
    target = directory_key(team)
    if target:
        directories.add(target)
    digests = {leases.PREPARING, *(leases.directory_digest(directory) for directory in directories)}
    for saved in leases.read(db, now_ms()):
        if saved["directory_digest"] in digests:
            raise DomainError(leases.WAIT_REASON, 409)
    return len(directories)


def _save(db, sid, fence, step, status, **detail):
    stamp = now_ms()
    db.execute(
        "INSERT INTO swarm_recovery_attempts(swarm_id,fence_token,step,status,detail_json,created_ms) "
        "VALUES(?,?,?,?,?,?)",
        (sid, fence, step, status, encoded(detail), stamp),
    )
    return {"step": step, "status": status, "createdMs": stamp, **detail}


class PreflightGate:
    def __init__(self, database, settings, command, wakeup, *, route_check=None):
        self.db, self.settings, self.command, self.wakeup = database, settings, command, wakeup
        self.route_check = route_check or partial(check_route, settings)
        self.manual = {}
        self.locks = WeakValueDictionary()

    async def close(self):
        tasks = list(self.manual.values())
        for task in tasks:
            task.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)

    async def recover(self, owner, sid):
        key = (owner, sid)
        if key not in self.manual:
            task = asyncio.create_task(self.run(owner, sid, reset=True))
            self.manual[key] = task

            def settled(done):
                self.manual.pop(key, None)
                if not done.cancelled():
                    done.exception()

            task.add_done_callback(settled)
        return await asyncio.shield(self.manual[key])

    async def run(self, owner, sid, *, dispatch=None, reset=False, observe=False):
        key = (owner, sid)
        lock = self.locks.setdefault(key, asyncio.Lock())
        async with lock:
            return await self._run(owner, sid, dispatch, reset, observe)

    async def _run(self, owner, sid, dispatch, reset, observe):
        def start(db):
            team = group(db, owner, sid)
            last = row(
                db,
                "SELECT fence_token,step,status FROM swarm_recovery_attempts "
                "WHERE swarm_id=? ORDER BY id DESC LIMIT 1",
                (sid,),
            )
            fence = (
                last["fence_token"]
                if last and not (last["step"] == "complete" and last["status"] == "ok")
                else identity()
            )
            error = _evidence(db, team, reconcile=True)
            if team["archived"]:
                error = "SWARM_TEAM_UNAVAILABLE"
            return team, fence, error

        team, fence, error = await self.db.call(start, write=True)
        receipts = []

        async def record(step, status="ok", **detail):
            receipts.append(
                await self.db.call(
                    lambda db: _save(db, sid, fence, step, status, **detail), write=True
                )
            )

        step = "evidence"
        try:
            if error:
                raise DomainError(error, 409)
            await record(step)
            if observe:
                if dispatch:
                    await self.db.call(
                        lambda db: dispatch(db, "SWARM_CIRCUIT_OPEN", fence), write=True
                    )
                return {
                    "swarmId": sid,
                    "fenceToken": fence,
                    "status": "observed",
                    "steps": receipts,
                }

            step = "binding"

            def snapshot(db):
                current = group(db, owner, sid)
                if current != team:
                    raise DomainError(BINDING_CHANGED, 409)
                if _evidence(db, current):
                    raise DomainError(EVIDENCE_PENDING, 409)
                if row(
                    db,
                    "SELECT 1 FROM turns WHERE conversation_id=? AND state='running'",
                    (team["conversation_id"],),
                ):
                    raise DomainError("MAIN_BUSY", 409)
                bindings = _bindings(db, current)
                for binding in bindings:
                    _check_binding(db, current, binding)
                return bindings

            bindings = await self.db.call(snapshot)
            observations = []
            for binding in bindings:
                if self.command is None:
                    raise DomainError(UNCONFIRMED, 409)
                proof = await self.command("recovery-status", "--key", binding["launch_key"])
                if (
                    proof.get("state") not in {"ready", "missing"}
                    or proof.get("sessionId") != binding["session_id"]
                    or proof.get("providerId") != binding["provider_id"]
                    or proof.get("executor") != binding["executor"]
                    or proof.get("configuredModel") != binding["model"]
                    or type(proof.get("allowMetered")) is not bool
                ):
                    raise DomainError(BINDING_CHANGED, 409)
                observations.append(proof)
            await record(
                step,
                sessions=[
                    {"sessionId": item["sessionId"], "state": item["state"]}
                    for item in observations
                ],
            )

            step = "revival"
            for index, (binding, observation) in enumerate(
                zip(bindings, observations, strict=True)
            ):
                if observation["state"] != "missing":
                    continue
                recovery, team, bindings = await self._revive(team, bindings, binding, fence)
                receipts.append(recovery)
                observations[index] = {**observation, "state": "ready"}
            await record(step)

            step = "workspace"
            await record(
                step,
                directories=await self.db.call(lambda db: _workspace_available(db, team, bindings)),
            )

            step = "route"
            routes = []
            if not bindings or bindings[0].get("member_id"):
                routes.append(configured_route(self.settings, "main"))
            for binding, observation in zip(bindings, observations, strict=True):
                for model in (binding["model"], observation.get("classifierModel")):
                    if model:
                        route = {
                            "executor": binding["executor"],
                            "model": model,
                            "role": "worker" if binding.get("member_id") else "main",
                            "freeOnly": binding["executor"] == "claude"
                            and not observation["allowMetered"],
                        }
                        if route not in routes:
                            routes.append(route)
                if not binding["model"]:
                    raise DomainError("MODEL_NOT_CONFIGURED", 409)
            for route in routes:
                evidence = await self.route_check(route)
                for receipt in evidence:
                    await record(
                        "route_" + receipt["layer"],
                        "blocked" if receipt["status"] == "blocked" else "ok",
                        route=route["model"],
                        result=receipt,
                    )
                if (
                    [item["layer"] for item in evidence] != ["configuration", "cache", "admission"]
                    or evidence[0]["status"] != "ok"
                    or evidence[-1]["status"] != "ok"
                ):
                    raise DomainError(
                        public_error_code(evidence[-1].get("code"))
                        or "MODEL_GATEWAY_PREFLIGHT_UNCONFIRMED",
                        409,
                    )

            step = "complete"

            def complete(db):
                if getattr(self.settings, "updating", False) or (
                    routes
                    and "routeId" in routes[0]
                    and routes[0] != configured_route(self.settings, "main")
                ):
                    raise DomainError("MODEL_GATEWAY_ROUTE_CHANGED", 409)
                if snapshot(db) != bindings:
                    raise DomainError(BINDING_CHANGED, 409)
                _workspace_available(db, team, bindings)
                if reset:
                    goal = row(
                        db,
                        "SELECT p.delegation_id FROM swarm_goal_pulse p JOIN swarm_goal_delegations d "
                        "ON d.id=p.delegation_id WHERE p.swarm_id=? AND p.next_due_ms IS NOT NULL "
                        "AND p.breaker_attempts>0 AND d.revoked_ms IS NULL",
                        (sid,),
                    )
                    if goal:
                        delegation = current_delegation(
                            db, owner, sid, goal["delegation_id"], allow_paused=True
                        )
                        branch = row(
                            db,
                            "SELECT active_branch_id FROM conversations WHERE id=?",
                            (team["conversation_id"],),
                        )
                        state = pulse.health_state(
                            paused=bool(team["paused"] or active_pause(db, sid)),
                            breaker_open=False,
                            waiting=pending_question(db, branch["active_branch_id"])
                            or approval_gate.waiting(db, sid, delegation["id"]),
                            degraded=pulse.degraded_member(db, delegation),
                        )
                        db.execute(
                            "UPDATE swarm_goal_pulse SET breaker_attempts=0,breaker_opened_ms=NULL,"
                            "stall_reason=NULL,stall_since_ms=NULL,state=?,heal_actions_json=?,updated_ms=? "
                            "WHERE id=?",
                            (
                                state,
                                encoded({"fenceToken": fence}),
                                now_ms(),
                                goal["delegation_id"],
                            ),
                        )
                receipt = _save(db, sid, fence, step, "ok")
                if dispatch:
                    dispatch(db, None, fence)
                return receipt

            receipts.append(await self.db.call(complete, write=True))
            self.wakeup.set()
            return {"swarmId": sid, "fenceToken": fence, "status": "ok", "steps": receipts}
        except Exception as exc:
            code = public_error_code(getattr(exc, "code", None)) or UNCONFIRMED
            if not isinstance(exc, DomainError):
                log.exception("Team preflight could not verify %s", step)

            def blocked(db):
                receipt = _save(db, sid, fence, step, "blocked", code=code)
                if dispatch:
                    dispatch(db, code, fence)
                return receipt

            receipts.append(await self.db.call(blocked, write=True))
            self.wakeup.set()
            return {"swarmId": sid, "fenceToken": fence, "status": "blocked", "steps": receipts}

    async def _revive(self, team, bindings, binding, fence):
        owner, sid, cid = team["owner_id"], team["id"], team["conversation_id"]
        reservation = identity()
        directory = directory_key({"native_binding_json": binding["binding_json"]})
        if directory is None:
            raise DomainError(UNCONFIRMED, 409)

        def check(db):
            if group(db, owner, sid) != team or _bindings(db, team) != bindings:
                raise DomainError(BINDING_CHANGED, 409)
            if _evidence(db, team):
                raise DomainError(EVIDENCE_PENDING, 409)
            _check_binding(db, team, binding)
            if binding.get("task_id"):
                assert_session_open(db, binding["task_id"])

        def claim(db):
            check(db)
            if not leases.claim(
                db,
                leases.directory_digest(directory),
                "swarm.recovery",
                sid,
                cid,
                reservation,
                now_ms(),
                lease_ms=120_000,
            ):
                raise DomainError(leases.WAIT_REASON, 409)

        try:
            await self.db.call(claim, write=True)
            detail = {}
            proof = await prepare_revival(self.command, binding, recovery_receipt=detail)

            def commit(db):
                check(db)
                if not row(
                    db,
                    "SELECT 1 FROM workspace_reservations WHERE fence_token=? AND lease_until_ms>?",
                    (reservation, now_ms()),
                ):
                    raise DomainError(leases.WAIT_REASON, 409)
                _bind(db, team, binding, proof)
                receipt = _save(db, sid, fence, "recovery_claim", "ok", **detail)
                current = group(db, owner, sid)
                return receipt, current, _bindings(db, current)

            return await self.db.call(commit, write=True)
        finally:
            await self.db.call(lambda db: leases.release(db, reservation), write=True)
