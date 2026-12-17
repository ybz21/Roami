"""Authenticated-host proxy endpoints for managed collaboration."""

import asyncio
import logging
from typing import Annotated, Literal

from fastapi import Depends, Header, Query, Request
from fastapi.responses import StreamingResponse
from pydantic import Field, StrictBool

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import EXECUTOR_PATTERN
from roami_agent.protocol.http import Payload
from roami_agent.protocol.swarm_memory import MEMORY_LIMIT_BYTES
from roami_agent.replies.approval_notices import notify_rejection
from roami_agent.server.swarm_socket_auth import SwarmSocketAuth
from roami_agent.server.swarm_stream import SwarmStreams
from roami_agent.spi import ScheduleTrigger, current_delegation, queue_schedule_trigger
from roami_agent.storage import approval_gate, swarm_pulse_view
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage import swarm_goal_schedules as schedules
from roami_agent.storage.swarm_repository import group

Owner = Annotated[str, Header(alias="X-Roami-Owner", min_length=1, max_length=200)]
log = logging.getLogger(__name__)


class GoalWake(Payload):
    delegationId: str = Field(min_length=1, max_length=200)
    key: str = Field(min_length=1, max_length=200)
    context: dict | None = None
    dryRun: bool = False


class ApprovalDecision(Payload):
    baseVersionId: str = Field(min_length=1, max_length=200)
    decision: Literal["approved", "rejected"]
    taskRevision: int = Field(strict=True, gt=0)
    manifestSha256: str = Field(pattern=r"^[0-9a-f]{64}$")
    idempotencyKey: str = Field(min_length=1, max_length=200)
    reason: str | None = Field(default=None, max_length=4000)


class CreateSwarm(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    name: str = Field(min_length=1, max_length=100)
    goal: str = Field(min_length=1, max_length=30000)
    mainConversationId: str | None = None
    target: dict | None = None


class DependencySpec(Payload):
    member: str = Field(min_length=1, max_length=80)
    revision: int = Field(default=1, ge=1)
    artifactId: str | None = None


class DeliverableSpec(Payload):
    kind: Literal["artifact", "external_action"]
    description: str = Field(min_length=1, max_length=1000)
    mimeType: str | None = Field(default=None, max_length=100)


class MemorySwarm(Payload):
    content: str = Field(max_length=MEMORY_LIMIT_BYTES)
    expectedSha256: str = Field(pattern=r"^[a-f0-9]{64}$")


class SwarmProfile(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)
    name: str = Field(min_length=1, max_length=100)
    logo: Literal["initial", "swarm", "broadcast", "target"] = "initial"


class WorkSpec(Payload):
    memberId: str | None = Field(
        default=None, min_length=1, max_length=200, exclude_if=lambda value: value is None
    )
    member: str = Field(min_length=1, max_length=80)
    executor: str = Field(pattern=EXECUTOR_PATTERN)
    title: str = Field(min_length=1, max_length=80)
    goal: str = Field(min_length=1, max_length=30000)
    acceptance: str = Field(min_length=1, max_length=8000)
    integration: bool = False
    deliverables: list[DeliverableSpec] = Field(default_factory=list, max_length=30)
    dependencies: list[DependencySpec] = Field(default_factory=list, max_length=100)


class RoleSpec(Payload):
    name: str = Field(min_length=1, max_length=80)
    executor: str = Field(pattern=EXECUTOR_PATTERN)
    duty: str = Field(min_length=1, max_length=8000)
    model: str | None = Field(default=None, min_length=1, max_length=300)


class RegisterMembers(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)
    members: list[RoleSpec] = Field(min_length=1, max_length=100)


class UpdateSwarmMember(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)
    name: str | None = Field(default=None, min_length=1, max_length=80)
    duty: str | None = Field(default=None, min_length=1, max_length=8000)
    executor: str | None = Field(default=None, pattern=EXECUTOR_PATTERN)
    model: str | None = Field(default=None, max_length=300)


class RetrySwarmMember(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)


class ChangeMembers(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)
    action: Literal["retire", "restore", "pause_intake", "resume_intake"]
    memberIds: list[Annotated[str, Field(min_length=1, max_length=200)]] = Field(
        min_length=1, max_length=100
    )
    removeFromDelegation: StrictBool = False


class ExecutionMember(Payload):
    memberId: str = Field(min_length=1, max_length=200)
    executor: str = Field(pattern=EXECUTOR_PATTERN)
    model: str | None = Field(default=None, min_length=1, max_length=300)
    preparedLaunchKey: str | None = Field(
        default=None, min_length=1, max_length=200, exclude_if=lambda value: value is None
    )


class MigrateExecution(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)
    members: list[ExecutionMember] = Field(min_length=1, max_length=100)


class MemberModelSelection(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    taskId: str = Field(min_length=1, max_length=200)
    expectedGeneration: int = Field(ge=1)
    expectedTaskRevision: int = Field(ge=1)
    expectedRunId: str = Field(min_length=1, max_length=200)
    expectedModel: str = Field(min_length=1, max_length=300)
    model: str = Field(min_length=1, max_length=200)
    allowMetered: StrictBool = False


class MemberExecutionRecovery(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    taskId: str = Field(min_length=1, max_length=200)
    expectedGeneration: int = Field(ge=1)
    expectedTaskRevision: int = Field(ge=1)
    expectedRunId: str = Field(min_length=1, max_length=200)
    expectedModel: str = Field(min_length=1, max_length=300)
    model: str = Field(min_length=1, max_length=200)
    preparedLaunchKey: str = Field(min_length=1, max_length=200)


class MemberContextRollover(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    taskId: str = Field(min_length=1, max_length=200)
    expectedGeneration: int = Field(ge=1)
    expectedTaskRevision: int = Field(ge=1)
    expectedRunId: str = Field(min_length=1, max_length=200)
    expectedModel: str = Field(min_length=1, max_length=300)
    preparedLaunchKey: str = Field(min_length=1, max_length=200)


class PlanSwarm(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)
    items: list[WorkSpec] = Field(min_length=1, max_length=100)


class DependenciesSwarm(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)
    workId: str = Field(min_length=1)
    dependencies: list[DependencySpec] = Field(default_factory=list, max_length=100)


class ControlSwarm(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    expectedRevision: int = Field(ge=1)
    action: Literal["pause", "resume", "stop", "archive", "pause_work", "resume_work"]


class PostSwarm(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    text: str = Field(min_length=1, max_length=8000)
    workId: str | None = None
    taskRevision: int | None = Field(default=None, ge=1)
    kind: Literal["progress", "question", "blocker", "handoff", "reply"] | None = None
    messageKey: str | None = Field(default=None, min_length=1, max_length=200)
    replyTo: int | None = Field(default=None, ge=1)
    recipientMemberId: str | None = Field(default=None, min_length=1, max_length=200)
    recipient: str | None = Field(default=None, min_length=1, max_length=200)
    audience: Literal["member"] | None = None


class SendSwarm(PostSwarm):
    pass


class MemberIdentity(Payload):
    taskId: str = Field(min_length=1, max_length=200)
    runId: str = Field(min_length=1, max_length=200)
    taskRevision: int = Field(ge=1, strict=True)


class MemberCredential(MemberIdentity):
    pane: str = Field(min_length=1, max_length=200)


class MemberSessionDiscovery(Payload):
    pane: str = Field(min_length=1, max_length=200)
    swarmId: str | None = Field(default=None, min_length=1, max_length=200)
    sessionId: str | None = Field(default=None, min_length=1, max_length=200)


class MemberPost(PostSwarm, MemberIdentity):
    taskRevision: int = Field(ge=1, strict=True)
    yieldToMain: bool = Field(default=False, strict=True, exclude_if=lambda value: value is False)


class MemberInbox(MemberIdentity):
    before: int | None = Field(default=None, ge=1)
    limit: int = Field(default=20, ge=1, le=100)


def mount_swarm_routes(app, runtime, *, socket_auth=None):
    @app.post("/v1/swarms/{sid}/goal/wake")
    async def goal_wake(sid: str, body: GoalWake, owner: Owner):
        def submit(db):
            goal = current_delegation(db, owner, sid, body.delegationId, allow_paused=True)
            if body.context is None:
                trigger, receipt_fields = ScheduleTrigger(body.delegationId, {"key": body.key}), {}
            elif runtime.plugin.schedule_context:
                trigger, receipt_fields = runtime.plugin.schedule_context(goal, body.context)
            else:
                raise DomainError("SWARM_WAKE_CONTEXT_UNAVAILABLE", 409)
            if body.dryRun:
                return {
                    "state": "prepared",
                    "delivered": False,
                    "swarmId": sid,
                    "scheduleTrigger": trigger.marker(),
                    **receipt_fields,
                }
            queued = queue_schedule_trigger(db, owner, sid, body.delegationId, trigger)
            if runtime.plugin.on_schedule and body.context is not None:
                runtime.plugin.on_schedule(db, queued["jobId"])
            return {"state": "accepted", "delivered": True, **queued, **receipt_fields}

        result = await runtime.db.call(submit, write=not body.dryRun)
        if not body.dryRun:
            runtime.wakeup.set()
        return {"data": result}

    authority = socket_auth if socket_auth is not None else SwarmSocketAuth()
    streams = SwarmStreams(runtime)
    if hasattr(runtime.swarms, "add_message_listener"):
        runtime.swarms.add_message_listener(streams.publish_message)

    async def host_owner(request: Request, owner: Owner):
        authority.require_host(request)
        return owner

    HostOwner = Annotated[str, Depends(host_owner)]

    @app.get("/v1/swarms")
    async def list_swarms(owner: Owner):
        return {"data": await runtime.swarms.list(owner)}

    @app.post("/v1/swarms")
    async def create_swarm(body: CreateSwarm, owner: HostOwner):
        return {"data": await runtime.swarms.create(owner, body.model_dump(exclude_none=True))}

    @app.get("/v1/swarms/{sid}")
    async def swarm_snapshot(sid: str, owner: Owner):
        return {"data": await runtime.swarms.snapshot(owner, sid, include_roster=True)}

    @app.get("/v1/swarms/{sid}/pulse")
    async def swarm_pulse(sid: str, owner: Owner):
        return {"data": await runtime.db.call(lambda db: swarm_pulse_view.snapshot(db, owner, sid))}

    @app.get("/v1/swarms/{sid}/schedule")
    async def swarm_schedule(sid: str, owner: Owner):
        return {"data": await runtime.db.call(lambda db: schedules.view(db, owner, sid))}

    @app.put("/v1/swarms/{sid}/schedule")
    async def save_swarm_schedule(sid: str, body: dict, owner: HostOwner):
        saved = await runtime.db.call(lambda db: schedules.save(db, owner, sid, body), write=True)
        runtime.wakeup.set()
        return {"data": saved}

    @app.post("/v1/swarms/{sid}/recovery/run")
    async def recover_swarm(sid: str, owner: HostOwner):
        return {"data": await runtime.preflight.recover(owner, sid)}

    @app.get("/v1/swarms/{sid}/approvals")
    async def swarm_approvals(sid: str, owner: Owner):
        def read(db):
            group(db, owner, sid)
            return approval_gate.pending_cards(db, owner, sid)

        return {"data": await runtime.db.call(read)}

    @app.post("/v1/swarms/{sid}/approvals/{intent_id}/decision")
    async def decide_approval(
        sid: str, intent_id: str, body: ApprovalDecision, owner: HostOwner, request: Request
    ):
        evidence = authority.host_evidence(request)

        def write(db):
            team = group(db, owner, sid)
            result, conflict = approval_gate.decide(
                db,
                owner,
                sid,
                intent_id,
                base_version_id=body.baseVersionId,
                decision=body.decision,
                task_revision=body.taskRevision,
                manifest_sha256=body.manifestSha256,
                idempotency_key=body.idempotencyKey,
                authority_evidence=evidence,
                reason=body.reason,
            )
            if result:
                notify_rejection(db, team, result)
            return result, conflict

        decision, conflict = await runtime.db.call(write, write=True)
        if conflict:
            raise DomainError(conflict, 409)
        runtime.wakeup.set()
        try:
            await runtime.db.call(
                lambda db: pulse.refresh_approval_state(db, group(db, owner, sid)),
                write=True,
            )
        except Exception:
            log.exception("Could not refresh the goal after recording approval %s", decision["id"])
        return {
            "data": {
                key: decision[column]
                for key, column in (
                    ("decisionId", "id"),
                    ("intentId", "intent_id"),
                    ("baseVersionId", "base_version_id"),
                    ("decision", "decision"),
                    ("reason", "reason"),
                    ("taskRevision", "task_revision"),
                    ("manifestSha256", "manifest_sha256"),
                    ("decidedMs", "decided_ms"),
                )
            }
        }

    @app.get("/v1/swarms/{sid}/members")
    async def members(sid: str, owner: Owner):
        value = await runtime.swarms.snapshot(owner, sid, include_memory=False)
        return {"data": value["members"]}

    @app.get("/v1/swarms/{sid}/posts")
    async def swarm_posts(
        sid: str,
        owner: Owner,
        before: int | None = Query(None, ge=1),
        after: int | None = Query(None, ge=1),
        limit: int = Query(50, ge=1, le=100),
    ):
        return {
            "data": await runtime.swarms.posts(owner, sid, before=before, after=after, limit=limit)
        }

    @app.get("/v1/swarms/{sid}/inbox")
    async def swarm_inbox(
        sid: str,
        owner: Owner,
        memberId: str | None = None,
        before: int | None = Query(None, ge=1),
        limit: int = Query(20, ge=1, le=100),
    ):
        return {
            "data": await runtime.swarms.inbox(
                owner, sid, {"memberId": memberId, "before": before, "limit": limit}
            )
        }

    @app.post("/v1/swarms/{sid}/members")
    async def register_members(sid: str, body: RegisterMembers, owner: HostOwner):
        return {"data": await runtime.swarms.register_members(owner, sid, body.model_dump())}

    @app.patch("/v1/swarms/{sid}/members/{member_id}")
    async def update_member(sid: str, member_id: str, body: UpdateSwarmMember, owner: HostOwner):
        return {
            "data": await runtime.swarms.update_member(
                owner, sid, member_id, body.model_dump(exclude_unset=True)
            )
        }

    @app.post("/v1/swarms/{sid}/members/{member_id}/retry")
    async def retry_member(sid: str, member_id: str, body: RetrySwarmMember, owner: HostOwner):
        return {"data": await runtime.swarms.retry_member(owner, sid, member_id, body.model_dump())}

    @app.post("/v1/swarms/{sid}/members/lifecycle")
    async def change_members(sid: str, body: ChangeMembers, owner: HostOwner):
        return {
            "data": await runtime.swarms.change_members(
                owner, sid, body.model_dump(exclude_defaults=True)
            )
        }

    @app.post("/v1/swarms/{sid}/execution-migrations")
    async def migrate_execution(sid: str, body: MigrateExecution, owner: HostOwner):
        return {"data": await runtime.swarms.migrate_execution(owner, sid, body.model_dump())}

    @app.post("/v1/swarms/{sid}/members/{member_id}/model", status_code=202)
    async def select_member_model(
        sid: str, member_id: str, body: MemberModelSelection, owner: HostOwner
    ):
        return {
            "data": await runtime.member_model_selections.request(
                owner, sid, member_id, body.model_dump(exclude_defaults=True)
            )
        }

    @app.delete("/v1/swarms/{sid}/members/{member_id}/model")
    async def cancel_member_model(
        sid: str,
        member_id: str,
        owner: HostOwner,
        commandKey: str = Query(min_length=1, max_length=200),
    ):
        return {
            "data": await runtime.member_model_selections.cancel(owner, sid, member_id, commandKey)
        }

    @app.post("/v1/swarms/{sid}/members/{member_id}/model/reconcile")
    async def reconcile_member_model(
        sid: str,
        member_id: str,
        owner: HostOwner,
        commandKey: str = Query(min_length=1, max_length=200),
    ):
        return {
            "data": await runtime.member_model_selections.reconcile(
                owner, sid, member_id, commandKey
            )
        }

    @app.put("/v1/swarms/{sid}/members/{member_id}/execution")
    async def recover_member_execution(
        sid: str, member_id: str, body: MemberExecutionRecovery, owner: HostOwner
    ):
        from roami_agent.dispatch.swarm_member_recovery import recover_member

        return {
            "data": await recover_member(runtime.swarms, owner, sid, member_id, body.model_dump())
        }

    @app.post("/v1/swarms/{sid}/members/{member_id}/context-rollover")
    async def rollover_member_context(
        sid: str, member_id: str, body: MemberContextRollover, owner: HostOwner
    ):
        from roami_agent.dispatch.swarm_context_rollover import rollover_member

        return {
            "data": await rollover_member(runtime.swarms, owner, sid, member_id, body.model_dump())
        }

    @app.get("/v1/swarms/{sid}/members/{member_id}")
    async def member(
        sid: str,
        member_id: str,
        request: Request,
        owner: Owner,
        before: int | None = Query(None, ge=1),
        limit: int = Query(20, ge=1, le=50),
    ):
        return {
            "data": await runtime.swarms.member(
                owner,
                sid,
                member_id,
                before=before,
                limit=limit,
                include_private_requests=authority.is_host(request),
            )
        }

    @app.get("/v1/swarms/{sid}/members/{member_id}/messages")
    async def member_messages(
        sid: str,
        member_id: str,
        owner: HostOwner,
        before: int | None = Query(None, ge=1),
        limit: int = Query(50, ge=1, le=100),
    ):
        return {
            "data": await runtime.swarms.member_messages(
                owner, sid, member_id, before=before, limit=limit
            )
        }

    @app.post("/v1/swarms/{sid}/plan")
    async def swarm_plan(sid: str, body: PlanSwarm, owner: HostOwner):
        return {"data": await runtime.swarms.plan(owner, sid, body.model_dump())}

    @app.post("/v1/swarms/{sid}/dependencies")
    async def dependencies_swarm(sid: str, body: DependenciesSwarm, owner: HostOwner):
        return {
            "data": await runtime.swarms.dependencies(
                owner, sid, body.model_dump(exclude_none=True)
            )
        }

    @app.post("/v1/swarms/{sid}/control")
    async def swarm_control(sid: str, body: ControlSwarm, owner: HostOwner):
        return {"data": await runtime.swarms.control(owner, sid, body.model_dump())}

    @app.put("/v1/swarms/{sid}/memory")
    async def swarm_memory(sid: str, body: MemorySwarm, owner: HostOwner):
        return {"data": await runtime.swarms.memory_write(owner, sid, body.model_dump())}

    @app.put("/v1/swarms/{sid}/profile")
    async def swarm_profile(sid: str, body: SwarmProfile, owner: HostOwner):
        return {
            "data": await runtime.swarms.update_profile(
                owner, sid, body.model_dump(exclude_unset=True)
            )
        }

    @app.post("/v1/swarms/{sid}/messages")
    async def swarm_message(sid: str, body: SendSwarm, owner: HostOwner):
        return {"data": await runtime.swarms.send(owner, sid, body.model_dump(exclude_none=True))}

    @app.post("/v1/swarms/member-session")
    async def member_session(body: MemberSessionDiscovery, request: Request, owner: Owner):
        return {"data": await authority.discover_member_session(runtime, request, owner, body)}

    @app.post("/v1/swarms/{sid}/member-credential")
    async def member_credential(sid: str, body: MemberCredential, request: Request, owner: Owner):
        token = await authority.credential(runtime, request, owner, sid, body)
        return {"data": {"credential": token}}

    @app.post("/v1/swarms/{sid}/member-inbox")
    async def member_inbox(sid: str, body: MemberInbox, request: Request, owner: Owner):
        binding = authority.member_binding(request, owner, sid, body)
        return {
            "data": await runtime.swarms.inbox(
                owner,
                sid,
                {"before": body.before, "limit": body.limit},
                binding=binding,
                require_current=True,
            )
        }

    @app.post("/v1/swarms/{sid}/member-posts")
    async def member_post(sid: str, body: MemberPost, request: Request, owner: Owner):
        binding = authority.member_binding(request, owner, sid, body)
        return {
            "data": await runtime.swarms.post(
                owner,
                sid,
                body.model_dump(
                    exclude={"taskId", "runId", "taskRevision", "workId"}, exclude_none=True
                ),
                binding=binding,
                require_current=True,
            )
        }

    @app.get("/v1/swarms/{sid}/events")
    async def swarm_events(
        sid: str,
        request: Request,
        owner: Owner,
        after: int = Query(default=0, ge=0),
        format: Literal["snapshot", "delta"] = "snapshot",
    ):
        team = await runtime.swarms.identity(owner, sid)

        async def stream():
            cursor = after
            message_cursor = after
            has_base = False
            async with streams.subscribe(owner, sid, team["mainConversationId"]) as (shared, wake):
                while not await request.is_disconnected():
                    wake.clear()
                    emitted = False
                    message_cursor, message_frames = shared.pending_messages(message_cursor)
                    if message_frames:
                        for message_frame in message_frames:
                            yield message_frame
                        emitted = True
                    cursor, frames = shared.update(
                        cursor, incremental=format == "delta", has_base=has_base
                    )
                    if frames:
                        for item_frame in frames:
                            yield item_frame
                        has_base = True
                        message_cursor = max(message_cursor, cursor)
                        emitted = True
                    if emitted:
                        continue
                    try:
                        await asyncio.wait_for(wake.wait(), timeout=10)
                    except TimeoutError:
                        yield ": heartbeat\n\n"

        return StreamingResponse(
            stream(),
            media_type="text/event-stream",
            headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
        )
