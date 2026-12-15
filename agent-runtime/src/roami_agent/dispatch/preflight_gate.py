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
from roami_agent.providers.native_revival import (
    REBUILDABLE_BINDING_CODES,
    RebuildCloseRefused,
    assert_revival_safe,
    prepare_rebuild,
    prepare_revival,
)
from roami_agent.storage import approval_gate
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage import swarm_recovery_attempts as attempts
from roami_agent.storage import workspace_reservations as leases
from roami_agent.storage.database import event, row, rows
from roami_agent.storage.swarm_delegations import current_delegation
from roami_agent.storage.swarm_members import pending_member_model_selection
from roami_agent.storage.swarm_recovery_evidence import pending as recovery_evidence_pending
from roami_agent.storage.swarm_repository import changed, group
from roami_agent.storage.swarm_work_pause import active_pause
from roami_agent.storage.task_session_closures import assert_session_open
from roami_agent.storage.transcript_repository import pending_question

log = logging.getLogger(__name__)
EVIDENCE_PENDING = pulse.EVIDENCE_PENDING
BINDING_CHANGED = "SESSION_RECOVERY_BINDING_CONFLICT"
UNCONFIRMED = "SWARM_PREFLIGHT_UNCONFIRMED"
SELF_HEAL_EXHAUSTED = pulse.SELF_HEAL_EXHAUSTED
RETRYABLE = pulse.RETRYABLE
RECOVERY_ABORT_CODES = frozenset(
    {EVIDENCE_PENDING, BINDING_CHANGED, "SWARM_TEAM_UNAVAILABLE", "MAIN_BUSY", leases.WAIT_REASON}
)
RECOVERY_LEASE_MS = 180_000


def classify_fault(code):
    if code in RETRYABLE:
        return "L1"
    if code in REBUILDABLE_BINDING_CODES:
        return "L2"
    return "L3"


def _gateway_routed(executor, *sources):
    for source in sources:
        if isinstance(source, dict) and type(source.get("gatewayRouted")) is bool:
            return source["gatewayRouted"]
    return executor not in {"antigravity", "mcode"}


def _evidence(db, team, *, reconcile=False):
    return EVIDENCE_PENDING if recovery_evidence_pending(db, team, reconcile=reconcile) else None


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
        if binding.get("task_id") and pending_member_model_selection(db, binding["task_id"]):
            raise DomainError("SWARM_MEMBER_MODEL_SELECTION_PENDING", 409)
    elif pending_model_selection(db, cid):
        raise DomainError("SESSION_MODEL_SELECTION_PENDING", 409)
    assert_revival_safe(db, cid, binding["session_id"], task_id=binding.get("task_id"))


def _bind(db, team, original, proof, *, rebuilt=False):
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
        matching_work = (
            original["current_work_id"]
            and (not task or original["task_state"] not in {"preparing", "running", "cancelling"})
            and original["work_executor"] == original["executor"]
            and original["work_model"] == original["model"]
            and original["work_generation"] == original["generation"]
        )
        if matching_work:
            db.execute(
                "UPDATE swarm_work_items SET execution_generation=? WHERE id=? AND execution_generation=?",
                (generation, original["current_work_id"], original["generation"]),
            )
        if matching_work and task and original["task_state"] == "queued":
            db.execute(
                "UPDATE tasks SET intent_json=json_set(intent_json,'$.target.sessionId',?,"
                "'$.target.providerLaunchKey',?) WHERE id=? AND revision=? AND state='queued'",
                (proof["sessionId"], proof["launchKey"], task, original["task_revision"]),
            )
        db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (team["id"],))
        changed(db, {**team, "revision": team["revision"] + 1}, "swarm.member_provider_recovered")
    else:
        provider_id = (
            (proof.get("sessionBinding") or {}).get("providerConversationId")
            if rebuilt
            else original["provider_id"]
        )
        if not provider_id:
            raise DomainError(BINDING_CHANGED, 409)
        require_member_provider_available(
            db, proof["sessionId"], provider_id, launch_key=proof["launchKey"]
        )
        if rebuilt:
            require_project_provider_available(db, proof["sessionId"], provider_id)
        elif row(
            db,
            "SELECT 1 FROM coordinator_providers WHERE session_id=? OR launch_key=?",
            (proof["sessionId"], proof["launchKey"]),
        ):
            raise DomainError("SWARM_PROVIDER_ALREADY_BOUND", 409)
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
                provider_id,
                encoded(proof["sessionBinding"]),
                now_ms(),
            ),
        )
        details = main_configuration(db, owner, cid)
        if rebuilt:
            details = {**details, "replacedFrom": original["launch_key"]}
        event(db, cid, "project.main.execution.changed", details)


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

    async def run(self, owner, sid, *, dispatch=None, reset=False, observe=False, half_open=False):
        key = (owner, sid)
        lock = self.locks.setdefault(key, asyncio.Lock())
        async with lock:
            return await self._run(owner, sid, dispatch, reset, observe, half_open)

    async def _run(self, owner, sid, dispatch, reset, observe, half_open=False):
        def start(db):
            team = group(db, owner, sid)
            last = attempts.latest(db, sid)
            fence = (
                last["fence_token"]
                if last and not (last["step"] == "complete" and last["status"] == "ok")
                else identity()
            )
            error = _evidence(db, team, reconcile=True)
            goal = pulse.recoverable_goal(db, sid) if half_open else None
            if goal and goal["stall_reason"] == EVIDENCE_PENDING:
                error = EVIDENCE_PENDING
            if team["archived"]:
                error = "SWARM_TEAM_UNAVAILABLE"
            reprobe_reason = (
                pulse.exhausted_reprobe_reason(db, goal, now_ms())
                if half_open and not observe and not error and goal
                else None
            )
            return team, fence, error, goal, reprobe_reason

        team, fence, error, goal, reprobe_reason = await self.db.call(start, write=True)
        opened_ms = goal["breaker_opened_ms"] if goal else None
        can_heal = not half_open or (
            opened_ms is not None
            and (goal["stall_reason"] != SELF_HEAL_EXHAUSTED or reprobe_reason is not None)
        )
        receipts = []
        recovery_failures = []
        reprobe_after_id = None

        async def record(step, status="ok", **detail):
            receipts.append(
                await self.db.call(
                    lambda db: attempts.record(
                        db, sid, fence, step, status, stamp=now_ms(), **detail
                    ),
                    write=True,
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
                try:
                    proof = await self.command("recovery-status", "--key", binding["launch_key"])
                except DomainError as exc:
                    if can_heal and exc.code in REBUILDABLE_BINDING_CODES:
                        observations.append(
                            {
                                "state": "rebuild_required",
                                "code": exc.code,
                                "sessionId": binding["session_id"],
                                "allowMetered": None,
                                "gatewayRouted": _gateway_routed(binding["executor"]),
                            }
                        )
                        continue
                    raise
                if (
                    proof.get("state") not in {"ready", "missing"}
                    or proof.get("sessionId") != binding["session_id"]
                    or proof.get("providerId") != binding["provider_id"]
                    or proof.get("executor") != binding["executor"]
                    or proof.get("configuredModel") != binding["model"]
                    or type(proof.get("allowMetered")) is not bool
                ):
                    raise DomainError(BINDING_CHANGED, 409)
                if not can_heal and proof.get("state") != "ready":
                    raise DomainError("SESSION_TARGET_NOT_FOUND", 409)
                observations.append(proof)
            await record(
                step,
                sessions=[
                    {
                        "sessionId": item["sessionId"],
                        "state": item["state"],
                        **({"code": item["code"]} if item.get("code") else {}),
                    }
                    for item in observations
                ],
            )

            step = "revival"
            prechecked_routes = {}

            def binding_routes(binding, observation):
                if not binding["model"]:
                    raise DomainError("MODEL_NOT_CONFIGURED", 409)
                if not _gateway_routed(binding["executor"], observation):
                    return []
                role = "worker" if binding.get("member_id") else "main"
                free_only = binding["executor"] == "claude" and not observation["allowMetered"]
                items = []
                for model in (binding["model"], observation.get("classifierModel")):
                    if model:
                        route = {
                            "executor": binding["executor"],
                            "model": model,
                            "role": role,
                            "freeOnly": free_only,
                        }
                        if route not in items:
                            items.append(route)
                return items

            def route_evidence_ok(evidence):
                return (
                    [item["layer"] for item in evidence] == ["configuration", "cache", "admission"]
                    and evidence[0]["status"] == "ok"
                    and evidence[-1]["status"] == "ok"
                )

            async def record_route_evidence(route, evidence):
                for receipt in evidence:
                    await record(
                        "route_" + receipt["layer"],
                        "blocked" if receipt["status"] == "blocked" else "ok",
                        route=route["model"],
                        result=receipt,
                    )
                if not route_evidence_ok(evidence):
                    raise DomainError(
                        public_error_code(evidence[-1].get("code"))
                        or "MODEL_GATEWAY_PREFLIGHT_UNCONFIRMED",
                        409,
                    )

            if can_heal:
                # Verify gateway routes before closing or launching replacement sessions so an
                # upstream outage fails cleanly at route preflight without poisoning workspaces.
                for binding, observation in zip(bindings, observations, strict=True):
                    if observation["state"] == "ready" or not _gateway_routed(
                        binding["executor"], observation
                    ):
                        continue
                    effective = observation
                    if observation.get("allowMetered") is None:
                        if binding["executor"] == "claude":
                            try:
                                origin = await self.command(
                                    "status", "--key", binding["launch_key"]
                                )
                            except DomainError:
                                continue
                            allow_metered = origin.get("specAllowMetered")
                            if type(allow_metered) is not bool:
                                continue
                            effective = {
                                **observation,
                                "allowMetered": allow_metered,
                                **(
                                    {"classifierModel": origin["classifierModel"]}
                                    if origin.get("classifierModel")
                                    and not observation.get("classifierModel")
                                    else {}
                                ),
                            }
                        else:
                            effective = {**observation, "allowMetered": False}
                    for route in binding_routes(binding, effective):
                        route_key = encoded(route)
                        if route_key in prechecked_routes:
                            continue
                        try:
                            evidence = await self.route_check(route)
                        except DomainError:
                            step = "route"
                            raise
                        if not route_evidence_ok(evidence):
                            step = "route"
                            await record_route_evidence(route, evidence)
                        prechecked_routes[route_key] = evidence
                if reprobe_reason is not None and any(
                    item["state"] != "ready" for item in observations
                ):
                    reprobe_version = pulse.current_runtime_version()
                    reprobe_receipt, reprobe_after_id = await self.db.call(
                        lambda db: attempts.record_with_id(
                            db,
                            sid,
                            fence,
                            attempts.EXHAUSTED_REPROBE_STEP,
                            "ok",
                            stamp=now_ms(),
                            reason=reprobe_reason,
                            **({"runtimeVersion": reprobe_version} if reprobe_version else {}),
                        ),
                        write=True,
                    )
                    receipts.append(reprobe_receipt)
                failure = None
                for index, observation in enumerate(observations):
                    binding = bindings[index]
                    if observation["state"] == "ready":
                        continue
                    try:
                        if observation["state"] == "missing":
                            try:
                                recovery, team, bindings = await self._revive(
                                    team,
                                    bindings,
                                    binding,
                                    fence,
                                    automatic=dispatch is not None or half_open,
                                    opened_ms=opened_ms,
                                    reprobe_after_id=reprobe_after_id,
                                )
                            except DomainError as exc:
                                if exc.code not in REBUILDABLE_BINDING_CODES:
                                    raise
                                reason = exc.code
                            else:
                                receipts.append(recovery)
                                observations[index] = {**observation, "state": "ready"}
                                continue
                        else:
                            reason = observation["code"]
                        recovery, team, bindings, refreshed = await self._rebuild(
                            team,
                            bindings,
                            binding,
                            fence,
                            reason=reason,
                            observation=observation,
                            opened_ms=opened_ms,
                            reprobe_after_id=reprobe_after_id,
                        )
                    except DomainError as exc:
                        if exc.code in RECOVERY_ABORT_CODES:
                            raise
                        recovery_failures.append(
                            {
                                "sessionId": binding["session_id"],
                                "code": public_error_code(exc.code) or UNCONFIRMED,
                            }
                        )
                        if failure is None or (
                            failure.code == SELF_HEAL_EXHAUSTED and exc.code != SELF_HEAL_EXHAUSTED
                        ):
                            failure = exc
                    else:
                        receipts.append(recovery)
                        observations[index] = refreshed
                if failure is not None:
                    raise failure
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
                for route in binding_routes(binding, observation):
                    if route not in routes:
                        routes.append(route)
            for route in routes:
                evidence = prechecked_routes.get(encoded(route))
                if evidence is None:
                    evidence = await self.route_check(route)
                await record_route_evidence(route, evidence)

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
                stamp = now_ms()
                extra_receipts = []
                if reset:
                    goal = pulse.recoverable_goal(db, sid)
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
                        pulse.reset_breaker(
                            db,
                            goal["delegation_id"],
                            state,
                            fence,
                            half_open=half_open,
                            stamp=stamp,
                        )
                        if half_open:
                            extra_receipts.append(
                                attempts.record(
                                    db,
                                    sid,
                                    fence,
                                    "half_open_probe",
                                    "ok",
                                    stamp=stamp,
                                    state=state,
                                )
                            )
                receipt = attempts.record(
                    db,
                    sid,
                    fence,
                    step,
                    "ok",
                    stamp=stamp,
                    **({"halfOpen": True} if half_open else {}),
                )
                if dispatch:
                    dispatch(db, None, fence)
                return [*extra_receipts, receipt]

            receipts.extend(await self.db.call(complete, write=True))
            self.wakeup.set()
            return {"swarmId": sid, "fenceToken": fence, "status": "ok", "steps": receipts}
        except Exception as exc:
            code = public_error_code(getattr(exc, "code", None)) or UNCONFIRMED
            if not isinstance(exc, DomainError):
                log.exception("Team preflight could not verify %s", step)

            def blocked(db):
                receipt = attempts.record(
                    db,
                    sid,
                    fence,
                    step,
                    "blocked",
                    stamp=now_ms(),
                    code=code,
                    tier=classify_fault(code),
                    **({"failedSessions": recovery_failures} if recovery_failures else {}),
                    **({"halfOpen": True} if half_open else {}),
                )
                if dispatch:
                    dispatch(db, code, fence)
                return receipt

            receipts.append(await self.db.call(blocked, write=True))
            self.wakeup.set()
            return {"swarmId": sid, "fenceToken": fence, "status": "blocked", "steps": receipts}

    async def _revive(
        self,
        team,
        bindings,
        binding,
        fence,
        *,
        automatic,
        opened_ms,
        reprobe_after_id=None,
    ):
        owner, sid, cid = team["owner_id"], team["id"], team["conversation_id"]
        target = f"member:{binding['member_id']}" if binding.get("member_id") else "main"
        max_attempts = 1 if reprobe_after_id is not None else attempts.SELF_HEAL_MAX_ATTEMPTS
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

        def record_exhaustion(db, stamp, count, **detail):
            attempts.record(
                db,
                sid,
                fence,
                attempts.REVIVAL_STEP,
                "blocked",
                stamp=stamp,
                target=target,
                code=SELF_HEAL_EXHAUSTED,
                recentAttempts=count,
                windowMs=attempts.SELF_HEAL_WINDOW_MS,
                limit=max_attempts,
                **detail,
            )

        def claim(db):
            check(db)
            stamp = now_ms()
            recent = 0
            if automatic:
                recent = attempts.recent_attempt_count(
                    db,
                    sid,
                    target,
                    attempts.REVIVAL_STARTED_STEP,
                    stamp,
                    opened_ms,
                    after_id=reprobe_after_id,
                )
                if recent >= max_attempts:
                    record_exhaustion(db, stamp, recent)
                    return None
            if not leases.claim(
                db,
                leases.directory_digest(directory),
                "swarm.recovery",
                sid,
                cid,
                reservation,
                stamp,
                lease_ms=RECOVERY_LEASE_MS,
            ):
                raise DomainError(leases.WAIT_REASON, 409)
            if automatic:
                attempts.record(
                    db,
                    sid,
                    fence,
                    attempts.REVIVAL_STARTED_STEP,
                    "ok",
                    stamp=stamp,
                    target=target,
                    sourceKey=binding["launch_key"],
                    previousSessionId=binding["session_id"],
                )
            return recent + 1

        lease_claimed = False
        try:
            attempt = await self.db.call(claim, write=True)
            if attempt is None:
                raise DomainError(SELF_HEAL_EXHAUSTED, 409)
            lease_claimed = True
            detail = {}
            try:
                proof = await prepare_revival(self.command, binding, recovery_receipt=detail)
            except Exception as exc:
                code = public_error_code(getattr(exc, "code", None)) or UNCONFIRMED
                if (
                    automatic
                    and attempt >= max_attempts
                    and code not in REBUILDABLE_BINDING_CODES
                    and code not in RECOVERY_ABORT_CODES
                ):
                    await self.db.call(
                        lambda db: record_exhaustion(db, now_ms(), attempt, lastError=code),
                        write=True,
                    )
                    raise DomainError(SELF_HEAL_EXHAUSTED, 409) from exc
                raise

            def commit(db):
                check(db)
                if not leases.held(db, reservation, now_ms()):
                    raise DomainError(leases.WAIT_REASON, 409)
                _bind(db, team, binding, proof)
                receipt = attempts.record(
                    db, sid, fence, "recovery_claim", "ok", stamp=now_ms(), **detail
                )
                current = group(db, owner, sid)
                return receipt, current, _bindings(db, current)

            return await self.db.call(commit, write=True)
        finally:
            if lease_claimed:
                await self.db.call(lambda db: leases.release(db, reservation), write=True)

    async def _rebuild(
        self,
        team,
        bindings,
        binding,
        fence,
        *,
        reason,
        observation=None,
        opened_ms=None,
        reprobe_after_id=None,
    ):
        owner, sid, cid = team["owner_id"], team["id"], team["conversation_id"]
        target = f"member:{binding['member_id']}" if binding.get("member_id") else "main"
        max_attempts = 1 if reprobe_after_id is not None else attempts.SELF_HEAL_MAX_ATTEMPTS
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
            stamp = now_ms()
            recent = attempts.recent_attempt_count(
                db,
                sid,
                target,
                attempts.REBUILD_STARTED_STEP,
                stamp,
                opened_ms,
                after_id=reprobe_after_id,
            )
            if recent >= max_attempts:
                # Commit the exhaustion receipt before raising so the write transaction is not rolled back.
                attempts.record(
                    db,
                    sid,
                    fence,
                    attempts.REBUILD_STEP,
                    "blocked",
                    stamp=stamp,
                    target=target,
                    reason=reason,
                    code=SELF_HEAL_EXHAUSTED,
                    recentAttempts=recent,
                    windowMs=attempts.SELF_HEAL_WINDOW_MS,
                    limit=max_attempts,
                )
                return None
            if not leases.claim(
                db,
                leases.directory_digest(directory),
                "swarm.recovery",
                sid,
                cid,
                reservation,
                stamp,
                lease_ms=RECOVERY_LEASE_MS,
            ):
                raise DomainError(leases.WAIT_REASON, 409)
            # Persist the started attempt atomically with the lease before any external close/launch.
            attempts.record(
                db,
                sid,
                fence,
                attempts.REBUILD_STARTED_STEP,
                "ok",
                stamp=stamp,
                target=target,
                reason=reason,
                sourceKey=binding["launch_key"],
                previousSessionId=binding["session_id"],
                attemptId=reservation,
            )
            return recent + 1

        lease_claimed = False
        try:
            attempt = await self.db.call(claim, write=True)
            if attempt is None:
                raise DomainError(SELF_HEAL_EXHAUSTED, 409)
            lease_claimed = True
            detail = {}
            try:
                proof = await prepare_rebuild(
                    self.command,
                    binding,
                    fence=fence,
                    observation=observation,
                    recovery_receipt=detail,
                    attempt_id=reservation,
                )
            except Exception as exc:
                err_code = public_error_code(getattr(exc, "code", None)) or UNCONFIRMED
                refusal = (
                    {"refusedAttemptId": reservation}
                    if isinstance(exc, RebuildCloseRefused)
                    else {}
                )
                await self.db.call(
                    lambda db: attempts.record(
                        db,
                        sid,
                        fence,
                        attempts.REBUILD_STEP,
                        "blocked",
                        stamp=now_ms(),
                        target=target,
                        reason=reason,
                        code=err_code,
                        **refusal,
                    ),
                    write=True,
                )
                if (
                    opened_ms is not None
                    and attempt >= max_attempts
                    and err_code not in pulse.TRANSIENT_RETRYABLE
                    and err_code not in RECOVERY_ABORT_CODES
                ):
                    raise DomainError(SELF_HEAL_EXHAUSTED, 409) from exc
                raise

            def commit(db):
                check(db)
                stamp = now_ms()
                if not leases.held(db, reservation, stamp):
                    raise DomainError(leases.WAIT_REASON, 409)
                _bind(db, team, binding, proof, rebuilt=True)
                receipt = attempts.record(
                    db,
                    sid,
                    fence,
                    attempts.REBUILD_STEP,
                    "ok",
                    stamp=stamp,
                    target=target,
                    reason=reason,
                    **detail,
                )
                current = group(db, owner, sid)
                refreshed = {
                    "state": "ready",
                    "sessionId": proof["sessionId"],
                    "providerId": (proof.get("sessionBinding") or {}).get("providerConversationId"),
                    "executor": proof["executor"],
                    "configuredModel": proof["configuredModel"],
                    "classifierModel": proof.get("classifierModel"),
                    "allowMetered": bool(detail.get("allowMetered")),
                    "gatewayRouted": _gateway_routed(proof["executor"], proof, observation),
                }
                return receipt, current, _bindings(db, current), refreshed

            return await self.db.call(commit, write=True)
        finally:
            if lease_claimed:
                await self.db.call(lambda db: leases.release(db, reservation), write=True)
