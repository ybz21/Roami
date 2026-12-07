"""Exercise approval recovery at the host, scheduler, and effect boundaries."""

import asyncio
from types import SimpleNamespace

import httpx
import pytest
from swarm_socket_fixtures import peer_transport
from test_preflight_gate import ROUTE_OK
from test_swarm_action_approval import chain as chain_fixture
from test_swarm_action_approval import model_response
from test_swarm_coordination import claim, queue
from test_swarm_coordination import coordination as coordination_fixture
from test_swarm_delegations import delegated_team as delegated_team_fixture
from test_swarm_delegations import finish

from roami_agent.dispatch.approval_resume import KIND, RETRY_MS, queue_ready
from roami_agent.dispatch.preflight_gate import EVIDENCE_PENDING
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.tools import Tool, object_schema
from roami_agent.server.http import create_app
from roami_agent.server.swarm_socket_auth import SwarmSocketAuth
from roami_agent.storage import approval_gate, workspace_reservations
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.database import Database, event, row, rows
from roami_agent.storage.runtime_retention import (
    RETENTION_MS,
    archived_record,
    collect_runtime_history,
)
from roami_agent.storage.swarm_work_pause import task_paused

chain = chain_fixture
coordination = coordination_fixture
delegated_team = delegated_team_fixture


@pytest.fixture
async def gate(chain, monkeypatch):
    runtime, team, original_turn, files, call, approval, _, freeze, _ = chain
    effects = []

    async def write(arguments, context):
        claim_state = await runtime.db.call(
            lambda db: row(
                db,
                "SELECT claim_state,run_id FROM approval_gate_claims WHERE intent_id=?",
                (context["intentId"],),
            )
        )
        assert claim_state == {"claim_state": "submitted", "run_id": context["runId"]}
        effects.append((arguments, context))
        return {"success": True, "receiptId": "external-confirmation"}

    runtime.tools.register_approval_adapter(
        Tool(
            "fixture-write",
            "",
            object_schema({"value": {"type": "string"}}, ["value"]),
            write,
            effect="write",
        )
    )
    manifest = {
        "files": [freeze["manifest"]["files"][0]],
        "content": {"input": "draft.md"},
        "approvalExecution": {"adapter": "fixture-write", "arguments": {"value": "frozen"}},
    }
    frozen = await approval("version", **{**freeze, "manifest": manifest})
    version = frozen["versionId"]
    assert (await approval("review", versionId=version, decision="approved"))[
        "error"
    ] == "ACTION_ARTIFACT_READ_REQUIRED"
    await call("read", {"path": "artifact://" + files["draft.md"]["id"]})
    _, _, mid = await model_response(runtime, original_turn, 1)
    review = await approval("review", mid=mid, versionId=version, decision="approved")
    assert review.get("reviewId"), review
    card = await approval("request", versionId=version)
    assert card["state"] == "waiting_approval"
    await finish(runtime, original_turn)

    async def route(_):
        return ROUTE_OK

    monkeypatch.setattr(runtime.preflight, "route_check", route)
    authority = SwarmSocketAuth(123)
    app = create_app(runtime, manage_lifecycle=False, socket_auth=authority)
    payload = {
        "baseVersionId": version,
        "decision": "approved",
        "taskRevision": freeze["authorRevision"],
        "manifestSha256": frozen["manifestSha256"],
        "idempotencyKey": "decision-key",
    }
    path = f"/v1/swarms/{team['id']}/approvals"
    async with httpx.AsyncClient(
        transport=peer_transport(app),
        base_url="http://runtime",
        headers={"X-Roami-Owner": "alice"},
    ) as host:
        yield SimpleNamespace(
            runtime=runtime,
            team=team,
            original_turn=original_turn,
            approval=approval,
            path=path,
            decision_path=f"{path}/{card['intentId']}/decision",
            payload=payload,
            card=card,
            app=app,
            host=host,
            authority=authority,
            effects=effects,
            freeze=freeze,
        )


async def read(gate, sql, args=()):
    return await gate.runtime.db.call(lambda db: rows(db, sql, args))


async def write(gate, fn):
    return await gate.runtime.db.call(fn, write=True)


async def status(gate):
    response = await gate.host.get(gate.path)
    assert response.status_code == 200
    return response.json()["data"]


async def decide(gate, **changes):
    return await gate.host.post(gate.decision_path, json=gate.payload | changes)


async def resume(gate, *, stamp=None):
    runtime = gate.runtime
    await write(gate, lambda db: queue_ready(db, stamp or now_ms()))
    job = await runtime.db.call(
        lambda db: row(db, "SELECT * FROM jobs WHERE kind=? AND state='queued'", (KIND,))
    )
    if not job:
        return None
    await runtime.scheduler.control_jobs[KIND](job)
    intent = (
        await read(
            gate, "SELECT resume_run_id FROM action_intents WHERE id=?", (gate.card["intentId"],)
        )
    )[0]
    return intent["resume_run_id"]


async def execute(gate, turn_id, monkeypatch):
    runtime = gate.runtime
    job = (
        await read(gate, "SELECT * FROM jobs WHERE kind='turn.run' AND aggregate_id=?", (turn_id,))
    )[0]
    results = []

    async def run(saved):
        turn = await runtime.mailbox.claim(saved)
        results.append(
            await gate.approval(
                "execute", versionId=gate.payload["baseVersionId"], current_turn=turn
            )
        )
        await finish(runtime, turn)

    monkeypatch.setattr(runtime.scheduler, "_execute_job", run)
    await runtime.scheduler._job({**job, "workspace_digest": workspace_reservations.PREPARING})
    return results[0] if results else None


async def test_approval_gate_host_only_version_and_concurrent_idempotency(gate):
    assert (await status(gate))[0]["baseVersionId"] == gate.payload["baseVersionId"]
    fake_request = SimpleNamespace(scope={"roami.unix_connection_id": "socket-fixture"})
    credential = gate.authority.issue(
        fake_request,
        "alice",
        gate.team["id"],
        {
            "taskId": gate.freeze["authorTaskId"],
            "runId": gate.freeze["authorRunId"],
            "taskRevision": 1,
        },
    )
    for transport, headers in (
        (peer_transport(gate.app, pid=456), {"X-Roami-Member-Credential": credential}),
        (httpx.ASGITransport(app=gate.app), {}),
    ):
        async with httpx.AsyncClient(transport=transport, base_url="http://runtime") as client:
            response = await client.post(
                gate.decision_path,
                headers={"X-Roami-Owner": "alice", **headers},
                json=gate.payload,
            )
            assert response.status_code == 403
            assert response.json()["error"]["code"] == "SWARM_HOST_CREDENTIAL_REQUIRED"
    assert (await decide(gate, baseVersionId="stale")).json()["error"][
        "code"
    ] == "ACTION_VERSION_SUPERSEDED"
    assert (await decide(gate, taskRevision=2)).status_code == 409
    assert (await decide(gate, manifestSha256="f" * 64)).status_code == 409
    first, second = await asyncio.gather(
        decide(gate),
        decide(gate, decision="rejected", idempotencyKey="rival"),
    )
    assert sorted([first.status_code, second.status_code]) == [200, 409]
    winner, loser = (first, second) if first.status_code == 200 else (second, first)
    assert loser.json()["error"]["code"] == "APPROVAL_GATE_SUPERSEDED"
    if winner is first:
        assert (await decide(gate)).json() == winner.json()
        assert len(await read(gate, "SELECT 1 FROM approval_gate_claims")) == 1
    else:
        assert (
            await decide(gate, decision="rejected", idempotencyKey="rival")
        ).json() == winner.json()
        assert not await read(gate, "SELECT 1 FROM approval_gate_claims")
    decisions = await read(
        gate, "SELECT actor_owner,authority_evidence FROM approval_gate_decisions"
    )
    assert decisions == [
        {"actor_owner": "alice", "authority_evidence": "unix-peer:123:socket-fixture"}
    ]
    codes = await read(
        gate,
        "SELECT json_extract(detail_json,'$.code') AS code FROM approval_gate_events WHERE kind='superseded'",
    )
    assert {item["code"] for item in codes} == {
        "SWARM_HOST_CREDENTIAL_REQUIRED",
        "ACTION_VERSION_SUPERSEDED",
        "APPROVAL_GATE_SUPERSEDED",
    }


async def test_approval_gate_first_dispatch_and_pre_submission_crash(gate, monkeypatch):
    assert (await decide(gate)).status_code == 200
    assert await read(gate, "SELECT claim_state FROM approval_gate_claims") == [
        {"claim_state": "prepared"}
    ]
    assert await status(gate) == []
    assert await read(gate, "SELECT state FROM swarm_goal_pulse") == [{"state": "healthy"}]
    await gate.runtime.scheduler.recover_leases()
    first = await resume(gate)
    assert first
    # A continuation died before acquiring its submission claim.
    await write(
        gate,
        lambda db: db.execute(
            "UPDATE turns SET state='interrupted',finished_ms=? WHERE id=?",
            (now_ms() - RETRY_MS, first),
        ),
    )
    recovered = await resume(gate)
    assert recovered and recovered != first
    assert not gate.effects
    assert await execute(gate, recovered, monkeypatch) == {
        "success": True,
        "receiptId": "external-confirmation",
    }
    assert len(gate.effects) == 1
    arguments, binding = gate.effects[0]
    assert arguments == {"value": "frozen"}
    assert (
        binding["idempotencyKey"]
        == f"approval:{gate.card['intentId']}:{gate.payload['baseVersionId']}"
    )
    assert binding["runId"] == recovered
    assert await read(gate, "SELECT claim_state,run_id FROM approval_gate_claims") == [
        {"claim_state": "settled", "run_id": recovered},
    ]
    evidence = await read(gate, "SELECT outcome,result_message_id FROM tool_call_reconciliations")
    assert evidence[0]["outcome"] == "confirmed_done"
    assert await read(
        gate, "SELECT receipt_id FROM approval_gate_events WHERE receipt_id IS NOT NULL"
    ) == [
        {"receipt_id": evidence[0]["result_message_id"]},
    ]
    assert (await decide(gate)).status_code == 200
    assert await resume(gate) is None
    assert len(gate.effects) == 1


@pytest.mark.parametrize("first", ["approved", "rejected"])
async def test_approval_gate_idempotency_key_rejects_opposite_decision(gate, first):
    original = await decide(gate, decision=first)
    assert original.status_code == 200
    assert (await decide(gate, decision=first)).json() == original.json()
    opposite = "rejected" if first == "approved" else "approved"
    conflict = await decide(gate, decision=opposite)
    assert conflict.status_code == 409
    assert conflict.json()["error"]["code"] == "APPROVAL_GATE_IDEMPOTENCY_CONFLICT"
    assert await read(gate, "SELECT decision FROM approval_gate_decisions") == [{"decision": first}]
    assert await read(
        gate,
        "SELECT json_extract(detail_json,'$.code') AS code FROM approval_gate_events "
        "WHERE kind='superseded'",
    ) == [{"code": "APPROVAL_GATE_IDEMPOTENCY_CONFLICT"}]


async def test_approval_gate_decision_commits_when_goal_source_is_forgotten(gate, caplog):
    await write(
        gate,
        lambda db: db.execute(
            "UPDATE messages SET deleted_ms=? WHERE id=(SELECT source_message_id "
            "FROM swarm_goal_delegations WHERE id=?)",
            (now_ms(), gate.card["pauseScope"]["delegationId"]),
        ),
    )
    response = await decide(gate)
    assert response.status_code == 200
    decision_id = response.json()["data"]["decisionId"]
    assert await read(gate, "SELECT id,decision FROM approval_gate_decisions") == [
        {"id": decision_id, "decision": "approved"}
    ]
    assert await read(gate, "SELECT claim_state FROM approval_gate_claims") == [
        {"claim_state": "prepared"}
    ]
    assert f"Could not refresh the goal after recording approval {decision_id}" in caplog.text
    assert "SWARM_DELEGATION_SOURCE_FORGOTTEN" in caplog.text


async def test_approval_gate_cannot_submit_without_workspace_fence(gate):
    await decide(gate)
    turn_id = await resume(gate)
    turn = await claim(gate.runtime, {"turnId": turn_id})
    rejected = await gate.approval(
        "execute", versionId=gate.payload["baseVersionId"], current_turn=turn
    )
    assert rejected["error"] == "SWARM_WORKSPACE_RESERVED"
    assert not gate.effects
    assert await read(gate, "SELECT claim_state FROM approval_gate_claims") == [
        {"claim_state": "prepared"}
    ]


@pytest.mark.parametrize("fault", ["accepted", "timeout", "error", "crash"])
async def test_approval_gate_submission_uncertainty_never_replays(gate, monkeypatch, fault):
    async def uncertain(arguments, binding):
        gate.effects.append(binding)
        if fault == "crash":
            raise RuntimeError("injected before the result transaction")
        if fault == "timeout":
            raise TimeoutError
        if fault == "error":
            return {"error": "TOOL_FAILED"}
        return {"acceptedOnly": True}

    monkeypatch.setattr(gate.runtime.tools.approval_adapters["fixture-write"], "handler", uncertain)
    await decide(gate)
    turn_id = await resume(gate)
    await execute(gate, turn_id, monkeypatch)
    if fault == "crash":
        await write(
            gate,
            lambda db: db.execute(
                "UPDATE turns SET state='interrupted',finished_ms=? WHERE id=?", (now_ms(), turn_id)
            ),
        )
    await gate.runtime.scheduler.recover_leases()
    assert await resume(gate) is None
    assert (await status(gate))[0]["state"] == "needs_human"
    assert await read(gate, "SELECT claim_state FROM approval_gate_claims") == [
        {"claim_state": "submitted"}
    ]
    assert await read(gate, "SELECT outcome FROM tool_call_reconciliations") == [
        {"outcome": "needs_human"}
    ]
    assert not await read(
        gate, "SELECT receipt_id FROM approval_gate_events WHERE receipt_id IS NOT NULL"
    )
    assert len(gate.effects) == 1


@pytest.mark.parametrize(
    "evidence", [None, "unbound", "bound", "handoff", "native-attempt", "native-turn"]
)
async def test_approval_gate_no_claim_requires_positive_bound_evidence(gate, evidence):
    assert (await decide(gate)).status_code == 200
    intent, version = gate.card["intentId"], gate.payload["baseVersionId"]
    native_turn = None
    if evidence == "native-turn":
        native_turn = await resume(gate)
        assert native_turn
        turn = await claim(gate.runtime, {"turnId": native_turn})
        await write(
            gate,
            lambda db: event(
                db,
                turn["conversation_id"],
                "turn.native_delivery",
                {"state": "closed", "leaseEpoch": turn["lease_epoch"]},
                turn_id=native_turn,
            ),
        )
        await finish(gate.runtime, turn)

    def fault(db):
        db.execute("DELETE FROM approval_gate_claims")
        if evidence == "handoff":
            ActionApprovalLedger.record_receipt(
                db,
                "alice",
                "action-handoff:" + intent,
                {"versionId": version},
                lambda: {"handoffId": "interrupted-handoff", "versionId": version},
                swarm_id=gate.team["id"],
            )
        elif evidence == "native-attempt":
            db.execute(
                "UPDATE action_intents SET resume_run_id=? WHERE id=?",
                (gate.freeze["authorRunId"], intent),
            )
        if evidence:
            db.execute(
                "INSERT INTO tool_call_reconciliations(id,tool_call_id,turn_id,lease_epoch,owner_id,"
                "native_launch_key,prompt_id,intent_id,task_revision,manifest_sha256,outcome,evidence_key,decided_ms) "
                "VALUES('confirmed','call',?,1,'alice','launch','prompt',?,?,?,"
                "'confirmed_not_submitted','native-action-stop:launch:1',1)",
                (
                    gate.original_turn["id"],
                    intent,
                    gate.payload["taskRevision"],
                    "f" * 64 if evidence == "unbound" else gate.payload["manifestSha256"],
                ),
            )

    await write(gate, fault)
    turn_id = await resume(gate, stamp=now_ms() + RETRY_MS + 1)
    if evidence == "bound":
        assert turn_id
        assert await read(gate, "SELECT claim_state FROM approval_gate_claims") == [
            {"claim_state": "prepared"}
        ]
    else:
        assert turn_id is None
        assert (await status(gate))[0]["state"] == "needs_human"
        if native_turn:
            assert await read(
                gate, "SELECT resume_run_id FROM action_intents WHERE id=?", (intent,)
            ) == [{"resume_run_id": native_turn}]
    assert not await read(
        gate, "SELECT receipt_id FROM approval_gate_events WHERE receipt_id IS NOT NULL"
    )


@pytest.mark.parametrize(
    "change", ["retired", "revoked-and-retired", "work-replaced", "new-version"]
)
async def test_approval_gate_invalid_resume_target_escalates_once_without_requeue(gate, change):
    assert (await decide(gate)).status_code == 200
    stamp = now_ms()
    assert await write(gate, lambda db: queue_ready(db, stamp)) == 1
    original = (await read(gate, "SELECT id FROM jobs WHERE kind=?", (KIND,)))[0]["id"]

    def invalidate(db):
        if change in {"retired", "revoked-and-retired"}:
            if change == "revoked-and-retired":
                db.execute(
                    "UPDATE swarm_goal_delegations SET revoked_ms=?,"
                    "revoked_by_message_id=source_message_id WHERE id=?",
                    (stamp, gate.card["pauseScope"]["delegationId"]),
                )
            db.execute(
                "UPDATE swarm_members SET retired_ms=? WHERE id=?", (stamp, gate.card["memberId"])
            )
        elif change == "work-replaced":
            db.execute(
                "UPDATE swarm_members SET current_work_id=NULL WHERE id=?", (gate.card["memberId"],)
            )

    if change == "new-version":
        turn = await claim(
            gate.runtime,
            await queue(
                gate.runtime, gate.team, initial_goal_id=gate.card["pauseScope"]["delegationId"]
            ),
        )
        changed = await gate.approval(
            "version",
            current_turn=turn,
            **{**gate.freeze, "manifest": {**gate.card["manifest"], "description": "New version"}},
        )
        assert changed.get("versionId") and changed["versionId"] != gate.payload["baseVersionId"]
        await finish(gate.runtime, turn)
    else:
        await write(gate, invalidate)
    assert (await status(gate))[0]["state"] == "needs_human"
    assert await resume(gate, stamp=stamp + RETRY_MS + 1) is None
    for retry in range(2, 5):
        due = stamp + retry * RETRY_MS
        assert await write(gate, lambda db, due=due: queue_ready(db, due)) == 0
    assert await read(gate, "SELECT id,state FROM jobs WHERE kind=?", (KIND,)) == [
        {"id": original, "state": "done"}
    ]
    assert await read(
        gate,
        "SELECT json_extract(detail_json,'$.noticeCode') AS code "
        "FROM approval_gate_events WHERE kind='sla_escalated'",
    ) == [{"code": "ACTION_APPROVAL_NEEDS_HUMAN"}]
    assert await read(
        gate,
        "SELECT 1 FROM events WHERE json_extract(payload_json,'$.noticeCode')='ACTION_APPROVAL_NEEDS_HUMAN'",
    ) == [{"1": 1}]
    assert not gate.effects


async def test_approval_gate_paused_member_does_not_hold_other_scheduler_runs(gate, monkeypatch):
    runtime = gate.runtime
    paused = gate.freeze["authorTaskId"]
    candidate = (
        await read(
            gate,
            "SELECT t.id,a.id AS run_id FROM swarm_work_items w JOIN tasks t ON t.id=w.task_id "
            "JOIN task_attempts a ON a.task_id=t.id WHERE w.swarm_id=? AND t.id!=? "
            "AND t.state='queued' ORDER BY w.id LIMIT 1",
            (gate.team["id"], paused),
        )
    )[0]
    other = candidate["id"]
    steered = await runtime.tasks.revisions.request(
        "alice",
        paused,
        "Continue the original work when cleared.",
        gate.payload["taskRevision"],
        "follow-up",
    )
    entered, release = asyncio.Event(), asyncio.Event()
    executions = []

    async def isolated_run(task, run):
        executions.append(run["id"])
        if task["id"] == other:
            entered.set()
            await release.wait()
        return {"state": "succeeded", "summary": "Finished the assigned work."}

    async def verify(_task, result):
        return result["state"] == "succeeded"

    monkeypatch.setattr(runtime.dispatch, "executor", SimpleNamespace(run=isolated_run))
    monkeypatch.setattr(runtime.dispatch, "verifier", verify)
    supervisor = asyncio.create_task(runtime.scheduler.run())
    try:
        async with asyncio.timeout(10):
            await entered.wait()
            assert await read(
                gate, "SELECT state FROM task_attempts WHERE id=?", (candidate["run_id"],)
            ) == [{"state": "running"}]
            assert (await status(gate))[0]["state"] == "waiting_approval"
            release.set()
            while (await read(gate, "SELECT state FROM tasks WHERE id=?", (other,))) != [
                {"state": "succeeded"}
            ]:
                await asyncio.sleep(0.01)
        assert await read(gate, "SELECT state FROM jobs WHERE id=?", (steered["operationId"],)) == [
            {"state": "queued"}
        ]
        assert await read(gate, "SELECT revision FROM tasks WHERE id=?", (paused,)) == [
            {"revision": gate.payload["taskRevision"]}
        ]
        assert executions.count(candidate["run_id"]) == 1
        assert gate.freeze["authorRunId"] not in executions
        assert (await status(gate))[0]["state"] == "waiting_approval"
    finally:
        release.set()
        supervisor.cancel()
        await asyncio.gather(supervisor, return_exceptions=True)


async def test_approval_gate_pause_isolation_rejection_inbox_and_sla(gate):
    works = await read(
        gate, "SELECT w.* FROM swarm_work_items w WHERE w.swarm_id=?", (gate.team["id"],)
    )
    paused = await gate.runtime.db.call(
        lambda db: {
            work["id"]
            for work in works
            if task_paused(db, row(db, "SELECT * FROM tasks WHERE id=?", (work["task_id"],)))
        }
    )
    assert len(works) > 1 and paused == {gate.card["pauseScope"]["workId"]}
    assert await read(gate, "SELECT state FROM swarm_goal_pulse") == [{"state": "waiting_approval"}]
    assert await resume(gate) is None
    await write(
        gate,
        lambda db: db.execute(
            "INSERT INTO channel_bindings(id,conversation_id,channel_kind,route_json,created_ms) "
            "VALUES('fixture-inbox',?,'web','{}',1)",
            (gate.team["mainConversationId"],),
        ),
    )
    await asyncio.gather(
        *(resume(gate, stamp=now_ms() + approval_gate.SLA_MS + 1) for _ in range(2))
    )
    assert await read(gate, "SELECT kind FROM approval_gate_events WHERE kind='sla_escalated'") == [
        {"kind": "sla_escalated"}
    ]
    assert await read(
        gate,
        "SELECT 1 FROM events WHERE json_extract(payload_json,'$.noticeCode')='ACTION_APPROVAL_SLA'",
    ) == [{"1": 1}]
    assert await read(
        gate,
        "SELECT d.state FROM deliveries d JOIN events e ON e.id=d.event_id "
        "WHERE d.channel_id='fixture-inbox' AND json_extract(e.payload_json,'$.noticeCode')='ACTION_APPROVAL_SLA'",
    ) == [{"state": "pending"}]
    assert (
        await decide(gate, decision="rejected", reason="Change the frozen input.")
    ).status_code == 200
    await gate.runtime.scheduler.recover_leases()
    assert await resume(gate) is None
    assert await status(gate) == []
    assert await read(gate, "SELECT state FROM swarm_goal_pulse") == [{"state": "healthy"}]
    inbox = await gate.runtime.swarms.inbox("alice", gate.team["id"], {})
    assert sum(item["text"] == "Change the frozen input." for item in inbox["items"]) == 1
    assert not await read(gate, "SELECT 1 FROM approval_gate_claims")
    assert not await read(
        gate, "SELECT receipt_id FROM approval_gate_events WHERE receipt_id IS NOT NULL"
    )


async def test_approval_gate_recovery_respects_preflight_and_workspace(gate, monkeypatch):
    await decide(gate)

    async def blocked(_owner, _sid, *, dispatch, observe):
        assert not observe
        await write(gate, lambda db: dispatch(db, EVIDENCE_PENDING, "preflight-test"))

    monkeypatch.setattr(gate.runtime.preflight, "run", blocked)
    assert await resume(gate) is None
    assert not gate.effects
    assert await read(gate, "SELECT claim_state FROM approval_gate_claims") == [
        {"claim_state": "prepared"}
    ]


async def test_approval_gate_retention_protects_live_and_unknown_evidence(gate):
    await decide(gate)

    def age(db):
        db.execute("UPDATE approval_gate_events SET at_ms=1")
        db.execute("UPDATE approval_gate_decisions SET decided_ms=1")
        db.execute("UPDATE approval_gate_claims SET updated_ms=1")
        db.execute(
            "INSERT INTO approval_gate_events(intent_id,actor,kind,at_ms) VALUES('orphan','host','paused',1)"
        )
        ident = db.execute(
            "SELECT id FROM approval_gate_events WHERE intent_id='orphan'"
        ).fetchone()[0]
        db.execute(
            "INSERT INTO approval_gate_claims(intent_id,base_version_id,claim_state,created_ms,updated_ms) "
            "VALUES('orphan','version','settled',1,1),('unknown','version','submitted',1,1)"
        )
        return ident

    event_id = await write(gate, age)
    await collect_runtime_history(gate.runtime.db, stamp=now_ms() + RETENTION_MS)
    assert await read(gate, "SELECT decision FROM approval_gate_decisions") == [
        {"decision": "approved"}
    ]
    assert await read(
        gate, "SELECT claim_state FROM approval_gate_claims ORDER BY claim_state"
    ) == [
        {"claim_state": "prepared"},
        {"claim_state": "submitted"},
    ]
    assert await gate.runtime.db.call(
        lambda db: archived_record(db, "approval_gate_events", event_id)
    )
    assert await gate.runtime.db.call(
        lambda db: archived_record(db, "approval_gate_claims", encoded(["orphan", "version"]))
    )


async def test_approval_gate_v47_to_v48_migration_preserves_history(tmp_path, monkeypatch):
    from roami_agent.storage import database, migrations

    path = tmp_path / "runtime.db"
    with monkeypatch.context() as prior:
        prior.setattr(database, "SCHEMA_VERSION", 47)
        prior.setattr(migrations, "SCHEMA_VERSION", 47)
        previous = Database(path, tmp_path, managed=False)
        await previous.open()
        await previous.call(
            lambda db: db.execute("INSERT INTO runtime_history VALUES('jobs','old',1,'{}')"),
            write=True,
        )
        await previous.close()
    upgraded = Database(path, tmp_path, managed=False)
    await upgraded.open()
    try:
        assert await upgraded.call(
            lambda db: rows(
                db,
                "SELECT version FROM schema_meta WHERE version BETWEEN 47 AND 48 ORDER BY version",
            )
        ) == [{"version": 47}, {"version": 48}]
        columns = await upgraded.call(lambda db: rows(db, "PRAGMA table_info(action_intents)"))
        assert {"pause_scope_json", "resume_run_id"} <= {column["name"] for column in columns}
        assert await upgraded.call(lambda db: archived_record(db, "jobs", "old")) == {}
        assert await upgraded.call(lambda db: rows(db, "PRAGMA foreign_key_check")) == []
    finally:
        await upgraded.close()
