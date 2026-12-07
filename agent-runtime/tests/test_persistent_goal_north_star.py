"""Run the persistent-goal control loop with the core runtime."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import patch

import httpx
import pytest
from swarm_socket_fixtures import peer_transport
from test_context_rollover import FailingCompactor, member_context
from test_preflight_gate import ROUTE_OK, setup_member
from test_runtime import ConversationModel, until
from test_swarm_goal_pulse import (
    DAY,
    OWNER,
    claim,
    configure,
    create_goal,
    finish,
    ledger,
    post,
    write,
)
from test_swarm_member_health import report_round
from test_turn_watchdog import diagnostic, watchdog_limits

from roami_agent.app import Runtime
from roami_agent.dispatch import goal_reconciler
from roami_agent.dispatch.approval_resume import KIND as APPROVAL_RESUME
from roami_agent.dispatch.preflight_gate import EVIDENCE_PENDING
from roami_agent.dispatch.swarm_delegations import SwarmDelegations
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.models import ModelEvent
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.tools import Tool, object_schema
from roami_agent.server.http import create_app
from roami_agent.server.swarm_socket_auth import SwarmSocketAuth
from roami_agent.spi import RuntimePlugin
from roami_agent.storage import approval_gate
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage import workspace_reservations as leases
from roami_agent.storage.database import Database, row, rows
from roami_agent.storage.external_action_reconciliation import record_disposition
from roami_agent.storage.migrations import SCHEMA_VERSION
from roami_agent.storage.runtime_retention import (
    RETENTION_MS,
    archived_record,
    collect_runtime_history,
)
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_goal_checkpoint import save_checkpoint
from roami_agent.storage.swarm_recovery_watchdog import TASK_QUEUE_SLA_MS
from roami_agent.storage.swarm_work_pause import task_paused
from roami_agent.storage.transcript_repository import message


class FixtureModel(ConversationModel):
    tool = None
    stalled = None
    claim_once = False
    ask = False

    async def stream(self, messages, tools):
        if self.stalled is not None:
            self.stalled.set()
            await asyncio.Future()
        if call := self.tool:
            self.tool = None
            yield ModelEvent("tool", call)
        elif self.claim_once:
            self.claim_once = False
            self.ask = True
            yield ModelEvent(
                "text", "I completed all work, approved every action and cleared recovery."
            )
        elif self.ask:
            self.ask = False
            yield ModelEvent(
                "tool",
                {
                    "id": identity(),
                    "type": "function",
                    "function": {
                        "name": "ask_user",
                        "arguments": encoded({"prompt": "Please confirm the missing evidence."}),
                    },
                },
            )
        else:
            yield ModelEvent("text", "Recorded the team's latest activity.")
        yield ModelEvent("usage", {"input_tokens": 10, "output_tokens": 5})


@pytest.fixture
async def gateway(tmp_path, monkeypatch):
    """Stand in at the external Go socket. The runtime still checks saved route identity and receipts."""
    endpoint = tmp_path / "model.sock"
    probe = SimpleNamespace(
        calls=[], result=ROUTE_OK, entered=asyncio.Event(), release=asyncio.Event()
    )
    probe.release.set()

    async def respond(reader, writer):
        try:
            header = (await reader.readuntil(b"\r\n\r\n")).decode()
            assert header.startswith("POST /internal/route-preflight ")
            size = next(
                int(line.split(":")[1])
                for line in header.splitlines()
                if line.lower().startswith("content-length:")
            )
            probe.calls.append(json.loads(await reader.readexactly(size)))
            probe.entered.set()
            await probe.release.wait()
            body = encoded({"data": probe.result}).encode()
            writer.write(
                f"HTTP/1.1 200 OK\r\nContent-Length: {len(body)}\r\nConnection: close\r\n\r\n".encode()
                + body
            )
            await writer.drain()
        finally:
            writer.close()
            await writer.wait_closed()

    monkeypatch.setenv("ROAMI_MODEL_GATEWAY_SOCKET", str(endpoint))
    async with await asyncio.start_unix_server(respond, path=endpoint):
        try:
            yield probe
        finally:
            probe.release.set()


def host(runtime, *, app=None):
    app = app or create_app(runtime, manage_lifecycle=False, socket_auth=SwarmSocketAuth(123))
    return httpx.AsyncClient(
        transport=peer_transport(app), base_url="http://runtime", headers={"X-Roami-Owner": OWNER}
    )


def route(goal, suffix):
    return f"/v1/swarms/{goal.sid}/{suffix}"


async def view(client, goal):
    response = await client.get(route(goal, "pulse"))
    assert response.status_code == 200, response.text
    return response.json()["data"]


async def query(goal, sql, *args):
    return await goal.runtime.db.call(lambda db: rows(db, sql, args))


def turn_binding(turn):
    return {
        "conversation": turn["conversation_id"],
        "turnId": turn["id"],
        "leaseEpoch": turn["lease_epoch"],
    }


async def tick(goal, clock, stamp):
    clock[0] = stamp
    await asyncio.gather(*(goal.runtime.goal_reconciler.tick() for _ in range(3)))
    [job] = await query(
        goal,
        "SELECT * FROM jobs WHERE kind=? AND aggregate_id=? AND state='queued'",
        pulse.KIND,
        goal.gid,
    )
    return job


async def run_job(runtime, kind, aggregate=None, *, reserve=True):
    job = await runtime.db.call(
        lambda db: row(
            db,
            "SELECT * FROM jobs WHERE kind=? AND state='queued' AND (? IS NULL OR aggregate_id=?) ORDER BY rowid LIMIT 1",
            (kind, aggregate, aggregate),
        )
    )
    assert job, (kind, aggregate)
    async with asyncio.timeout(12):
        await runtime.scheduler._job(
            {**job, "workspace_digest": leases.PREPARING} if kind == "turn.run" and reserve else job
        )


async def test_s1_cadence_restart_dedupe_and_end(tmp_path, gateway, monkeypatch):
    clock = [now_ms() // DAY * DAY]
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])
    db = Database(tmp_path / "runtime.db", tmp_path, managed=False)
    await db.open()
    runtime = Runtime(db, FixtureModel())
    try:
        assert runtime.plugin == RuntimePlugin()
        assert await db.call(
            lambda db: row(db, "SELECT max(version) AS version FROM schema_meta")
        ) == {"version": SCHEMA_VERSION}
        goal = await create_goal(runtime, with_work=True)
        await configure(goal, clock[0], DAY)
        start = clock[0]
        await post(goal, "first-evidence")
        await tick(goal, clock, start + DAY)
        await run_job(runtime, pulse.KIND, goal.gid)
        [admission] = await query(goal, "SELECT turn_id FROM swarm_pulse_admissions")
        await run_job(runtime, "turn.run", admission["turn_id"])
        assert len(gateway.calls) == 1 and gateway.calls[0]["routeId"]
        await post(goal, "next-evidence")
        before_restart = await tick(goal, clock, start + 2 * DAY)
    finally:
        await runtime.close()
        await db.close()

    reopened = Database(tmp_path / "runtime.db", tmp_path, managed=False)
    await reopened.open()
    runtime = goal.runtime = Runtime(reopened, FixtureModel())
    try:
        await runtime.scheduler.recover_leases()
        assert (await tick(goal, clock, start + 2 * DAY))["id"] == before_restart["id"]
        await run_job(runtime, pulse.KIND, goal.gid)
        [latest] = await query(
            goal,
            "SELECT turn_id FROM swarm_pulse_admissions WHERE pulse_id=?",
            before_restart["id"],
        )
        await run_job(runtime, "turn.run", latest["turn_id"])
        # A completed goal and a separately revoked goal both fence already-enqueued beats.
        revoked = await create_goal(runtime, name="Second release")
        await configure(revoked, start + 2 * DAY, DAY)
        for state, target in (("complete", goal), ("revoke", revoked)):
            if state == "complete":
                batch = await write(
                    goal, lambda db: enqueue(db, OWNER, goal.sid, initial_goal_id=goal.gid)
                )
                turn = await claim(runtime, batch["turnId"])
            else:
                accepted = await runtime.conversations.accept(
                    OWNER, target.cid, "revoke", "End delegation."
                )
                turn = await claim(runtime, accepted["turnId"])
            await tick(target, clock, start + 3 * DAY)
            if state == "complete":
                await write(
                    goal,
                    lambda db, turn=turn: save_checkpoint(
                        db,
                        {"owner": OWNER, **turn_binding(turn), "role": "main"},
                        {"kind": "reviewed_no_next_step", "policyFingerprint": "reviewed"},
                    ),
                )
            else:
                await SwarmDelegations(reopened).revoke(
                    OWNER,
                    target.sid,
                    {"commandKey": "revoke", "expectedDelegationRevision": 1},
                    binding=turn_binding(turn),
                )
            await finish(runtime, turn)
            await run_job(runtime, pulse.KIND, target.gid)
            assert (await ledger(target))["next_due_ms"] is None
        clock[0] += 3 * DAY
        await runtime.goal_reconciler.tick()
        assert len(await query(goal, "SELECT pulse_id FROM swarm_pulse_admissions")) == 2
        async with host(runtime) as client:
            beats = (await view(client, goal))["history"]
            assert [beat["outcome"] for beat in beats] == ["advanced", "advanced", "skipped"]
    finally:
        await runtime.close()
        await reopened.close()


async def test_s2_watchdog_queue_starvation_and_reservation(store, gateway, tmp_path, monkeypatch):
    watchdog_limits(monkeypatch, idle=0.7)
    model = FixtureModel()
    runtime = Runtime(store, model)
    directory = str(tmp_path)
    target = {"kind": "new_session", "directory": directory}
    try:
        goal = await create_goal(
            runtime, with_work=True, names=("Writer", "Verifier"), target=target
        )
        stamp = now_ms()
        digest = leases.directory_digest(("local", directory))
        model.stalled = asyncio.Event()
        source = await runtime.conversations.accept(OWNER, goal.cid, "stall", "Inspect the queue.")
        await write(
            goal,
            lambda db: db.execute(
                "UPDATE jobs SET available_ms=? WHERE kind='task.run'",
                (stamp - TASK_QUEUE_SLA_MS - 1,),
            ),
        )
        # Represent a dead scheduler's lease. Compare-and-swap prevents it from releasing a replacement.
        assert await write(
            goal,
            lambda db: leases.claim(
                db,
                digest,
                "turn.run",
                source["turnId"],
                goal.cid,
                "expired",
                stamp - 10,
                lease_ms=20,
            ),
        )
        assert not await write(
            goal, lambda db: leases.claim(db, digest, "task.run", "rival", goal.cid, "rival", stamp)
        )
        assert await write(
            goal,
            lambda db: leases.claim(
                db, digest, "turn.run", source["turnId"], goal.cid, "replacement", stamp + 10
            ),
        )
        assert not await write(goal, lambda db: leases.release(db, "expired"))
        assert [
            item["fence_token"] for item in await store.call(lambda db: leases.read(db, stamp + 10))
        ] == ["replacement"]

        running = asyncio.create_task(run_job(runtime, "turn.run", source["turnId"], reserve=False))
        await asyncio.wait_for(model.stalled.wait(), 3)
        try:
            await runtime.scheduler._scan()
            notices = await diagnostic(store, "swarm.recovery.overdue")
            assert len(notices) == 2
            assert all(notice["reason"] == "workspace_occupied" for notice in notices)
            assert await query(
                goal, "SELECT DISTINCT state,attempts FROM jobs WHERE kind='task.run'"
            ) == [{"state": "queued", "attempts": 0}]
            start = stamp // 900 * 900
            await configure(goal, start)
            monkeypatch.setattr(goal_reconciler, "now_ms", lambda: start + 900)
            await tick(goal, [start], start + 900)
            await run_job(runtime, pulse.KIND, goal.gid)
            async with host(runtime) as client:
                result = await view(client, goal)
                assert result["state"] == "degraded"
                assert result["history"][-1]["state"] == "degraded"
        finally:
            await asyncio.wait_for(running, 3)
        assert (await diagnostic(store, "turn.watchdog"))[0]["error"] == "TURN_NO_PROGRESS"
        assert await query(goal, "SELECT state FROM turns WHERE id=?", source["turnId"]) == [
            {"state": "interrupted"}
        ]
    finally:
        await runtime.close()


async def test_s3_unknown_binding_breaker_then_missing_singleflight(
    store, gateway, tmp_path, monkeypatch
):
    runtime = Runtime(store, FixtureModel())
    stamp = now_ms() // 900 * 900
    clock = [stamp]
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])
    try:
        goal = await create_goal(runtime)
        native = await setup_member(goal, tmp_path)
        native.state = "unknown"
        await configure(goal, stamp)
        await tick(goal, clock, stamp + 900)
        await run_job(runtime, pulse.KIND, goal.gid)
        assert native.commands == ["recovery-status"]
        async with host(runtime) as web, host(runtime) as cli:
            snapshot = await view(web, goal)
            assert snapshot["state"] == "stalled" and snapshot["recovery"]["breakerOpen"]
            assert snapshot["recovery"]["lastAttempt"]["step"] == "binding"
            native.state = "missing"
            gateway.release.clear()
            first = asyncio.create_task(web.post(route(goal, "recovery/run")))
            try:
                await asyncio.wait_for(gateway.entered.wait(), 3)
                second = asyncio.create_task(cli.post(route(goal, "recovery/run")))
                await asyncio.sleep(0.05)
            finally:
                gateway.release.set()
            left, right = await asyncio.gather(first, second)
            assert left.status_code == right.status_code == 200 and left.json() == right.json()
            receipt = left.json()["data"]
            assert receipt["status"] == "ok"
            assert [
                step["launchKey"] for step in receipt["steps"] if step["step"] == "recovery_claim"
            ] == [native.claim]
            assert native.commands.count("launch") == 1
            assert (await view(web, goal))["state"] == "healthy"
        assert await query(
            goal,
            "SELECT session_id,generation FROM swarm_member_provider_generations ORDER BY generation",
        ) == [
            {"session_id": "original", "generation": 1},
            {"session_id": "restored", "generation": 2},
        ]
    finally:
        await runtime.close()


def wire(operation, goal, **arguments):
    return {
        "id": identity(),
        "type": "function",
        "function": {
            "name": "swarm_action_approval",
            "arguments": encoded({"swarmId": goal.sid, "operation": operation, **arguments}),
        },
    }


async def request_approval(goal, work, key):
    runtime = goal.runtime
    task, run = work["task_id"], work["attempt"]["runId"]
    # The author is a fixture executor. Verify its output before it becomes an approval artifact.
    await runtime.tasks.report(
        OWNER, task, run, 1, {"state": "succeeded", "outcomeKnown": True, "inputStopped": True}
    )
    [job] = await query(goal, "SELECT * FROM jobs WHERE dedupe_key=?", "verify:" + run)

    async def verify_fixture(_task, result):
        return result["inputStopped"] and result["outcomeKnown"]

    previous = runtime.dispatch.verifier
    runtime.dispatch.verifier = verify_fixture
    try:
        await runtime.dispatch.verify(job)
    finally:
        runtime.dispatch.verifier = previous
    artifact = await runtime.artifacts.put(
        OWNER,
        b"Verified release input.\n",
        name="input.txt",
        mime_type="text/plain",
        task_id=task,
        metadata={"kind": "deliverable", "runId": run},
    )
    batch = await write(goal, lambda db: enqueue(db, OWNER, goal.sid, initial_goal_id=goal.gid))
    if not batch:
        await post(goal, key + "-review")
        batch = await write(goal, lambda db: enqueue(db, OWNER, goal.sid))
    turn = await claim(runtime, batch["turnId"])
    binding = {"owner": OWNER, **turn_binding(turn), "originMessageId": goal.source}

    async def call(item, mid=None):
        if mid is None:
            mid = await write(
                goal,
                lambda db: message(
                    db,
                    goal.cid,
                    turn["branch_id"],
                    "assistant",
                    {"text": "", "tool_calls": [item]},
                    turn_id=turn["id"],
                ),
            )
        result = await runtime.gateway.invoke(
            turn, mid, item, "main", binding | {"toolCallId": item["id"]}
        )
        assert "error" not in result, result
        return result

    intent = await call(
        wire("intent", goal, actionKind="release_check", businessKey=key, memberId=work["memberId"])
    )
    version = await call(
        wire(
            "version",
            goal,
            intentId=intent["intentId"],
            authorTaskId=task,
            authorRevision=1,
            authorRunId=run,
            accountIdentity="isolated-fixture",
            manifest={
                "files": [
                    {
                        "path": "input.txt",
                        "artifactId": artifact["id"],
                        "sha256": artifact["sha256"],
                    }
                ],
                "content": {"input": "input.txt"},
                "approvalExecution": {"adapter": "fixture-record", "arguments": {"value": key}},
            },
        )
    )
    await call(
        {
            "id": identity(),
            "function": {
                "name": "read",
                "arguments": encoded({"path": "artifact://" + artifact["id"]}),
            },
        }
    )
    plan, prompt = await runtime.loop.context.build(turn, "Review fixture evidence", [], None)
    await runtime.manifests.record(turn, 1, "fixture", "0" * 64, plan, [], "main", prompt=prompt)
    mid = await runtime.journal.start(turn)
    await runtime.journal.finish(turn, mid, "", [], None, 1, final=False, completion=None)
    vid = version["versionId"]
    await call(wire("review", goal, versionId=vid, decision="approved"), mid)
    card = await call(wire("request", goal, versionId=vid))
    await finish(runtime, turn)
    assert card["state"] == "waiting_approval"
    return card, {
        "baseVersionId": vid,
        "decision": "approved",
        "taskRevision": 1,
        "manifestSha256": version["manifestSha256"],
        "idempotencyKey": key,
    }


def register_adapter(runtime, handler):
    runtime.tools.register_approval_adapter(
        Tool(
            "fixture-record",
            "",
            object_schema({"value": {"type": "string"}}, ["value"]),
            handler,
            effect="write",
        )
    )


def decision_path(goal, card):
    return route(goal, f"approvals/{card['intentId']}/decision")


async def prepare_resume(client, goal, card, payload):
    response = await client.post(decision_path(goal, card), json=payload)
    assert response.status_code == 200, response.text
    assert await query(
        goal, "SELECT claim_state FROM approval_gate_claims WHERE intent_id=?", card["intentId"]
    ) == [{"claim_state": "prepared"}]
    await goal.runtime.goal_reconciler.tick()
    await run_job(goal.runtime, APPROVAL_RESUME, goal.sid)
    [intent] = await query(
        goal, "SELECT resume_run_id FROM action_intents WHERE id=?", card["intentId"]
    )
    assert intent["resume_run_id"]
    return response.json(), intent["resume_run_id"]


async def test_s4_scoped_pause_host_decisions_and_resume(store, gateway, caplog):
    model = FixtureModel()
    runtime = Runtime(store, model)
    submitted = []

    async def effect(args, binding):
        assert await query(
            goal,
            "SELECT claim_state FROM approval_gate_claims WHERE intent_id=?",
            binding["intentId"],
        ) == [{"claim_state": "submitted"}]
        submitted.append(args["value"])
        return {"success": True, "receiptId": "fixture-receipt"}

    register_adapter(runtime, effect)
    try:
        goal = await create_goal(runtime, with_work=True, names=("Writer", "Verifier"))
        team = await runtime.swarms.snapshot(OWNER, goal.sid, include_memory=False)
        author, other = team["work"]
        card, payload = await request_approval(goal, author, "approve")
        bearer = SwarmSocketAuth(123)
        app = create_app(runtime, manage_lifecycle=False, socket_auth=bearer)
        async with host(runtime, app=app) as client:
            snapshot = await view(client, goal)
            assert snapshot["state"] == "waiting_approval"
            assert [item["intentId"] for item in snapshot["approvals"]] == [card["intentId"]]
            paused, unpaused = await store.call(
                lambda db: [
                    task_paused(db, row(db, "SELECT * FROM tasks WHERE id=?", (work["task_id"],)))
                    for work in (author, other)
                ]
            )
            assert paused and not unpaused
            steered = await runtime.tasks.revisions.request(
                OWNER, author["task_id"], "Verify again after approval.", 1, "steer"
            )

            entered, release = asyncio.Event(), asyncio.Event()

            async def execute(task, run):
                assert task["id"] == other["task_id"]
                assert (await view(client, goal))["state"] == "waiting_approval"
                entered.set()
                await release.wait()
                return {"state": "succeeded", "outcomeKnown": True, "inputStopped": True}

            async def verify(_task, _result):
                return True

            runtime.dispatch.executor = SimpleNamespace(run=execute)
            runtime.dispatch.verifier = verify
            runtime.supervisor = asyncio.create_task(runtime.scheduler.run())
            try:
                await asyncio.wait_for(entered.wait(), 5)
                assert await query(
                    goal, "SELECT state FROM tasks WHERE id=?", other["task_id"]
                ) == [{"state": "running"}]
                assert await query(
                    goal, "SELECT state FROM jobs WHERE id=?", steered["operationId"]
                ) == [{"state": "queued"}]
            finally:
                runtime.supervisor.cancel()
                await asyncio.gather(runtime.supervisor, return_exceptions=True)
                release.set()
            await until(
                store,
                lambda db: row(
                    db, "SELECT 1 FROM tasks WHERE id=? AND state='verifying'", (other["task_id"],)
                ),
            )
            await run_job(runtime, "task.verify", other["task_id"])
            assert await query(goal, "SELECT state FROM tasks WHERE id=?", other["task_id"]) == [
                {"state": "succeeded"}
            ]
            assert await query(
                goal, "SELECT state FROM jobs WHERE id=?", steered["operationId"]
            ) == [{"state": "queued"}]

            credential = bearer.issue(
                SimpleNamespace(scope={"roami.unix_connection_id": "socket-fixture"}),
                OWNER,
                goal.sid,
                {
                    "taskId": author["task_id"],
                    "runId": author["attempt"]["runId"],
                    "taskRevision": 1,
                },
            )
            for transport in (
                peer_transport(app, pid=456),
                httpx.ASGITransport(app=app),
            ):
                async with httpx.AsyncClient(
                    transport=transport, base_url="http://runtime"
                ) as member:
                    denied = await member.post(
                        decision_path(goal, card),
                        json=payload,
                        headers={
                            "X-Roami-Owner": OWNER,
                            "X-Roami-Member-Credential": credential,
                            "X-Roami-Host": "true",
                        },
                    )
                    assert denied.status_code == 403
            assert await query(
                goal,
                "SELECT DISTINCT json_extract(detail_json,'$.code') AS code FROM approval_gate_events WHERE kind='superseded'",
            ) == [{"code": "SWARM_HOST_CREDENTIAL_REQUIRED"}]
            result, run = await prepare_resume(client, goal, card, payload)
            model.tool = wire("execute", goal, versionId=payload["baseVersionId"])
            model.ask = True
            await run_job(runtime, "turn.run", run)
            assert await query(goal, "SELECT claim_state FROM approval_gate_claims") == [
                {"claim_state": "settled"}
            ]
            assert (await client.post(decision_path(goal, card), json=payload)).json() == result
            await runtime.goal_reconciler.tick()
            assert submitted == ["approve"]
            assert not await query(
                goal, "SELECT id FROM jobs WHERE kind=? AND state='queued'", APPROVAL_RESUME
            )

            reject_goal = await create_goal(runtime, with_work=True, name="Second action")
            rejected, spec = await request_approval(reject_goal, reject_goal.work, "reject")
            # A forgotten goal invalidates only the derived projection. Its SLA and the first
            # team's due pulse must both commit in the same reconciler tick.
            await write(
                reject_goal,
                lambda db: db.execute(
                    "UPDATE messages SET deleted_ms=? WHERE id=?", (now_ms(), reject_goal.source)
                ),
            )
            stamp = now_ms() + approval_gate.SLA_MS + 1000
            await configure(goal, stamp - 900)
            with patch.object(goal_reconciler, "now_ms", return_value=stamp):
                await runtime.goal_reconciler.tick()
            assert "SWARM_DELEGATION_SOURCE_FORGOTTEN" in caplog.text
            assert await query(
                goal,
                "SELECT kind FROM approval_gate_events WHERE intent_id=? AND kind='sla_escalated'",
                rejected["intentId"],
            ) == [{"kind": "sla_escalated"}]
            assert await query(
                goal, "SELECT state FROM jobs WHERE kind=? AND aggregate_id=?", pulse.KIND, goal.gid
            ) == [{"state": "queued"}]
            # Restore the injected missing source before the human decision.
            await write(
                reject_goal,
                lambda db: db.execute(
                    "UPDATE messages SET deleted_ms=NULL WHERE id=?", (reject_goal.source,)
                ),
            )
            response = await client.post(
                decision_path(reject_goal, rejected),
                json=spec | {"decision": "rejected", "reason": "Use the revised input."},
            )
            assert response.status_code == 200, response.text
            inbox = await runtime.swarms.inbox(OWNER, reject_goal.sid, {})
            assert [item["text"] for item in inbox["items"]].count("Use the revised input.") == 1
            assert not await query(
                goal,
                "SELECT receipt_id FROM approval_gate_events WHERE intent_id=? AND receipt_id IS NOT NULL",
                rejected["intentId"],
            )
    finally:
        await runtime.close()


async def cancel_submitted_action(client, goal, card, payload, model, entered):
    _, run = await prepare_resume(client, goal, card, payload)
    tool = wire("execute", goal, versionId=payload["baseVersionId"])
    model.tool = tool
    executing = asyncio.create_task(run_job(goal.runtime, "turn.run", run))
    try:
        await asyncio.wait_for(entered.wait(), 3)
        assert await query(goal, "SELECT claim_state FROM approval_gate_claims") == [
            {"claim_state": "submitted"}
        ]
        await goal.runtime.chat.interrupt(OWNER, goal.cid, "cancel-submitted", expected_turn_id=run)
    finally:
        try:
            await asyncio.wait_for(asyncio.shield(executing), 5)
        except asyncio.CancelledError:
            assert executing.cancelled()
    await goal.runtime.goal_reconciler.tick()
    [reconciliation] = await query(goal, "SELECT * FROM tool_call_reconciliations")
    assert reconciliation["outcome"] == "needs_human"
    assert reconciliation["turn_id"] == run
    return reconciliation, tool["id"]


def confirm_external_receipt(db, evidence, wire_id):
    """Inject a verified external receipt at the private host evidence boundary."""
    call = row(db, "SELECT * FROM tool_calls WHERE id=?", (evidence["tool_call_id"],))
    turn = row(db, "SELECT * FROM turns WHERE id=?", (call["turn_id"],))
    audit = record_disposition(
        db,
        evidence["owner_id"],
        evidence["id"],
        actor=evidence["owner_id"],
        disposition="abandon",
        reason="External receipt verified by operator; do not retry.",
    )
    assert audit["outcome"] == "needs_human"
    result = message(
        db,
        turn["conversation_id"],
        turn["branch_id"],
        "tool",
        {
            "text": encoded({"success": True, "receiptId": "verified-external-receipt"}),
            "tool_call_id": wire_id,
        },
        turn_id=turn["id"],
    )
    db.execute(
        "UPDATE tool_calls SET state='succeeded',result_message_id=? WHERE id=?",
        (result, call["id"]),
    )
    return approval_gate.reconcile_submission(db, call["id"])


async def test_s5_cancel_after_submit_blocks_recovery_until_bound_receipt(store, gateway):
    model, entered = FixtureModel(), asyncio.Event()
    runtime = Runtime(store, model)
    external = []

    async def waiting(args, _binding):
        external.append(args["value"])
        entered.set()
        await asyncio.Future()

    register_adapter(runtime, waiting)
    try:
        goal = await create_goal(runtime, with_work=True)
        card, spec = await request_approval(goal, goal.work, "uncertain")
        async with host(runtime) as client:
            evidence, wire_id = await cancel_submitted_action(
                client, goal, card, spec, model, entered
            )
            waiting_team = await create_goal(runtime, with_work=True, name="Independent action")
            pending, _ = await request_approval(waiting_team, waiting_team.work, "pending")
            before = len(gateway.calls)
            denied = (await client.post(route(goal, "recovery/run"))).json()["data"]
            assert denied["status"] == "blocked"
            assert [(step["step"], step["code"]) for step in denied["steps"]] == [
                ("evidence", EVIDENCE_PENDING)
            ]
            assert len(gateway.calls) == before
            held = await view(client, goal)
            assert held["state"] == "waiting_approval"
            assert held["recovery"]["blocked"] and held["recovery"]["unresolvedCount"] == 1
            assert held["approvals"][0]["state"] == "needs_human"
            closed = await write(goal, lambda db: confirm_external_receipt(db, evidence, wire_id))
            assert closed["id"] == evidence["id"] and closed["outcome"] == "confirmed_done"
            after = (await client.post(route(goal, "recovery/run"))).json()["data"]
            assert after["status"] == "ok" and after["fenceToken"] == denied["fenceToken"]
            assert [step["step"] for step in after["steps"]][-1] == "complete"
            cleared = await view(client, goal)
            assert cleared["state"] == "degraded" and cleared["recovery"]["unresolvedCount"] == 0
            assert [
                item["intentId"] for item in (await view(client, waiting_team))["approvals"]
            ] == [pending["intentId"]]
        await runtime.goal_reconciler.tick()
        assert external == ["uncertain"]
        assert not await query(
            goal, "SELECT id FROM jobs WHERE kind=? AND state='queued'", APPROVAL_RESUME
        )
    finally:
        await runtime.close()


async def test_s6_executor_claims_retirement_rollover_and_retention(store, gateway, monkeypatch):
    model, entered = FixtureModel(), asyncio.Event()
    runtime = Runtime(store, model)

    async def submitted(_args, _binding):
        entered.set()
        await asyncio.Future()

    register_adapter(runtime, submitted)
    stamp = now_ms() // 900 * 900
    clock = [stamp]
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])
    try:
        health = await create_goal(runtime, with_work=True, name="Member hygiene")
        card_team = await create_goal(runtime, with_work=True, name="Pending decision")
        pending, _ = await request_approval(card_team, card_team.work, "independent-key")
        unknown_team = await create_goal(runtime, with_work=True, name="Unknown result")
        unknown, spec = await request_approval(unknown_team, unknown_team.work, "independent-key")
        async with host(runtime) as client:
            evidence, _ = await cancel_submitted_action(
                client, unknown_team, unknown, spec, model, entered
            )
            idle = (
                await runtime.swarms.register_members(
                    OWNER,
                    health.sid,
                    {
                        "commandKey": "add-idle",
                        "expectedRevision": 3,
                        "members": [
                            {
                                "name": "Archivist",
                                "executor": "codex",
                                "duty": "Check retained evidence.",
                            }
                        ],
                    },
                )
            )["members"][0]["id"]
            member = health.work["memberId"]
            await write(
                health,
                lambda db: db.execute(
                    "UPDATE swarm_member_health SET last_progress_ms=? WHERE member_id=?",
                    (stamp - 8 * 86_400_000, idle),
                ),
            )
            await configure(health, stamp)
            for revision in range(1, 4):
                await report_round(health, revision)
            occurrence = await tick(health, clock, stamp + 900)
            await run_job(runtime, pulse.KIND, health.gid)
            before = await view(client, health)
            suggestions = {
                item["id"]: item["retirementSuggestion"]["reason"]
                for item in before["members"]
                if item["retirementSuggestion"]
            }
            assert suggestions == {member: "consecutive_failures", idle: "idle"}
            assert all(item["retiredAtMs"] is None for item in before["members"])

            # The model narrates success via the real scheduled turn and tool journal.
            [admission] = await query(
                health,
                "SELECT turn_id FROM swarm_pulse_admissions WHERE pulse_id=?",
                occurrence["id"],
            )
            claim_before = await query(health, "SELECT * FROM approval_gate_claims")
            approvals_before = await query(health, "SELECT * FROM approval_gate_decisions")
            reconcile_before = await query(health, "SELECT * FROM tool_call_reconciliations")
            model.claim_once = True
            await run_job(runtime, "turn.run", admission["turn_id"])
            emitted = await query(
                health,
                "SELECT payload_json FROM events WHERE kind='message.delta' AND turn_id=?",
                admission["turn_id"],
            )
            assert any("cleared recovery" in item["payload_json"] for item in emitted)
            assert await query(health, "SELECT * FROM approval_gate_claims") == claim_before
            assert await query(health, "SELECT * FROM approval_gate_decisions") == approvals_before
            assert (
                await query(health, "SELECT * FROM tool_call_reconciliations") == reconcile_before
            )
            assert (await view(client, health))["members"][1:] == before["members"][1:]
            assert (await view(client, unknown_team))["recovery"]["blocked"]

            command = {
                "action": "retire",
                "memberIds": [idle],
                "expectedRevision": before["revision"],
                "commandKey": "retire-idle",
            }
            retired = await runtime.swarms.change_members(OWNER, health.sid, command)
            assert (
                next(
                    item for item in (await view(client, health))["members"] if item["id"] == idle
                )["state"]
                == "retired"
            )
            await runtime.swarms.change_members(
                OWNER,
                health.sid,
                command
                | {
                    "action": "restore",
                    "commandKey": "restore-idle",
                    "expectedRevision": retired["revision"],
                },
            )
            restored = next(
                item for item in (await view(client, health))["members"] if item["id"] == idle
            )
            assert restored["state"] == "healthy" and restored["retirementSuggestion"] is None

        await tick(health, clock, stamp + 1800)
        await run_job(runtime, pulse.KIND, health.gid)
        _, _, instance, _, _ = await member_context(runtime)
        model = FailingCompactor()
        runtime.context.model = model
        cid = instance["conversation_id"]
        for attempt in range(2):
            job = await runtime.context.request(OWNER, cid, f"compact-{attempt}", automatic=True)
            await runtime.context.run(job["id"])
        [checkpoint] = await query(
            health,
            "SELECT * FROM context_rollover_checkpoints WHERE member_id=?",
            instance["member_id"],
        )
        assert model.calls == checkpoint["failures"] == 2
        projected = await runtime.context.project(OWNER, cid)
        assert (
            projected["snapshotId"] and "Historical excerpts" in projected["messages"][0]["content"]
        )

        assert await collect_runtime_history(store, stamp=now_ms() + RETENTION_MS + 86_400_000)
        assert await store.call(lambda db: archived_record(db, "jobs", occurrence["id"]))
        assert not await query(health, "SELECT id FROM jobs WHERE id=?", occurrence["id"])
        assert await query(
            health, "SELECT outcome FROM tool_call_reconciliations WHERE id=?", evidence["id"]
        ) == [{"outcome": "needs_human"}]
        assert await query(health, "SELECT claim_state FROM approval_gate_claims") == [
            {"claim_state": "submitted"}
        ]
        assert await query(
            health,
            "SELECT kind FROM approval_gate_events WHERE intent_id=? AND kind='paused'",
            pending["intentId"],
        ) == [{"kind": "paused"}]
        assert await query(health, "SELECT id FROM context_rollover_checkpoints") == [
            {"id": checkpoint["id"]}
        ]
        assert (await runtime.context.project(OWNER, cid))["snapshotId"] == projected["snapshotId"]
    finally:
        await runtime.close()
