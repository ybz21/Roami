"""Fault injection at the durable goal recovery and scheduler boundaries."""

import asyncio
import json

import httpx
import pytest
from swarm_socket_fixtures import peer_transport
from test_runtime import ConversationModel
from test_swarm_goal_pulse import OWNER, configure, create_goal, due, ledger, write

from roami_agent.app import Runtime
from roami_agent.dispatch.swarm_provider_generations import bind_prepared_member
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.server.http import create_app
from roami_agent.server.swarm_socket_auth import SwarmSocketAuth
from roami_agent.storage import workspace_reservations as leases
from roami_agent.storage.database import row, rows
from roami_agent.storage.external_action_reconciliation import has_unresolved_actions

ROUTE_OK = [
    {"layer": "configuration", "status": "ok"},
    {"layer": "cache", "status": "miss"},
    {"layer": "admission", "status": "ok", "callId": "isolated-probe"},
]


@pytest.fixture
async def recovery(store):
    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime)

        async def route(_):
            return ROUTE_OK

        runtime.preflight.route_check = route
        yield goal
    finally:
        await runtime.close()


class NativeFixture:
    def __init__(self, directory):
        self.commands = []
        self.state = "missing"
        self.recovered = False
        self.fail_prepared = False
        self.original = {
            "id": "original",
            "name": "original",
            "pane": "pane-old",
            "created": 1,
            "nativeProcessIdentity": "old-process",
            "providerConversationId": "provider",
            "directory": str(directory),
            "directoryProof": "directory-proof",
            "hostProof": "host",
            "providerHome": str(directory),
            "providerHomeProof": "home-proof",
        }
        self.workspace = {"directory": str(directory)}
        self.claim = "existing-recovery-claim"

    def binding(self, *, current=False):
        if not current:
            return self.original
        return {
            **self.original,
            "id": "restored",
            "name": "restored",
            "nativeProcessIdentity": "new-process",
        }

    def prepared(self, *, current=False):
        return {
            "ready": True,
            "sessionId": "restored" if current else "original",
            "launchKey": self.claim if current else "origin",
            "executor": "codex",
            "configuredModel": "fixture",
            "sessionBinding": self.binding(current=current),
            "workspace": self.workspace,
            **({"recoveredFrom": "origin"} if current else {}),
        }

    async def command(self, sub, *arguments, spec=None):
        self.commands.append(sub)
        current = arguments[-1] == self.claim
        if sub == "recovery-status":
            if self.state == "unknown":
                raise DomainError("SESSION_RECOVERY_OUTCOME_UNRESOLVED", 409)
            if self.state == "fenced":
                raise DomainError("WORKSPACE_OUTCOME_UNKNOWN", 409)
            return {
                "state": "ready" if current else self.state,
                "sessionId": self.binding(current=current)["id"],
                "providerId": "provider",
                "executor": "codex",
                "configuredModel": "fixture",
                "allowMetered": False,
            }
        if sub == "prepared":
            if self.fail_prepared:
                raise DomainError("SESSION_PREPARATION_UNCONFIRMED", 409)
            return self.prepared(current=True)
        result = {"inputStopped": True, "outcomeKnown": True}
        if sub == "status":
            return {
                "state": "succeeded",
                "session": "original",
                "sessionBinding": self.original,
                "result": result,
            }
        assert sub == "launch" and spec["resumeFrom"] == "origin"
        self.recovered = True
        return {
            "state": "succeeded",
            "session": "restored",
            "result": result,
            "recoveryAdopted": True,
            "recoveryLaunchKey": self.claim,
            "recoverySourceKey": "origin",
        }


async def setup_member(goal, directory):
    native = NativeFixture(directory)

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (goal.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (goal.sid,))
        db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
        bind_prepared_member(db, team, member, member["execution_generation"], native.prepared())

    await write(goal, seed)
    goal.runtime.preflight.command = native.command
    return native


async def test_dormant_missing_member_adopts_confirmed_claim(recovery, tmp_path):
    native = await setup_member(recovery, tmp_path)
    receipt = await recovery.runtime.preflight.recover(OWNER, recovery.sid)
    assert receipt["status"] == "ok"
    assert native.commands == ["recovery-status", "status", "launch", "prepared"]
    claim = next(step for step in receipt["steps"] if step["step"] == "recovery_claim")
    assert claim["adopted"] and claim["launchKey"] == native.claim
    assert await recovery.runtime.db.call(
        lambda db: row(
            db,
            "SELECT p.session_id,p.generation FROM swarm_member_provider_generations p "
            "JOIN swarm_members m ON m.id=p.member_id AND m.execution_generation=p.generation",
        )
    ) == {"session_id": "restored", "generation": 2}


async def test_unknown_session_runs_evidence_check_without_revival(recovery, tmp_path):
    native = await setup_member(recovery, tmp_path)
    native.state = "unknown"
    receipt = await recovery.runtime.preflight.recover(OWNER, recovery.sid)
    assert receipt["status"] == "blocked"
    assert [step["step"] for step in receipt["steps"]] == ["evidence", "binding"]
    assert native.commands == ["recovery-status"]


async def test_needs_human_and_unknown_writes_close_the_first_step(recovery, tmp_path):
    native = await setup_member(recovery, tmp_path)

    def write_unknown(db):
        turn = row(db, "SELECT id FROM turns WHERE conversation_id=?", (recovery.cid,))["id"]
        message = row(db, "SELECT id FROM messages WHERE turn_id=? AND role='assistant'", (turn,))
        db.execute(
            "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,"
            "effect,state,idempotency_key,created_ms,updated_ms) "
            "VALUES('unknown',?,?,'fixture','{}','write','unknown','fixture-key',1,1)",
            (turn, message["id"]),
        )

    await write(recovery, write_unknown)
    gate = recovery.runtime.preflight
    first = await gate.recover(OWNER, recovery.sid)
    assert [step["step"] for step in first["steps"]] == ["evidence"]
    assert first["steps"][0]["code"] == "SWARM_RECOVERY_EVIDENCE_PENDING"
    assert await recovery.runtime.db.call(lambda db: has_unresolved_actions(db, recovery.cid))
    assert not native.commands

    # Inject a host reconciliation's terminal state; the gate never writes the disposition.
    def settled(db):
        db.execute(
            "UPDATE tool_call_reconciliations SET outcome='confirmed_done' WHERE tool_call_id='unknown'"
        )
        db.execute("UPDATE tool_calls SET state='succeeded' WHERE id='unknown'")

    await write(recovery, settled)
    after = await gate.recover(OWNER, recovery.sid)
    assert after["status"] == "ok" and after["fenceToken"] == first["fenceToken"]


async def test_partial_revival_reuses_fence_and_completed_action(recovery, tmp_path):
    native = await setup_member(recovery, tmp_path)
    native.fail_prepared = True
    gate = recovery.runtime.preflight
    before = await gate.recover(OWNER, recovery.sid)
    assert before["steps"][-1]["step"] == "revival"
    assert native.recovered
    assert not await recovery.runtime.db.call(lambda db: leases.read(db, 0))
    native.fail_prepared = False
    after = await gate.recover(OWNER, recovery.sid)
    assert after["status"] == "ok" and before["fenceToken"] == after["fenceToken"]
    audit = await recovery.runtime.db.call(
        lambda db: rows(
            db,
            "SELECT step,status FROM swarm_recovery_attempts WHERE fence_token=? ORDER BY id",
            (after["fenceToken"],),
        )
    )
    assert audit[:3] == [
        {"step": "evidence", "status": "ok"},
        {"step": "binding", "status": "ok"},
        {"step": "revival", "status": "blocked"},
    ]
    assert sum(item["step"] == "recovery_claim" for item in audit) == 1


async def test_web_and_cli_share_one_authenticated_recovery(recovery):
    await write(
        recovery,
        lambda db: db.execute(
            "UPDATE swarm_goal_pulse SET state='stalled',breaker_attempts=12,breaker_opened_ms=10,"
            "stall_reason='MAIN_BUSY' WHERE id=?",
            (recovery.gid,),
        ),
    )
    gate = recovery.runtime.preflight
    admitted, release = asyncio.Event(), asyncio.Event()
    count = 0

    async def route(_):
        nonlocal count
        count += 1
        admitted.set()
        await release.wait()
        return ROUTE_OK

    gate.route_check = route
    app = create_app(recovery.runtime, manage_lifecycle=False, socket_auth=SwarmSocketAuth(123))
    path = f"http://runtime/v1/swarms/{recovery.sid}/recovery/run"
    async with (
        httpx.AsyncClient(transport=peer_transport(app, connection="web")) as web,
        httpx.AsyncClient(transport=peer_transport(app, connection="cli")) as cli,
    ):
        headers = {"X-Roami-Owner": OWNER}
        first = asyncio.create_task(web.post(path, headers=headers))
        await asyncio.wait_for(admitted.wait(), 2)
        second = asyncio.create_task(cli.post(path, headers=headers))
        await asyncio.sleep(0.05)
        release.set()
        left, right = await asyncio.gather(first, second)
    assert left.status_code == right.status_code == 200
    assert left.json() == right.json() and count == 1
    assert (await ledger(recovery))["breaker_opened_ms"] is None


@pytest.mark.parametrize("credential", [None, "999999999.abcdef"])
async def test_same_owner_member_cannot_forge_host(recovery, credential):
    authority = SwarmSocketAuth(123)
    app = create_app(recovery.runtime, manage_lifecycle=False, socket_auth=authority)
    async with httpx.AsyncClient(transport=peer_transport(app, pid=456)) as client:
        headers = {"X-Roami-Owner": OWNER}
        if credential:
            request = type(
                "Request", (), {"scope": {"roami.unix_connection_id": "socket-fixture"}}
            )()
            headers["X-Roami-Member-Credential"] = authority.issue(
                request, OWNER, recovery.sid, {"taskId": "task", "runId": "run", "taskRevision": 1}
            )
        response = await client.post(
            f"http://runtime/v1/swarms/{recovery.sid}/recovery/run",
            headers=headers,
        )
    assert response.status_code == 403
    assert response.json()["error"]["code"] == "SWARM_HOST_CREDENTIAL_REQUIRED"
    assert not await recovery.runtime.db.call(
        lambda db: rows(db, "SELECT id FROM swarm_recovery_attempts")
    )


async def test_crashed_lease_expires_and_stale_cas_cannot_release_replacement(recovery):
    digest = "digest"

    def claim(fence, stamp):
        return write(
            recovery,
            lambda db: leases.claim(db, digest, "task.run", fence, recovery.cid, fence, stamp),
        )

    assert await claim("crashed", 1)
    assert not await claim("too-early", leases.LEASE_MS)
    attempts = await asyncio.gather(*(claim(f"new-{i}", leases.LEASE_MS + 1) for i in range(8)))
    assert sum(attempts) == 1
    assert not await write(recovery, lambda db: leases.release(db, "crashed"))
    assert not await write(recovery, lambda db: leases.renew(db, "crashed", leases.LEASE_MS + 2))
    held = await recovery.runtime.db.call(lambda db: leases.read(db, leases.LEASE_MS + 2))
    assert [item["fence_token"] for item in held] == [f"new-{attempts.index(True)}"]


async def test_unverifiable_writer_fence_never_dispatches_or_changes_binding(recovery, tmp_path):
    native = await setup_member(recovery, tmp_path)
    native.state = "fenced"
    writer = tmp_path / "writer.json"
    writer.write_text(encoded({"key": "unknown-execution"}))
    called = []
    result = await recovery.runtime.preflight.run(
        OWNER, recovery.sid, dispatch=lambda _, code, fence: called.append((code, fence))
    )
    assert result["status"] == "blocked"
    assert called == [("WORKSPACE_OUTCOME_UNKNOWN", result["fenceToken"])]
    assert native.commands == ["recovery-status"]
    assert json.loads(writer.read_text()) == {"key": "unknown-execution"}


async def test_gateway_admission_failure_blocks_pulse_and_persists_three_receipts(recovery):
    async def route(_):
        return ROUTE_OK[:2] + [
            {"layer": "admission", "status": "blocked", "code": "MODEL_PROXY_DAILY_LIMIT"}
        ]

    recovery.runtime.preflight.route_check = route
    await configure(recovery)
    job = await due(recovery, 1800)
    await recovery.runtime.goal_reconciler.run(job)
    assert (await ledger(recovery))["state"] == "stalled"
    assert not await recovery.runtime.db.call(
        lambda db: rows(db, "SELECT * FROM swarm_pulse_admissions")
    )
    observed = await recovery.runtime.db.call(
        lambda db: rows(
            db,
            "SELECT step,status FROM swarm_recovery_attempts WHERE step LIKE 'route_%' ORDER BY id",
        )
    )
    assert observed == [
        {"step": "route_configuration", "status": "ok"},
        {"step": "route_cache", "status": "ok"},
        {"step": "route_admission", "status": "blocked"},
    ]


async def test_failed_scheduled_wake_opens_goal_breaker_and_later_pulse_only_observes(recovery):
    from roami_agent.spi import ScheduleTrigger
    from roami_agent.storage import swarm_schedule_trigger

    calls = 0

    async def unavailable(_):
        nonlocal calls
        calls += 1
        return ROUTE_OK[:2] + [
            {"layer": "admission", "status": "blocked", "code": "MODEL_PROXY_DAILY_LIMIT"}
        ]

    recovery.runtime.preflight.route_check = unavailable
    await configure(recovery)
    wake = await write(
        recovery,
        lambda db: swarm_schedule_trigger.queue(
            db,
            OWNER,
            recovery.sid,
            recovery.gid,
            ScheduleTrigger(recovery.gid, {"slot": "fixture"}),
        ),
    )
    job = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT * FROM jobs WHERE id=?", (wake["jobId"],))
    )
    await recovery.runtime.scheduler._execute_job(job)
    ledger_row = await ledger(recovery)
    assert ledger_row["state"] == "stalled"
    assert ledger_row["stall_reason"] == "MODEL_PROXY_DAILY_LIMIT"
    job = await due(recovery, 1800)
    await recovery.runtime.goal_reconciler.run(job)
    assert calls == 1
    assert not await recovery.runtime.db.call(
        lambda db: rows(db, "SELECT id FROM swarm_coordination_batches")
    )


async def test_v46_upgrade_keeps_rollover_schema_and_adds_r3_tables(tmp_path, monkeypatch):
    from roami_agent.storage import database, migrations

    path = tmp_path / "runtime.db"
    with monkeypatch.context() as prior:
        prior.setattr(migrations, "SCHEMA_VERSION", 46)
        prior.setattr(database, "SCHEMA_VERSION", 46)
        earlier = database.Database(path, tmp_path, managed=False)
        await earlier.open()
        try:
            assert await earlier.call(
                lambda db: row(db, "SELECT max(version) AS version FROM schema_meta")
            ) == {"version": 46}
            await earlier.call(
                lambda db: db.execute(
                    "INSERT INTO runtime_history VALUES('jobs','fixture',1,'{}')"
                ),
                write=True,
            )
        finally:
            await earlier.close()
    upgraded = database.Database(path, tmp_path, managed=False)
    await upgraded.open()
    try:

        async def tables():
            return await upgraded.call(
                lambda db: {
                    item["name"]
                    for item in rows(db, "SELECT name FROM sqlite_master WHERE type='table'")
                }
            )

        assert {
            "workspace_reservations",
            "swarm_recovery_attempts",
            "context_rollover_checkpoints",
        } <= await tables()
        assert await upgraded.call(lambda db: row(db, "SELECT source_id FROM runtime_history")) == {
            "source_id": "fixture"
        }
        assert await upgraded.call(
            lambda db: rows(
                db, "SELECT version FROM schema_meta WHERE version IN (46,47) ORDER BY version"
            )
        ) == [{"version": 46}, {"version": 47}]
        assert not await upgraded.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall())
    finally:
        await upgraded.close()


async def test_scheduled_success_resets_failure_count_after_admission(recovery):
    from roami_agent.spi import ScheduleTrigger
    from roami_agent.storage import swarm_schedule_trigger

    await write(
        recovery,
        lambda db: db.execute(
            "UPDATE swarm_goal_pulse SET breaker_attempts=11 WHERE id=?", (recovery.gid,)
        ),
    )
    wake = await write(
        recovery,
        lambda db: swarm_schedule_trigger.queue(
            db, OWNER, recovery.sid, recovery.gid, ScheduleTrigger(recovery.gid, {"slot": "ready"})
        ),
    )
    job = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT * FROM jobs WHERE id=?", (wake["jobId"],))
    )
    await recovery.runtime.scheduler._execute_job(job)
    saved = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT state,payload_json FROM jobs WHERE id=?", (wake["jobId"],))
    )
    assert saved["state"] == "done" and json.loads(saved["payload_json"])["turnId"]
    assert (await ledger(recovery))["breaker_attempts"] == 0


async def test_running_member_workspace_wait_does_not_count_as_target_failure(store, tmp_path):
    from roami_agent.spi import ScheduleTrigger
    from roami_agent.storage import swarm_schedule_trigger

    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime, with_work=True)
        native = await setup_member(goal, tmp_path)
        await configure(goal)

        def mark_busy(db):
            db.execute("UPDATE tasks SET state='running' WHERE id=?", (goal.work["task_id"],))
            db.execute("UPDATE swarm_goal_pulse SET breaker_attempts=11 WHERE id=?", (goal.gid,))

        await write(goal, mark_busy)
        pulse = await due(goal, 1800)
        await runtime.goal_reconciler.run(pulse)
        wake = await write(
            goal,
            lambda db: swarm_schedule_trigger.queue(
                db, OWNER, goal.sid, goal.gid, ScheduleTrigger(goal.gid, {"slot": "reserved"})
            ),
        )
        job = await runtime.db.call(
            lambda db: row(db, "SELECT * FROM jobs WHERE id=?", (wake["jobId"],))
        )
        await runtime.scheduler._execute_job(job)
        assert not native.commands
        assert (await ledger(goal))["breaker_attempts"] == 11
        assert (await ledger(goal))["breaker_opened_ms"] is None
        assert await runtime.db.call(
            lambda db: row(
                db,
                "SELECT state,attempts FROM jobs WHERE id=?",
                (wake["jobId"],),
            )
        ) == {"state": "queued", "attempts": 0}
        details = await runtime.db.call(
            lambda db: rows(
                db,
                "SELECT json_extract(detail_json, '$.code') AS code FROM swarm_recovery_attempts "
                "WHERE status='blocked' ORDER BY id",
            )
        )
        assert details == [{"code": leases.WAIT_REASON}] * 2
    finally:
        await runtime.close()


async def test_recovery_uses_default_gateway_check_with_supervisor_socket(
    store, tmp_path, monkeypatch
):
    from test_local_go_gateway import gateway_fixture

    from roami_agent.server.configuration import Settings

    socket = str(tmp_path / "gateway.sock")
    monkeypatch.setenv("ROAMI_MODEL_GATEWAY_SOCKET", socket)
    settings = Settings(endpoint="https://fixture.invalid/v1", model="fixture")
    runtime = Runtime(store, ConversationModel(), settings=settings)
    try:
        goal = await create_goal(runtime)
        requests = []
        async with gateway_fixture(socket, requests, events=encoded({"data": ROUTE_OK}).encode()):
            receipt = await runtime.preflight.recover(OWNER, goal.sid)
        assert receipt["status"] == "ok"
        assert len(requests) == 1 and requests[0][0] == "POST /internal/route-preflight HTTP/1.1"
        assert (
            next(step for step in receipt["steps"] if step["step"] == "route_admission")["result"][
                "callId"
            ]
            == "isolated-probe"
        )
    finally:
        await runtime.close()
