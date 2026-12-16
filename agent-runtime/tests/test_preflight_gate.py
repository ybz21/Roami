"""Fault injection at the durable goal recovery and scheduler boundaries."""

import asyncio
import hashlib
import json
from types import SimpleNamespace

import httpx
import pytest
from swarm_socket_fixtures import peer_transport
from test_native_main import stopped
from test_runtime import ConversationModel, until
from test_swarm_goal_pulse import OWNER, claim, configure, create_goal, due, ledger, write

from roami_agent.app import Runtime
from roami_agent.coordinator.main_execution import main_binding
from roami_agent.dispatch.swarm_provider_generations import bind_prepared_member, provider_for_work
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.providers.native_revival import prepare_revival
from roami_agent.server.http import create_app
from roami_agent.server.swarm_socket_auth import SwarmSocketAuth
from roami_agent.storage import swarm_recovery_attempts as recovery_attempts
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


async def test_revival_adopts_pre_upgrade_launch_with_its_original_timeout(tmp_path):
    native = NativeFixture(tmp_path)
    binding = {
        "binding_json": encoded(native.original),
        "launch_key": "origin",
        "session_id": "original",
        "provider_id": "provider",
        "executor": "codex",
        "model": "fixture",
    }
    native.claim = (
        "native-restore:"
        + hashlib.sha256(encoded(["origin", "original", "provider"]).encode()).hexdigest()
    )
    launches = []

    async def command(sub, *args, spec=None):
        if sub == "launch":
            launches.append(spec)
            assert spec["key"] == native.claim
            if spec["timeoutSeconds"] != 60:
                raise DomainError("LAUNCH_KEY_CONFLICT", 409)
        return await native.command(sub, *args, spec=spec)

    receipt = {}
    proof = await prepare_revival(command, binding, recovery_receipt=receipt)
    first, retry = launches
    assert first["timeoutSeconds"] == 120
    assert retry == {**first, "timeoutSeconds": 60}
    assert proof == native.prepared(current=True)
    assert receipt == {
        "launchKey": native.claim,
        "sourceKey": "origin",
        "sessionId": "restored",
        "adopted": True,
    }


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


class RebuildFixture:
    def __init__(self, directory, *, initial_error="SESSION_BINDING_UNAVAILABLE"):
        self.directory = str(directory)
        self.initial_error = initial_error
        self.calls = []
        self.launched_specs = []
        self.launched_specs_by_key = {}
        self.actual_launches = 0
        self.counter = 0
        self.sessions = {}
        self.broken_keys = set()
        self.prepared_overrides = {}
        self.launch_error = None
        self.on_status = None
        self.on_prepared = None

    def register(
        self,
        *,
        launch_key,
        session_id,
        provider_id,
        executor,
        model,
        classifier_model=None,
        allow_metered=False,
        permission="",
        provider_home_explicit=False,
        omit_spec_permission=False,
        omit_spec_allow_metered=False,
        already_closed=False,
        broken=True,
    ):
        binding = {
            "id": session_id,
            "name": session_id,
            "pane": f"pane-{session_id}",
            "created": 1,
            "nativeProcessIdentity": f"proc-{session_id}",
            "providerConversationId": provider_id,
            "directory": self.directory,
            "directoryProof": f"proof-{session_id}",
            "hostProof": "host-1",
            "providerHome": self.directory,
            "providerHomeProof": "home-1",
            "providerHomeExplicit": provider_home_explicit,
        }
        self.sessions[launch_key] = {
            "launchKey": launch_key,
            "sessionId": session_id,
            "providerId": provider_id,
            "executor": executor,
            "model": model,
            "classifierModel": classifier_model,
            "allowMetered": allow_metered,
            "permission": permission,
            "providerHomeExplicit": provider_home_explicit,
            "omitSpecPermission": omit_spec_permission,
            "omitSpecAllowMetered": omit_spec_allow_metered,
            "binding": binding,
            "workspace": {"directory": self.directory},
            "closed": already_closed,
        }
        if broken:
            self.broken_keys.add(launch_key)
        return {
            "ready": True,
            "launchKey": launch_key,
            "sessionId": session_id,
            "executor": executor,
            "configuredModel": model,
            **({"classifierModel": classifier_model} if classifier_model else {}),
            "sessionBinding": binding,
            "workspace": {"directory": self.directory},
        }

    async def command(self, sub, *arguments, spec=None):
        self.calls.append((sub, arguments))
        if sub == "recovery-status":
            key = arguments[-1]
            if key in self.broken_keys:
                raise DomainError(self.initial_error, 409)
            item = self.sessions[key]
            return {
                "state": "ready",
                "sessionId": item["sessionId"],
                "providerId": item["providerId"],
                "executor": item["executor"],
                "configuredModel": item["model"],
                **({"classifierModel": item["classifierModel"]} if item["classifierModel"] else {}),
                "allowMetered": item["allowMetered"],
                "gatewayRouted": item["executor"] not in {"antigravity", "mcode"},
            }
        if sub == "status":
            if self.on_status is not None:
                cb = self.on_status
                self.on_status = None
                await cb()
            key = arguments[-1]
            item = self.sessions[key]
            payload = {
                "state": "closed" if item["closed"] else "succeeded",
                "session": item["sessionId"],
                "sessionBinding": item["binding"],
                "workspace": item["workspace"],
                "configuredModel": item["model"],
                **({"classifierModel": item["classifierModel"]} if item["classifierModel"] else {}),
                "sessionClosed": item["closed"],
                "result": {"state": "succeeded", "inputStopped": True, "outcomeKnown": True},
            }
            if not item["omitSpecPermission"]:
                payload["specPermission"] = item["permission"]
            if not item["omitSpecAllowMetered"]:
                payload["specAllowMetered"] = item["allowMetered"]
            return payload
        if sub == "close":
            key = arguments[-1]
            item = self.sessions[key]
            item["closed"] = True
            return {"state": "closed", "session": item["sessionId"], "sessionClosed": True}
        if sub == "launch":
            assert spec is not None and spec.get("persistent") is True
            self.launched_specs.append(spec)
            if self.launch_error is not None:
                err = self.launch_error
                self.launch_error = None
                raise err
            # Mirror Go Service.Launch idempotency: same launch key + identical spec reuses the prior session.
            if spec["key"] in self.sessions:
                if self.launched_specs_by_key[spec["key"]] != spec:
                    raise DomainError("LAUNCH_KEY_CONFLICT", 409)
                existing = self.sessions[spec["key"]]
                return {
                    "state": "succeeded",
                    "session": existing["sessionId"],
                    "result": {"state": "succeeded", "inputStopped": True, "outcomeKnown": True},
                }
            self.launched_specs_by_key[spec["key"]] = spec
            self.actual_launches += 1
            self.counter += 1
            sid = f"rebuilt-session-{self.counter}"
            pid = (
                f"mvs_{self.counter:032x}"
                if spec["executor"] == "mcode"
                else f"rebuilt-provider-{self.counter}"
            )
            prior = next(iter(self.sessions.values()))
            self.register(
                launch_key=spec["key"],
                session_id=sid,
                provider_id=pid,
                executor=spec["executor"],
                model=spec["model"],
                classifier_model=spec.get("classifierModel"),
                allow_metered=bool(spec.get("allowMetered")),
                permission=spec.get("permission", ""),
                provider_home_explicit=prior["providerHomeExplicit"],
                broken=False,
            )
            return {
                "state": "succeeded",
                "session": sid,
                "result": {"state": "succeeded", "inputStopped": True, "outcomeKnown": True},
            }
        if sub == "prepared":
            key = arguments[-1]
            item = self.sessions[key]
            binding = {**item["binding"], **self.prepared_overrides}
            if self.on_prepared is not None:
                cb = self.on_prepared
                self.on_prepared = None
                await cb()
            return {
                "ready": True,
                "launchKey": key,
                "sessionId": item["sessionId"],
                "executor": item["executor"],
                "configuredModel": item["model"],
                **({"classifierModel": item["classifierModel"]} if item["classifierModel"] else {}),
                "gatewayRouted": item["executor"] not in {"antigravity", "mcode"},
                "sessionBinding": binding,
                "workspace": item["workspace"],
            }
        raise AssertionError(f"unexpected command: {sub} {arguments}")


async def test_l1_transient_failures_never_open_breaker_and_reset_on_recovery(
    recovery, monkeypatch
):
    from roami_agent.dispatch import goal_reconciler
    from roami_agent.spi import ScheduleTrigger
    from roami_agent.storage import swarm_schedule_trigger

    codes = [
        "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
        "MODEL_GATEWAY_PREFLIGHT_FAILED",
        "AGENT_RUNTIME_UNAVAILABLE",
        "MODEL_GATEWAY_TIMEOUT",
        "MODEL_GATEWAY_RATE_LIMITED",
        "MODEL_GATEWAY_UNAVAILABLE",
        "SESSION_NOT_IDLE",
        "WORKSPACE_BUSY",
        "MODEL_HTTP_503",
        "MODEL_HTTP_429",
        "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
        "AGENT_RUNTIME_UNAVAILABLE",
        "MODEL_GATEWAY_TIMEOUT",
        "MODEL_GATEWAY_RATE_LIMITED",
    ]
    index = 0

    async def transient_route(_):
        nonlocal index
        if index < len(codes):
            code = codes[index]
            index += 1
            raise DomainError(code, 503)
        return ROUTE_OK

    recovery.runtime.preflight.route_check = transient_route
    await configure(recovery)
    for step_no in range(1, len(codes) + 1):
        stamp = (step_no + 1) * 900
        monkeypatch.setattr(goal_reconciler, "now_ms", lambda stamp=stamp: stamp)
        job = await due(recovery, stamp)
        await recovery.runtime.goal_reconciler.run(job)
        current = await ledger(recovery)
        assert current["breaker_opened_ms"] is None
        assert current["breaker_attempts"] == 0
        assert current["state"] == "degraded"
        heal = json.loads(current["heal_actions_json"])
        assert heal["tier"] == "L1" and heal["transientFailures"] == step_no

    index = 0
    wake = await write(
        recovery,
        lambda db: swarm_schedule_trigger.queue(
            db, OWNER, recovery.sid, recovery.gid, ScheduleTrigger(recovery.gid, {"slot": "l1"})
        ),
    )
    wake_job = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT * FROM jobs WHERE id=?", (wake["jobId"],))
    )
    await recovery.runtime.scheduler._execute_job(wake_job)
    assert (await ledger(recovery))["breaker_opened_ms"] is None
    assert (
        await recovery.runtime.db.call(
            lambda db: row(db, "SELECT state,attempts FROM jobs WHERE id=?", (wake["jobId"],))
        )
    ) == {"state": "queued", "attempts": 1}

    index = len(codes)
    stamp = (len(codes) + 2) * 900
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda stamp=stamp: stamp)
    await recovery.runtime.goal_reconciler.run(await due(recovery, stamp))
    recovered = await ledger(recovery)
    assert recovered["state"] == "healthy"
    assert recovered["breaker_opened_ms"] is None
    assert recovered["breaker_attempts"] == 0
    assert json.loads(recovered["heal_actions_json"]).get("transientFailures", 0) == 0


async def test_l1_exponential_backoff_schedules_real_job_available_ms_at_30s_2m_5m(
    recovery, monkeypatch
):
    from roami_agent.dispatch import goal_reconciler
    from roami_agent.storage import swarm_goal_pulse as pulse

    transient_errors = [
        DomainError("MODEL_GATEWAY_UNAVAILABLE", 503),
        DomainError("MODEL_GATEWAY_RATE_LIMITED", 429),
        DomainError("MODEL_GATEWAY_TIMEOUT", 503),
    ]

    async def flaky_route(_):
        if transient_errors:
            raise transient_errors.pop(0)
        return ROUTE_OK

    recovery.runtime.preflight.route_check = flaky_route
    start = (await ledger(recovery))["next_due_ms"]
    clock = [start]
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])
    job = await due(recovery, clock[0])
    expected_delays = [30_000, 120_000, 300_000]

    for attempt_no, expected_delay in enumerate(expected_delays, start=1):
        await recovery.runtime.goal_reconciler.run(job)
        saved = await recovery.runtime.db.call(
            lambda db: row(
                db, "SELECT state,attempts,available_ms FROM jobs WHERE id=?", (job["id"],)
            )
        )
        assert saved == {
            "state": "queued",
            "attempts": attempt_no,
            "available_ms": clock[0] + expected_delay,
        }
        # Same occurrence stays queued so queue_due does not spawn a duplicate before backoff expires.
        assert (
            await write(
                recovery,
                lambda db, due_at=clock[0] + expected_delay - 1: pulse.queue_due(db, due_at),
            )
            == 0
        )
        clock[0] += expected_delay

    await recovery.runtime.goal_reconciler.run(job)
    done = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT state FROM jobs WHERE id=?", (job["id"],))
    )
    assert done == {"state": "done"}
    assert (await ledger(recovery))["state"] == "healthy"
    assert (await ledger(recovery))["breaker_opened_ms"] is None


async def test_scheduled_wake_recovers_from_l1_to_healthy_without_intermediate_pulse(
    recovery, monkeypatch
):
    from roami_agent.spi import ScheduleTrigger
    from roami_agent.storage import swarm_schedule_trigger

    clock = [2_000_000]
    monkeypatch.setattr(swarm_schedule_trigger, "now_ms", lambda: clock[0])
    fail_once = [True]

    async def route(_):
        if fail_once[0]:
            fail_once[0] = False
            raise DomainError("MODEL_GATEWAY_UNAVAILABLE", 503)
        return ROUTE_OK

    recovery.runtime.preflight.route_check = route
    await configure(recovery, stamp=1_000_000, interval=900_000)
    wake = await write(
        recovery,
        lambda db: swarm_schedule_trigger.queue(
            db,
            OWNER,
            recovery.sid,
            recovery.gid,
            ScheduleTrigger(recovery.gid, {"slot": "wake-only"}),
            stamp=clock[0],
        ),
    )
    job = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT * FROM jobs WHERE id=?", (wake["jobId"],))
    )
    await recovery.runtime.scheduler._execute_job(job)
    assert (await ledger(recovery))["state"] == "degraded"
    queued = await recovery.runtime.db.call(
        lambda db: row(
            db, "SELECT state,attempts,available_ms FROM jobs WHERE id=?", (wake["jobId"],)
        )
    )
    assert queued == {"state": "queued", "attempts": 1, "available_ms": clock[0] + 30_000}

    clock[0] += 30_000
    job = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT * FROM jobs WHERE id=?", (wake["jobId"],))
    )
    await recovery.runtime.scheduler._execute_job(job)
    done = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT state FROM jobs WHERE id=?", (wake["jobId"],))
    )
    assert done == {"state": "done"}
    recovered = await ledger(recovery)
    assert recovered["state"] == "healthy"
    assert json.loads(recovered["heal_actions_json"]).get("transientFailures", 0) == 0


async def test_l2_binding_unavailable_rebuilds_main_and_member_preserving_config(store, tmp_path):
    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime, with_work=True)
        fixture = RebuildFixture(tmp_path)
        main_proof = fixture.register(
            launch_key="main-origin",
            session_id="main-old",
            provider_id="main-provider-old",
            executor="claude",
            model="claude-main",
            classifier_model="claude-classifier",
            allow_metered=True,
            permission="plan",
            provider_home_explicit=True,
        )
        member_proof = fixture.register(
            launch_key="member-origin",
            session_id="member-old",
            provider_id="member-provider-old",
            executor="codex",
            model="codex-worker",
            allow_metered=False,
            permission="",
            provider_home_explicit=True,
        )

        def seed(db):
            team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (goal.sid,))
            member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (goal.sid,))
            db.execute(
                "INSERT INTO coordinator_providers VALUES(?,?,?,?,?,?,?,?,?,?)",
                (
                    OWNER,
                    goal.cid,
                    1,
                    "claude",
                    "claude-main",
                    "main-origin",
                    "main-old",
                    "main-provider-old",
                    encoded(main_proof["sessionBinding"]),
                    1,
                ),
            )
            db.execute("UPDATE swarm_members SET model='codex-worker' WHERE id=?", (member["id"],))
            bind_prepared_member(db, team, member, member["execution_generation"], member_proof)
            db.execute(
                "UPDATE swarm_work_items SET model='codex-worker' WHERE id=?",
                (goal.work["id"],),
            )
            db.execute(
                "UPDATE tasks SET state='queued',intent_json=json_set(intent_json,"
                "'$.target.sessionId',?,'$.target.providerLaunchKey',?) WHERE id=?",
                ("member-old", "member-origin", goal.work["task_id"]),
            )

        await write(goal, seed)
        seen_routes = []

        async def route(item):
            seen_routes.append(item)
            return ROUTE_OK

        runtime.preflight.command = fixture.command
        runtime.preflight.route_check = route

        receipt = await runtime.preflight.run(OWNER, goal.sid)
        assert receipt["status"] == "ok"
        closed_keys = [args[-1] for sub, args in fixture.calls if sub == "close"]
        assert closed_keys == ["main-origin", "member-origin"]
        assert len(fixture.launched_specs) == 2
        main_spec, member_spec = fixture.launched_specs
        assert main_spec["title"] == "swarm.session.rebuild"
        assert main_spec["directory"] == str(tmp_path)
        assert main_spec["executor"] == "claude" and main_spec["model"] == "claude-main"
        assert main_spec["classifierModel"] == "claude-classifier"
        assert main_spec["allowMetered"] is True and main_spec["permission"] == "plan"
        assert member_spec["title"] == "swarm.session.rebuild"
        assert member_spec["directory"] == str(tmp_path)
        assert member_spec["executor"] == "codex" and member_spec["model"] == "codex-worker"
        assert "permission" not in member_spec and "allowMetered" not in member_spec

        main_row = await runtime.db.call(
            lambda db: row(
                db,
                "SELECT generation,session_id,provider_id,launch_key FROM coordinator_providers "
                "WHERE owner_id=? AND conversation_id=? ORDER BY generation DESC LIMIT 1",
                (OWNER, goal.cid),
            )
        )
        assert main_row["generation"] == 2
        assert main_row["session_id"] == "rebuilt-session-1"
        assert main_row["provider_id"] == "rebuilt-provider-1"

        member_row = await runtime.db.call(
            lambda db: row(
                db,
                "SELECT p.generation,p.session_id,p.provider_id,p.launch_key,w.execution_generation,"
                "t.intent_json FROM swarm_members m JOIN swarm_member_provider_generations p "
                "ON p.member_id=m.id AND p.generation=m.execution_generation "
                "JOIN swarm_work_items w ON w.id=m.current_work_id "
                "JOIN tasks t ON t.id=w.task_id WHERE m.swarm_id=?",
                (goal.sid,),
            )
        )
        assert member_row["generation"] == 2 and member_row["execution_generation"] == 2
        assert member_row["session_id"] == "rebuilt-session-2"
        assert member_row["provider_id"] == "rebuilt-provider-2"
        intent = json.loads(member_row["intent_json"])
        assert intent["target"]["sessionId"] == "rebuilt-session-2"
        assert intent["target"]["providerLaunchKey"] == member_row["launch_key"]

        main_events = await runtime.db.call(
            lambda db: rows(
                db,
                "SELECT payload_json FROM events WHERE conversation_id=? "
                "AND kind='project.main.execution.changed'",
                (goal.cid,),
            )
        )
        assert len(main_events) == 1
        assert json.loads(main_events[0]["payload_json"])["replacedFrom"] == "main-origin"

        rebuild_audit = await runtime.db.call(
            lambda db: rows(
                db,
                "SELECT status,json_extract(detail_json,'$.target') AS target "
                "FROM swarm_recovery_attempts WHERE step='session_rebuild' ORDER BY id",
            )
        )
        assert len(rebuild_audit) == 2
        assert rebuild_audit[0] == {"status": "ok", "target": "main"}
        assert rebuild_audit[1]["status"] == "ok" and rebuild_audit[1]["target"].startswith(
            "member:"
        )
        assert not await runtime.db.call(lambda db: leases.read(db, 0))
        assert {
            "executor": "claude",
            "model": "claude-main",
            "role": "main",
            "freeOnly": False,
        } in seen_routes
        assert {
            "executor": "claude",
            "model": "claude-classifier",
            "role": "main",
            "freeOnly": False,
        } in seen_routes
    finally:
        await runtime.close()


@pytest.mark.parametrize(
    "omit_field",
    ["omit_spec_permission", "omit_spec_allow_metered"],
)
async def test_l2_rebuild_blocks_before_close_when_permission_or_metered_unconfirmed(
    recovery, tmp_path, omit_field
):
    fixture = RebuildFixture(tmp_path)
    member_proof = fixture.register(
        launch_key="unconfirmed-origin",
        session_id="unconfirmed-session",
        provider_id="unconfirmed-provider",
        executor="claude",
        model="claude-main",
        **{omit_field: True},
    )

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute(
            "UPDATE swarm_members SET executor='claude',model='claude-main' WHERE id=?",
            (member["id"],),
        )
        bind_prepared_member(db, team, member, member["execution_generation"], member_proof)

    await write(recovery, seed)
    recovery.runtime.preflight.command = fixture.command
    receipt = await recovery.runtime.preflight.run(OWNER, recovery.sid)
    assert receipt["status"] == "blocked"
    assert receipt["steps"][-1]["code"] == "SESSION_RECOVERY_BINDING_CONFLICT"
    assert not [sub for sub, _ in fixture.calls if sub in {"close", "launch"}]


@pytest.mark.parametrize(
    "error_code",
    [
        "SESSION_RECOVERY_WORKSPACE_CHANGED",
        "SESSION_RECOVERY_HOOKS_UNAVAILABLE",
        "SESSION_DIRECTORY_CHANGED",
    ],
)
async def test_l2_real_cli_adapter_passes_through_workspace_hooks_and_directory_changed(
    recovery, tmp_path, monkeypatch, error_code
):
    from roami_agent.executors import roami_cli
    from roami_agent.executors.roami_cli import CodingExecutor

    fixture = RebuildFixture(tmp_path, initial_error=error_code)
    member_proof = fixture.register(
        launch_key="cli-origin",
        session_id="cli-session",
        provider_id="cli-provider",
        executor="codex",
        model="fixture",
        permission="",
        allow_metered=False,
    )

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
        bind_prepared_member(db, team, member, member["execution_generation"], member_proof)

    await write(recovery, seed)

    async def fake_execute(argv, *, timeout, excluded_env=None, input_data=None):
        sub, *args = argv[3:]
        spec = json.loads(input_data.decode()) if input_data is not None else None
        try:
            data = await fixture.command(sub, *args, spec=spec)
        except DomainError as exc:
            return {"exitCode": 1, "stdout": "", "stderr": exc.code + "\n"}
        return {"exitCode": 0, "stdout": encoded(data), "stderr": ""}

    monkeypatch.setattr(roami_cli, "execute", fake_execute)
    executor = CodingExecutor(recovery.runtime.db, recovery.runtime.settings)
    recovery.runtime.preflight.command = executor.command

    receipt = await recovery.runtime.preflight.run(OWNER, recovery.sid)
    assert receipt["status"] == "ok"
    assert [sub for sub, _ in fixture.calls if sub == "close"] == ["close"]
    assert len(fixture.launched_specs) == 1
    assert "permission" not in fixture.launched_specs[0]


@pytest.mark.parametrize(
    "override",
    [
        {"hostProof": "other-host"},
        {"providerHome": "/different/profile"},
        {"providerHomeProof": "different-home-proof"},
        {"providerHomeExplicit": True},
    ],
)
async def test_l2_rebuild_blocks_on_host_provider_home_or_explicit_mode_change(
    recovery, tmp_path, override
):
    fixture = RebuildFixture(tmp_path)
    member_proof = fixture.register(
        launch_key="env-origin",
        session_id="env-session",
        provider_id="env-provider",
        executor="codex",
        model="fixture",
        provider_home_explicit=False,
    )
    fixture.prepared_overrides = override

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
        bind_prepared_member(db, team, member, member["execution_generation"], member_proof)

    await write(recovery, seed)
    recovery.runtime.preflight.command = fixture.command
    receipt = await recovery.runtime.preflight.run(OWNER, recovery.sid)
    assert receipt["status"] == "blocked"
    assert receipt["steps"][-1]["code"] == "SESSION_RECOVERY_BINDING_CONFLICT"
    assert await recovery.runtime.db.call(
        lambda db: row(
            db,
            "SELECT execution_generation FROM swarm_members WHERE swarm_id=?",
            (recovery.sid,),
        )
    ) == {"execution_generation": 1}


async def test_l2_already_closed_session_rebuilds_without_redundant_close(recovery, tmp_path):
    fixture = RebuildFixture(tmp_path, initial_error="SESSION_RECOVERY_EXPLICITLY_CLOSED")
    member_proof = fixture.register(
        launch_key="closed-origin",
        session_id="closed-session",
        provider_id="closed-provider",
        executor="codex",
        model="fixture",
        already_closed=True,
    )

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
        bind_prepared_member(db, team, member, member["execution_generation"], member_proof)

    await write(recovery, seed)
    recovery.runtime.preflight.command = fixture.command
    receipt = await recovery.runtime.preflight.run(OWNER, recovery.sid)
    assert receipt["status"] == "ok"
    assert not [sub for sub, _ in fixture.calls if sub == "close"]
    assert len(fixture.launched_specs) == 1


async def open_recovery_breaker(goal, monkeypatch, reason, *, interval=60_000):
    from roami_agent.dispatch import goal_reconciler, preflight_gate
    from roami_agent.storage.swarm_goal_pulse import HALF_OPEN_COOLDOWN_MS

    opened = 1_000_000
    await configure(goal, stamp=opened, interval=interval)
    await write(
        goal,
        lambda db: db.execute(
            "UPDATE swarm_goal_pulse SET breaker_opened_ms=?,stall_reason=?,state='stalled' "
            "WHERE swarm_id=?",
            (opened, reason, goal.sid),
        ),
    )
    clock = [opened + HALF_OPEN_COOLDOWN_MS]
    monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock[0])
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])
    return clock


@pytest.mark.parametrize(
    "reason", ["SESSION_RECOVERY_EXPLICITLY_CLOSED", "SESSION_BINDING_UNAVAILABLE"]
)
async def test_half_open_rebuilds_broken_binding_and_preserves_metered_selection(
    recovery, tmp_path, monkeypatch, reason
):
    model = "8262b57d-14d7-46c6-a394-97ecdd0c0d21"
    native = RebuildFixture(tmp_path, initial_error=reason)
    proof = native.register(
        launch_key="origin",
        session_id="original",
        provider_id="provider",
        executor="claude",
        model=model,
        allow_metered=True,
        already_closed=reason == "SESSION_RECOVERY_EXPLICITLY_CLOSED",
    )

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute(
            "UPDATE swarm_members SET model=?,executor='claude' WHERE id=?", (model, member["id"])
        )
        bind_prepared_member(db, team, member, member["execution_generation"], proof)

    async def command(sub, *args, spec=None):
        if sub == "launch":
            reservations = await recovery.runtime.db.call(lambda db: leases.read(db, clock[0]))
            assert [lease["lease_until_ms"] for lease in reservations] == [clock[0] + 180_000]
        response = await native.command(sub, *args, spec=spec)
        if sub == "status" and args[-1] == "origin":
            response["configuredModel"] = "free-launch-model"
        return response

    routes = []

    async def check_route(route):
        routes.append(route)
        return ROUTE_OK

    await write(recovery, seed)
    recovery.runtime.preflight.command = command
    recovery.runtime.preflight.route_check = check_route
    clock = await open_recovery_breaker(recovery, monkeypatch, reason)
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))

    state = await ledger(recovery)
    assert state["state"] == "healthy" and state["breaker_opened_ms"] is None
    assert state["stall_reason"] is None
    assert len(native.launched_specs) == 1
    assert native.launched_specs[0]["allowMetered"] is True
    assert native.launched_specs[0]["model"] == model
    assert native.launched_specs[0]["directory"] == str(tmp_path)
    assert {"executor": "claude", "model": model, "role": "worker", "freeOnly": False} in routes
    receipts = await recovery.runtime.db.call(
        lambda db: rows(
            db,
            "SELECT step,status FROM swarm_recovery_attempts "
            "WHERE step IN ('session_rebuild','half_open_probe') ORDER BY id",
        )
    )
    assert receipts == [
        {"step": "session_rebuild", "status": "ok"},
        {"step": "half_open_probe", "status": "ok"},
    ]


async def test_half_open_revives_missing_session_after_gateway_failure(
    recovery, tmp_path, monkeypatch
):
    native = await setup_member(recovery, tmp_path)
    clock = await open_recovery_breaker(recovery, monkeypatch, "MODEL_GATEWAY_UNAVAILABLE")
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert native.recovered
    assert (await ledger(recovery))["breaker_opened_ms"] is None


async def test_failed_half_open_revives_latch_exhaustion_and_allow_manual_recovery(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.storage import swarm_recovery_attempts as attempts
    from roami_agent.storage.swarm_goal_pulse import HALF_OPEN_COOLDOWN_MS

    native = await setup_member(recovery, tmp_path)
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_TARGET_NOT_FOUND")
    launches = 0

    async def command(sub, *args, spec=None):
        nonlocal launches
        if sub == "launch":
            launches += 1
            assert spec["restoreBinding"] is True
            recorded, reservations = await recovery.runtime.db.call(
                lambda db: (
                    rows(
                        db,
                        "SELECT id FROM swarm_recovery_attempts WHERE swarm_id=? AND step=?",
                        (recovery.sid, attempts.REVIVAL_STARTED_STEP),
                    ),
                    leases.read(db, clock[0]),
                )
            )
            assert len(recorded) == launches and len(reservations) == 1
            assert reservations[0]["lease_until_ms"] == clock[0] + 180_000
            raise DomainError("SESSION_RECOVERY_UNCONFIRMED", 409)
        return await native.command(sub, *args, spec=spec)

    recovery.runtime.preflight.command = command
    for expected in (
        "SESSION_RECOVERY_UNCONFIRMED",
        "SWARM_SELF_HEAL_EXHAUSTED",
        "SWARM_SELF_HEAL_EXHAUSTED",
    ):
        await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
        assert (await ledger(recovery))["stall_reason"] == expected
        clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    assert launches == 2
    assert native.commands.count("status") == 2
    assert await recovery.runtime.db.call(
        lambda db: row(
            db,
            "SELECT status,json_extract(detail_json,'$.code') AS code,"
            "json_extract(detail_json,'$.lastError') AS cause FROM swarm_recovery_attempts "
            "WHERE swarm_id=? AND step=?",
            (recovery.sid, attempts.REVIVAL_STEP),
        )
    ) == {
        "status": "blocked",
        "code": "SWARM_SELF_HEAL_EXHAUSTED",
        "cause": "SESSION_RECOVERY_UNCONFIRMED",
    }

    recovery.runtime.preflight.command = native.command
    manual = await recovery.runtime.preflight.recover(OWNER, recovery.sid)
    assert manual["status"] == "ok"
    assert native.recovered
    assert (await ledger(recovery))["breaker_opened_ms"] is None


@pytest.mark.parametrize(
    "second_error", ("SESSION_PREPARATION_UNCONFIRMED", "CODING_EXECUTOR_UNAVAILABLE")
)
async def test_failed_half_open_rebuilds_latch_exhaustion_across_cooldowns(
    recovery, tmp_path, monkeypatch, second_error
):
    from roami_agent.storage.swarm_goal_pulse import HALF_OPEN_COOLDOWN_MS

    native = await setup_member(recovery, tmp_path)
    launches = []

    async def command(sub, *args, spec=None):
        if sub == "recovery-status":
            raise DomainError("SESSION_BINDING_UNAVAILABLE", 409)
        if sub == "status":
            return {
                "session": "original",
                "sessionBinding": native.original,
                "sessionClosed": True,
                "specPermission": "",
                "specAllowMetered": False,
            }
        assert sub == "launch"
        launches.append(spec)
        raise DomainError(
            second_error if len(launches) == 2 else "SESSION_PREPARATION_UNCONFIRMED", 409
        )

    recovery.runtime.preflight.command = command
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE")
    for probe_code, stall_reason in (
        ("SESSION_PREPARATION_UNCONFIRMED", "SESSION_PREPARATION_UNCONFIRMED"),
        (
            ("CODING_EXECUTOR_UNAVAILABLE", "SESSION_PREPARATION_UNCONFIRMED")
            if second_error == "CODING_EXECUTOR_UNAVAILABLE"
            else ("SWARM_SELF_HEAL_EXHAUSTED", "SWARM_SELF_HEAL_EXHAUSTED")
        ),
        (None, "SWARM_SELF_HEAL_EXHAUSTED"),
        (None, "SWARM_SELF_HEAL_EXHAUSTED"),
    ):
        await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
        stalled = await ledger(recovery)
        assert stalled["stall_reason"] == stall_reason
        if probe_code:
            assert json.loads(stalled["heal_actions_json"])["halfOpenProbe"]["code"] == probe_code
        clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    assert len(launches) == 2


@pytest.mark.parametrize(
    "failure_codes,expected",
    [
        (("SESSION_NOT_IDLE",), "SESSION_NOT_IDLE"),
        (("SWARM_SELF_HEAL_EXHAUSTED", "SESSION_NOT_IDLE"), "SESSION_NOT_IDLE"),
        (("SWARM_SELF_HEAL_EXHAUSTED", "SWARM_SELF_HEAL_EXHAUSTED"), "SWARM_SELF_HEAL_EXHAUSTED"),
        (
            ("SESSION_NOT_IDLE", "SWARM_RECOVERY_EVIDENCE_PENDING"),
            "SWARM_RECOVERY_EVIDENCE_PENDING",
        ),
        (("SESSION_RECOVERY_BINDING_CONFLICT",), "SESSION_RECOVERY_BINDING_CONFLICT"),
        (("SWARM_TEAM_UNAVAILABLE",), "SWARM_TEAM_UNAVAILABLE"),
        (("MAIN_BUSY",), "MAIN_BUSY"),
        ((leases.WAIT_REASON,), leases.WAIT_REASON),
    ],
)
async def test_rebuild_isolates_target_failures_and_stops_on_safety_errors(
    store, tmp_path, monkeypatch, failure_codes, expected
):
    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime, names=("First", "Second", "Third"))
        native = RebuildFixture(tmp_path)
        clock = await open_recovery_breaker(goal, monkeypatch, "SESSION_BINDING_UNAVAILABLE")

        def seed(db):
            team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (goal.sid,))
            members = rows(
                db, "SELECT * FROM swarm_members WHERE swarm_id=? ORDER BY id", (goal.sid,)
            )
            for index, member in enumerate(members):
                proof = native.register(
                    launch_key=f"origin-{index}",
                    session_id=f"session-{index}",
                    provider_id=f"provider-{index}",
                    executor="codex",
                    model="fixture",
                    already_closed=index >= len(failure_codes),
                )
                db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
                bind_prepared_member(db, team, member, member["execution_generation"], proof)
                if (
                    index < len(failure_codes)
                    and failure_codes[index] == "SWARM_SELF_HEAL_EXHAUSTED"
                ):
                    for _ in range(2):
                        recovery_attempts.record(
                            db,
                            goal.sid,
                            "previous",
                            recovery_attempts.REBUILD_STARTED_STEP,
                            "ok",
                            target=f"member:{member['id']}",
                            stamp=clock[0] - 1,
                        )

        async def command(sub, *args, spec=None):
            if sub == "close":
                index = int(args[-1].removeprefix("origin-"))
                raise DomainError(failure_codes[index], 409)
            return await native.command(sub, *args, spec=spec)

        async def route(_):
            return ROUTE_OK

        await write(goal, seed)
        runtime.preflight.command = command
        runtime.preflight.route_check = route
        result = await runtime.preflight.run(OWNER, goal.sid, reset=True, half_open=True)
        assert result["status"] == "blocked"
        assert result["steps"][-1]["code"] == expected
        assert (await ledger(goal))["breaker_opened_ms"] is not None
        generations = await runtime.db.call(
            lambda db: rows(
                db,
                "SELECT p.session_id,p.generation FROM swarm_members m "
                "JOIN swarm_member_provider_generations p ON p.member_id=m.id "
                "AND p.generation=m.execution_generation WHERE m.swarm_id=? ORDER BY m.id",
                (goal.sid,),
            )
        )
        if expected in {"SESSION_NOT_IDLE", "SWARM_SELF_HEAL_EXHAUSTED"}:
            assert result["steps"][-1]["failedSessions"] == [
                {"sessionId": f"session-{index}", "code": code}
                for index, code in enumerate(failure_codes)
            ]
            assert generations == [
                {"session_id": f"session-{index}", "generation": 1}
                for index in range(len(failure_codes))
            ] + [
                {"session_id": f"rebuilt-session-{index}", "generation": 2}
                for index in range(1, 4 - len(failure_codes))
            ]
        else:
            assert native.actual_launches == 0
            assert all(item["generation"] == 1 for item in generations)
    finally:
        await runtime.close()


async def setup_rebuild_member(
    recovery, tmp_path, *, already_closed=False, executor="codex", allow_metered=False
):
    rebuild = RebuildFixture(tmp_path)
    proof = rebuild.register(
        launch_key="origin",
        session_id="original",
        provider_id="provider",
        executor=executor,
        model="fixture",
        already_closed=already_closed,
        allow_metered=allow_metered,
    )

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute(
            "UPDATE swarm_members SET executor=?,model='fixture' WHERE id=?",
            (executor, member["id"]),
        )
        bind_prepared_member(db, team, member, member["execution_generation"], proof)

    await write(recovery, seed)
    return rebuild


async def test_half_open_close_refusals_back_off_without_consuming_rebuild_budget(
    recovery, tmp_path, monkeypatch
):
    rebuild = await setup_rebuild_member(recovery, tmp_path)
    clock = await open_recovery_breaker(
        recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE", interval=1_200_000
    )
    refusals = 3

    async def command(sub, *args, spec=None):
        nonlocal refusals
        if sub == "close" and refusals:
            refusals -= 1
            raise DomainError("SESSION_NOT_IDLE", 409)
        return await rebuild.command(sub, *args, spec=spec)

    recovery.runtime.preflight.command = command
    job = await due(recovery, clock[0])
    for delay in (30_000, 120_000, 300_000):
        await recovery.runtime.goal_reconciler.run(job)
        stalled = await ledger(recovery)
        assert stalled["stall_reason"] == "SESSION_BINDING_UNAVAILABLE"
        probe = json.loads(stalled["heal_actions_json"])["halfOpenProbe"]
        assert probe["code"] == "SESSION_NOT_IDLE"
        assert probe["nextRetryMs"] == clock[0] + delay
        assert rebuild.actual_launches == 0
        clock[0] += delay

    await recovery.runtime.goal_reconciler.run(job)
    assert rebuild.actual_launches == 1
    assert (await ledger(recovery))["breaker_opened_ms"] is None


async def test_rebuild_adopts_pre_upgrade_launch_with_its_original_timeout(recovery, tmp_path):
    rebuild = await setup_rebuild_member(recovery, tmp_path, already_closed=True)

    async def old_command(sub, *args, spec=None):
        if sub == "launch":
            spec = {**spec, "timeoutSeconds": 60}
        return await rebuild.command(sub, *args, spec=spec)

    async def interrupted_preparation():
        raise DomainError("SESSION_PREPARATION_UNCONFIRMED", 409)

    gate = recovery.runtime.preflight
    rebuild.on_prepared = interrupted_preparation
    gate.command = old_command
    first = await gate.run(OWNER, recovery.sid)
    assert first["status"] == "blocked"
    gate.command = rebuild.command
    second = await gate.run(OWNER, recovery.sid)
    assert second["status"] == "ok"
    assert second["fenceToken"] == first["fenceToken"]
    assert rebuild.actual_launches == 1
    assert [spec["timeoutSeconds"] for spec in rebuild.launched_specs] == [60, 120, 60]


async def test_l2_rebuild_bounded_to_two_per_15m_window_and_half_open_stays_read_only(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.dispatch import goal_reconciler, preflight_gate

    fixture = RebuildFixture(tmp_path)
    member_proof = fixture.register(
        launch_key="member-v1",
        session_id="session-v1",
        provider_id="provider-v1",
        executor="codex",
        model="fixture",
    )

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
        bind_prepared_member(db, team, member, member["execution_generation"], member_proof)

    await write(recovery, seed)
    recovery.runtime.preflight.command = fixture.command
    await configure(recovery, stamp=1_000_000, interval=60_000)

    clock = [1_060_000]
    monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock[0])
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])

    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert (await ledger(recovery))["breaker_opened_ms"] is None
    assert len(fixture.launched_specs) == 1
    first_key = fixture.launched_specs[0]["key"]

    fixture.broken_keys.add(first_key)
    clock[0] += 5 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert (await ledger(recovery))["breaker_opened_ms"] is None
    assert len(fixture.launched_specs) == 2
    second_key = fixture.launched_specs[1]["key"]

    fixture.broken_keys.add(second_key)
    clock[0] += 5 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    stalled = await ledger(recovery)
    assert stalled["state"] == "stalled"
    assert stalled["breaker_opened_ms"] == clock[0]
    assert stalled["stall_reason"] == "SWARM_SELF_HEAL_EXHAUSTED"
    assert len(fixture.launched_specs) == 2

    # Half-open probe after cooldown must remain strictly read-only and never trigger a 3rd launch.
    clock[0] += 16 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    still_stalled = await ledger(recovery)
    assert still_stalled["state"] == "stalled"
    assert still_stalled["breaker_opened_ms"] == 1_060_000 + 10 * 60_000
    assert len(fixture.launched_specs) == 2
    assert len([sub for sub, _ in fixture.calls if sub == "close"]) == 2

    # Missing sessions during half-open must also remain read-only (never call revive/launch).
    missing_native = NativeFixture(tmp_path)
    missing_native.state = "missing"
    second_item = fixture.sessions[second_key]
    missing_native.original = second_item["binding"]

    async def missing_command(sub, *args, spec=None):
        if sub == "recovery-status":
            return {
                "state": "missing",
                "sessionId": second_item["sessionId"],
                "providerId": second_item["providerId"],
                "executor": second_item["executor"],
                "configuredModel": second_item["model"],
                "allowMetered": False,
            }
        raise AssertionError(f"half-open probe must not invoke {sub}")

    recovery.runtime.preflight.command = missing_command
    clock[0] += 16 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert (await ledger(recovery))["state"] == "stalled"
    assert (await ledger(recovery))["breaker_opened_ms"] == 1_060_000 + 10 * 60_000

    # After manual repair restores the binding to ready, the next cooled-down read-only probe recovers.
    recovery.runtime.preflight.command = fixture.command
    fixture.broken_keys.discard(second_key)
    clock[0] += 16 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    recovered = await ledger(recovery)
    assert recovered["state"] == "healthy"
    assert recovered["breaker_opened_ms"] is None
    assert len(fixture.launched_specs) == 2


async def test_l2_window_counts_started_attempts_across_transient_failure_commit_conflict_and_persists_exhaustion(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.dispatch import preflight_gate

    fixture = RebuildFixture(tmp_path)
    member_proof = fixture.register(
        launch_key="flaky-origin",
        session_id="flaky-session",
        provider_id="flaky-provider",
        executor="codex",
        model="fixture",
    )

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
        bind_prepared_member(db, team, member, member["execution_generation"], member_proof)

    await write(recovery, seed)
    recovery.runtime.preflight.command = fixture.command
    clock = [5_000_000]
    monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock[0])

    # Attempt 1: close succeeds, launch fails transiently -> started receipt still consumes 1 slot.
    fixture.launch_error = DomainError("CODING_EXECUTOR_UNAVAILABLE", 503)
    first = await recovery.runtime.preflight.run(OWNER, recovery.sid)
    assert first["status"] == "blocked"
    assert first["steps"][-1]["code"] == "CODING_EXECUTOR_UNAVAILABLE"

    # Attempt 2: launch succeeds, commit hits binding conflict -> started receipt consumes 2nd slot.
    async def bump_revision():
        await write(
            recovery,
            lambda db: db.execute(
                "UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (recovery.sid,)
            ),
        )

    fixture.on_prepared = bump_revision
    clock[0] += 60_000
    second = await recovery.runtime.preflight.run(OWNER, recovery.sid)
    assert second["status"] == "blocked"
    assert second["steps"][-1]["code"] == "SESSION_RECOVERY_BINDING_CONFLICT"

    # Attempt 3 within 15m: blocked before close/launch, and exhaustion receipt persists without rollback.
    launches_before = len(fixture.launched_specs)
    clock[0] += 60_000
    third = await recovery.runtime.preflight.run(OWNER, recovery.sid)
    assert third["status"] == "blocked"
    assert third["steps"][-1]["code"] == "SWARM_SELF_HEAL_EXHAUSTED"
    assert len(fixture.launched_specs) == launches_before

    started_rows = await recovery.runtime.db.call(
        lambda db: rows(
            db,
            "SELECT step,status FROM swarm_recovery_attempts WHERE step='session_rebuild_started'",
        )
    )
    assert len(started_rows) == 2

    exhausted_row = await recovery.runtime.db.call(
        lambda db: row(
            db,
            "SELECT status,detail_json FROM swarm_recovery_attempts "
            "WHERE step='session_rebuild' AND json_extract(detail_json,'$.code')='SWARM_SELF_HEAL_EXHAUSTED'",
        )
    )
    assert exhausted_row is not None and exhausted_row["status"] == "blocked"
    detail = json.loads(exhausted_row["detail_json"])
    assert detail["recentAttempts"] == 2 and detail["limit"] == 2
    assert detail["windowMs"] == 15 * 60 * 1000 and detail["target"].startswith("member:")


async def test_l2_crash_after_started_before_close_still_counts_across_db_reopen(
    tmp_path, monkeypatch
):
    from roami_agent.dispatch import preflight_gate
    from roami_agent.storage.database import Database

    db_path = tmp_path / "runtime.db"
    workspace = tmp_path / "workspace"
    workspace.mkdir()
    fixture = RebuildFixture(workspace)
    member_proof = fixture.register(
        launch_key="crash-pre-close-origin",
        session_id="crash-pre-close-session",
        provider_id="crash-pre-close-provider",
        executor="codex",
        model="fixture",
    )

    async def route(_):
        return ROUTE_OK

    clock = [10_000_000]
    monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock[0])

    db1 = Database(db_path, tmp_path, managed=False)
    await db1.open()
    rt1 = Runtime(db1, ConversationModel())
    try:
        goal = await create_goal(rt1)

        def seed(db):
            team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (goal.sid,))
            member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (goal.sid,))
            db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
            bind_prepared_member(db, team, member, member["execution_generation"], member_proof)

        await db1.call(seed, write=True)
        rt1.preflight.command = fixture.command
        rt1.preflight.route_check = route

        async def crash_before_close():
            raise asyncio.CancelledError

        fixture.on_status = crash_before_close
        with pytest.raises(asyncio.CancelledError):
            await rt1.preflight.run(OWNER, goal.sid)
        assert not [sub for sub, _ in fixture.calls if sub == "close"]
        assert fixture.actual_launches == 0
    finally:
        await rt1.close()
        await db1.close()

    # Reopen on a fresh Database/Runtime and verify the pre-close started receipt still consumes 1 slot.
    db2 = Database(db_path, tmp_path, managed=False)
    await db2.open()
    rt2 = Runtime(db2, ConversationModel())
    try:
        rt2.preflight.command = fixture.command
        rt2.preflight.route_check = route
        started_after_reopen = await db2.call(
            lambda db: rows(
                db,
                "SELECT fence_token,step FROM swarm_recovery_attempts WHERE step='session_rebuild_started'",
            )
        )
        assert len(started_after_reopen) == 1

        clock[0] += 60_000
        recovered = await rt2.preflight.run(OWNER, goal.sid)
        assert recovered["status"] == "ok"
        assert recovered["fenceToken"] == started_after_reopen[0]["fence_token"]
        assert fixture.actual_launches == 1

        rebuilt_key = fixture.launched_specs[-1]["key"]
        fixture.broken_keys.add(rebuilt_key)
        clock[0] += 60_000
        exhausted = await rt2.preflight.run(OWNER, goal.sid)
        assert exhausted["status"] == "blocked"
        assert exhausted["steps"][-1]["code"] == "SWARM_SELF_HEAL_EXHAUSTED"
        assert fixture.actual_launches == 1
        assert [sub for sub, _ in fixture.calls if sub == "close"] == ["close"]
        exhausted_row = await db2.call(
            lambda db: row(
                db,
                "SELECT status,detail_json FROM swarm_recovery_attempts "
                "WHERE step='session_rebuild' AND json_extract(detail_json,'$.code')='SWARM_SELF_HEAL_EXHAUSTED'",
            )
        )
        assert exhausted_row is not None and exhausted_row["status"] == "blocked"
        assert json.loads(exhausted_row["detail_json"])["recentAttempts"] == 2
    finally:
        await rt2.close()
        await db2.close()


async def test_l2_crash_after_close_and_launch_before_commit_resumes_idempotently_across_db_reopen(
    tmp_path, monkeypatch
):
    from roami_agent.dispatch import preflight_gate
    from roami_agent.storage.database import Database

    db_path = tmp_path / "runtime.db"
    workspace = tmp_path / "workspace"
    workspace.mkdir()
    fixture = RebuildFixture(workspace)
    member_proof = fixture.register(
        launch_key="crash-post-close-origin",
        session_id="crash-post-close-session",
        provider_id="crash-post-close-provider",
        executor="codex",
        model="fixture",
    )

    async def route(_):
        return ROUTE_OK

    clock = [20_000_000]
    monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock[0])

    db1 = Database(db_path, tmp_path, managed=False)
    await db1.open()
    rt1 = Runtime(db1, ConversationModel())
    try:
        goal = await create_goal(rt1)

        def seed(db):
            team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (goal.sid,))
            member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (goal.sid,))
            db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
            bind_prepared_member(db, team, member, member["execution_generation"], member_proof)

        await db1.call(seed, write=True)
        rt1.preflight.command = fixture.command
        rt1.preflight.route_check = route

        async def crash_before_commit():
            raise asyncio.CancelledError

        fixture.on_prepared = crash_before_commit
        with pytest.raises(asyncio.CancelledError):
            await rt1.preflight.run(OWNER, goal.sid)
        assert [sub for sub, _ in fixture.calls if sub == "close"] == ["close"]
        assert fixture.actual_launches == 1
        first_launch_key = fixture.launched_specs[0]["key"]
        assert await db1.call(
            lambda db: row(
                db, "SELECT execution_generation FROM swarm_members WHERE swarm_id=?", (goal.sid,)
            )
        ) == {"execution_generation": 1}
    finally:
        await rt1.close()
        await db1.close()

    # Reopen on a fresh Database/Runtime: resume reuses persisted fence, launch key and closed state.
    db2 = Database(db_path, tmp_path, managed=False)
    await db2.open()
    rt2 = Runtime(db2, ConversationModel())
    try:
        rt2.preflight.command = fixture.command
        rt2.preflight.route_check = route
        prior_started = await db2.call(
            lambda db: row(
                db,
                "SELECT fence_token FROM swarm_recovery_attempts WHERE step='session_rebuild_started'",
            )
        )
        assert prior_started is not None

        clock[0] += 60_000
        resumed = await rt2.preflight.run(OWNER, goal.sid)
        assert resumed["status"] == "ok"
        assert resumed["fenceToken"] == prior_started["fence_token"]
        assert [sub for sub, _ in fixture.calls if sub == "close"] == ["close"]
        assert fixture.actual_launches == 1
        assert fixture.launched_specs[-1]["key"] == first_launch_key
        bound = await db2.call(
            lambda db: row(
                db,
                "SELECT p.generation,p.launch_key,p.session_id FROM swarm_members m "
                "JOIN swarm_member_provider_generations p "
                "ON p.member_id=m.id AND p.generation=m.execution_generation WHERE m.swarm_id=?",
                (goal.sid,),
            )
        )
        assert bound == {
            "generation": 2,
            "launch_key": first_launch_key,
            "session_id": "rebuilt-session-1",
        }

        # A 3rd attempt within 15m is blocked by the exhaustion cap and persists its audit receipt.
        fixture.broken_keys.add(first_launch_key)
        clock[0] += 60_000
        third = await rt2.preflight.run(OWNER, goal.sid)
        assert third["status"] == "blocked"
        assert third["steps"][-1]["code"] == "SWARM_SELF_HEAL_EXHAUSTED"
        assert [sub for sub, _ in fixture.calls if sub == "close"] == ["close"]
        assert fixture.actual_launches == 1
        exhausted_row = await db2.call(
            lambda db: row(
                db,
                "SELECT status,detail_json FROM swarm_recovery_attempts "
                "WHERE step='session_rebuild' AND json_extract(detail_json,'$.code')='SWARM_SELF_HEAL_EXHAUSTED'",
            )
        )
        assert exhausted_row is not None and exhausted_row["status"] == "blocked"
        detail = json.loads(exhausted_row["detail_json"])
        assert detail["recentAttempts"] == 2 and detail["limit"] == 2
    finally:
        await rt2.close()
        await db2.close()


async def test_l3_unresolved_external_action_forbids_l2_rebuild_and_half_open_probe(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.dispatch import goal_reconciler, preflight_gate

    fixture = RebuildFixture(tmp_path)
    member_proof = fixture.register(
        launch_key="member-guarded",
        session_id="session-guarded",
        provider_id="provider-guarded",
        executor="codex",
        model="fixture",
    )

    def seed(db):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (recovery.sid,))
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (recovery.sid,))
        db.execute("UPDATE swarm_members SET model='fixture' WHERE id=?", (member["id"],))
        bind_prepared_member(db, team, member, member["execution_generation"], member_proof)
        turn = row(db, "SELECT id FROM turns WHERE conversation_id=?", (recovery.cid,))["id"]
        message = row(db, "SELECT id FROM messages WHERE turn_id=? AND role='assistant'", (turn,))
        db.execute(
            "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,"
            "effect,state,idempotency_key,created_ms,updated_ms) "
            "VALUES('unsettled-write',?,?,'fixture','{}','write','unknown','unsettled-key',1,1)",
            (turn, message["id"]),
        )

    await write(recovery, seed)
    recovery.runtime.preflight.command = fixture.command
    result = await recovery.runtime.preflight.run(OWNER, recovery.sid)
    assert result["status"] == "blocked"
    assert [step["step"] for step in result["steps"]] == ["evidence"]
    assert result["steps"][0]["code"] == "SWARM_RECOVERY_EVIDENCE_PENDING"
    assert not fixture.calls

    await configure(recovery, stamp=1_000_000, interval=60_000)
    await write(
        recovery,
        lambda db: db.execute(
            "UPDATE swarm_goal_pulse SET state='stalled',breaker_attempts=1,"
            "breaker_opened_ms=1000000,stall_reason='SWARM_RECOVERY_EVIDENCE_PENDING' WHERE id=?",
            (recovery.gid,),
        ),
    )
    route_calls = 0

    async def route(_):
        nonlocal route_calls
        route_calls += 1
        return ROUTE_OK

    recovery.runtime.preflight.route_check = route
    clock = 1_000_000 + 30 * 60_000
    monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock)
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock)
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock))
    assert route_calls == 0
    assert (await ledger(recovery))["breaker_opened_ms"] == 1_000_000


async def test_l3_half_open_probe_latches_evidence_pending_and_stops_future_probes(
    recovery, monkeypatch
):
    from roami_agent.dispatch import goal_reconciler, preflight_gate

    route_calls = 0

    async def route(_):
        nonlocal route_calls
        route_calls += 1
        return ROUTE_OK[:2] + [
            {"layer": "admission", "status": "blocked", "code": "MODEL_PROXY_DAILY_LIMIT"}
        ]

    recovery.runtime.preflight.route_check = route
    await configure(recovery, stamp=1_000_000, interval=60_000)
    clock = [1_060_000]
    monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock[0])
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])

    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    opened = await ledger(recovery)
    assert opened["breaker_opened_ms"] == 1_060_000
    assert opened["stall_reason"] == "MODEL_PROXY_DAILY_LIMIT"
    assert opened["breaker_attempts"] == 1

    # Inject an unsettled write before the cooled-down half-open probe fires.
    def add_unsettled_write(db):
        turn = row(db, "SELECT id FROM turns WHERE conversation_id=?", (recovery.cid,))["id"]
        message = row(db, "SELECT id FROM messages WHERE turn_id=? AND role='assistant'", (turn,))
        db.execute(
            "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,"
            "effect,state,idempotency_key,created_ms,updated_ms) "
            "VALUES('probe-write',?,?,'fixture','{}','write','unknown','probe-key',1,1)",
            (turn, message["id"]),
        )

    await write(recovery, add_unsettled_write)
    clock[0] += 15 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    latched = await ledger(recovery)
    assert latched["breaker_opened_ms"] == 1_060_000
    assert latched["breaker_attempts"] == 1
    assert latched["stall_reason"] == "SWARM_RECOVERY_EVIDENCE_PENDING"
    assert route_calls == 1

    # Even after resolving the write later, latched EVIDENCE_PENDING prevents further auto-probes.
    clock[0] += 30 * 60_000
    before_attempts = len(
        await recovery.runtime.db.call(
            lambda db: rows(db, "SELECT id FROM swarm_recovery_attempts")
        )
    )
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert route_calls == 1
    after_attempts = await recovery.runtime.db.call(
        lambda db: rows(
            db,
            "SELECT step,json_extract(detail_json,'$.halfOpen') AS half_open "
            "FROM swarm_recovery_attempts ORDER BY id",
        )
    )
    assert len(after_attempts) == before_attempts + 1
    assert after_attempts[-1] == {"step": "evidence", "half_open": None}


async def test_l3_half_open_probe_recovers_breaker_after_cooldown_without_dispatching(
    store, monkeypatch
):
    from test_swarm_goal_pulse import post

    from roami_agent.dispatch import goal_reconciler, preflight_gate

    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime, with_work=True)
        allow = [False]
        route_calls = 0

        async def route(_):
            nonlocal route_calls
            route_calls += 1
            if allow[0]:
                return ROUTE_OK
            return ROUTE_OK[:2] + [
                {"layer": "admission", "status": "blocked", "code": "MODEL_PROXY_DAILY_LIMIT"}
            ]

        runtime.preflight.route_check = route
        await configure(goal, stamp=1_000_000, interval=60_000)
        clock = [1_060_000]
        monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock[0])
        monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])

        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        opened = await ledger(goal)
        assert opened["state"] == "stalled"
        assert opened["breaker_opened_ms"] == clock[0]
        assert route_calls == 1

        await post(goal)

        clock[0] += 5 * 60_000
        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        assert route_calls == 1
        assert (await ledger(goal))["breaker_opened_ms"] == 1_060_000

        clock[0] += 10 * 60_000
        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        assert route_calls == 2
        assert (await ledger(goal))["breaker_opened_ms"] == 1_060_000

        clock[0] += 5 * 60_000
        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        assert route_calls == 2

        allow[0] = True
        clock[0] += 10 * 60_000
        probe_job = await due(goal, clock[0])
        await runtime.goal_reconciler.run(probe_job)
        assert route_calls == 3
        healed = await ledger(goal)
        assert healed["breaker_opened_ms"] is None
        assert healed["breaker_attempts"] == 0
        assert healed["stall_reason"] is None
        assert healed["state"] == "healthy"
        probe_payload = json.loads(
            (
                await runtime.db.call(
                    lambda db: row(
                        db, "SELECT payload_json FROM jobs WHERE id=?", (probe_job["id"],)
                    )
                )
            )["payload_json"]
        )
        assert probe_payload["outcome"] == "observed" and probe_payload["halfOpenRecovered"] is True
        assert not await runtime.db.call(
            lambda db: rows(db, "SELECT id FROM swarm_coordination_batches")
        )
        assert await runtime.db.call(
            lambda db: row(
                db,
                "SELECT step,status FROM swarm_recovery_attempts WHERE step='half_open_probe'",
            )
        ) == {"step": "half_open_probe", "status": "ok"}

        clock[0] += 60_000
        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        assert (
            len(
                await runtime.db.call(
                    lambda db: rows(db, "SELECT id FROM swarm_coordination_batches")
                )
            )
            == 1
        )
    finally:
        await runtime.close()


async def test_l3_half_open_probe_transient_l1_uses_short_backoff_instead_of_15m(
    recovery, monkeypatch
):
    from roami_agent.dispatch import goal_reconciler, preflight_gate

    phase = ["l3"]

    async def route(_):
        if phase[0] == "l3":
            return ROUTE_OK[:2] + [
                {"layer": "admission", "status": "blocked", "code": "MODEL_PROXY_DAILY_LIMIT"}
            ]
        if phase[0] == "l1":
            raise DomainError("MODEL_GATEWAY_UNAVAILABLE", 503)
        return ROUTE_OK

    recovery.runtime.preflight.route_check = route
    start = (await ledger(recovery))["next_due_ms"]
    clock = [start]
    monkeypatch.setattr(preflight_gate, "now_ms", lambda: clock[0])
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda: clock[0])

    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert (await ledger(recovery))["breaker_opened_ms"] == start

    # After 15m cooldown, half-open probe hits transient 503 -> defers by 30s on the same pulse job.
    phase[0] = "l1"
    clock[0] += 15 * 60_000
    probe_job = await due(recovery, clock[0])
    await recovery.runtime.goal_reconciler.run(probe_job)
    deferred = await recovery.runtime.db.call(
        lambda db: row(db, "SELECT state,available_ms FROM jobs WHERE id=?", (probe_job["id"],))
    )
    assert deferred == {"state": "queued", "available_ms": clock[0] + 30_000}
    assert (await ledger(recovery))["stall_reason"] == "MODEL_PROXY_DAILY_LIMIT"

    # 30s later, gateway recovers -> same pulse job closes breaker without waiting another 15m.
    phase[0] = "ok"
    clock[0] += 30_000
    await recovery.runtime.goal_reconciler.run(probe_job)
    assert (await ledger(recovery))["breaker_opened_ms"] is None
    assert (await ledger(recovery))["state"] == "healthy"


async def test_gateway_preflight_classifies_transient_and_l3_http_statuses(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.dispatch import goal_reconciler
    from roami_agent.dispatch.preflight_gate import RETRYABLE, classify_fault
    from roami_agent.providers.gateway_preflight import check_route, configured_route
    from roami_agent.server.configuration import Settings

    socket = str(tmp_path / "gw.sock")
    monkeypatch.setenv("ROAMI_MODEL_GATEWAY_SOCKET", socket)
    settings = Settings(endpoint="https://fixture.invalid/v1", model="fixture")
    route = configured_route(settings, "main")

    async def serve(status_line):
        async def handle(reader, writer):
            try:
                await reader.readuntil(b"\r\n\r\n")
                writer.write(
                    f"HTTP/1.1 {status_line}\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{{}}".encode()
                )
                await writer.drain()
            finally:
                writer.close()
                await writer.wait_closed()

        return await asyncio.start_unix_server(handle, path=socket)

    cases = [
        ("429 Too Many Requests", "MODEL_GATEWAY_RATE_LIMITED", "L1"),
        ("503 Service Unavailable", "MODEL_GATEWAY_UNAVAILABLE", "L1"),
        ("401 Unauthorized", "MODEL_GATEWAY_UNAUTHORIZED", "L3"),
        ("403 Forbidden", "MODEL_GATEWAY_UNAUTHORIZED", "L3"),
        ("404 Not Found", "MODEL_GATEWAY_ENDPOINT_UNSUPPORTED", "L3"),
        ("400 Bad Request", "MODEL_GATEWAY_REQUEST_INVALID", "L3"),
        ("422 Unprocessable Entity", "MODEL_GATEWAY_REQUEST_INVALID", "L3"),
    ]
    for status_line, expected_code, expected_tier in cases:
        server = await serve(status_line)
        try:
            with pytest.raises(DomainError) as exc:
                await check_route(settings, route)
            assert exc.value.code == expected_code
            assert classify_fault(expected_code) == expected_tier
            assert (expected_code in RETRYABLE) is (expected_tier == "L1")
        finally:
            server.close()
            await server.wait_closed()
            if (tmp_path / "gw.sock").exists():
                (tmp_path / "gw.sock").unlink()

    # Verify HTTP 401/403/404 opens the goal circuit breaker immediately instead of looping in L1.
    server = await serve("401 Unauthorized")
    try:
        recovery.runtime.preflight.route_check = lambda item: check_route(settings, item)
        await configure(recovery, stamp=1_000_000, interval=60_000)
        monkeypatch.setattr(goal_reconciler, "now_ms", lambda: 1_060_000)
        await recovery.runtime.goal_reconciler.run(await due(recovery, 1_060_000))
        stalled = await ledger(recovery)
        assert stalled["state"] == "stalled"
        assert stalled["breaker_opened_ms"] == 1_060_000
        assert stalled["stall_reason"] == "MODEL_GATEWAY_UNAUTHORIZED"
    finally:
        server.close()
        await server.wait_closed()


@pytest.mark.parametrize("trigger", ["rebuild_required", "missing_fallback"])
@pytest.mark.parametrize("executor", ["antigravity", "mcode"])
async def test_native_rebuild_preserves_gateway_routed_false_and_skips_route_check(
    store, tmp_path, trigger, executor
):
    model = "custom_provider:fixture/fixture" if executor == "mcode" else "gemini-3-pro"
    main_provider, member_provider = (
        ("mvs_" + "a" * 32, "mvs_" + "b" * 32)
        if executor == "mcode"
        else ("a1b2c3d4-1234-5678-9abc-012345678901", "a1b2c3d4-1234-5678-9abc-012345678902")
    )
    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime, with_work=True)
        fixture = RebuildFixture(tmp_path)
        main_proof = fixture.register(
            launch_key="agy-main-origin",
            session_id="agy-main-old",
            provider_id=main_provider,
            executor=executor,
            model=model,
            allow_metered=False,
            permission="auto",
            provider_home_explicit=True,
        )
        member_proof = fixture.register(
            launch_key="agy-member-origin",
            session_id="agy-member-old",
            provider_id=member_provider,
            executor=executor,
            model=model,
            allow_metered=False,
            permission="auto",
            provider_home_explicit=True,
        )

        def seed(db):
            team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (goal.sid,))
            member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (goal.sid,))
            db.execute(
                "INSERT INTO coordinator_providers VALUES(?,?,?,?,?,?,?,?,?,?)",
                (
                    OWNER,
                    goal.cid,
                    1,
                    executor,
                    model,
                    "agy-main-origin",
                    "agy-main-old",
                    main_provider,
                    encoded(main_proof["sessionBinding"]),
                    1,
                ),
            )
            db.execute(
                "UPDATE swarm_members SET executor=?,model=? WHERE id=?",
                (executor, model, member["id"]),
            )
            bind_prepared_member(db, team, member, member["execution_generation"], member_proof)
            db.execute(
                "UPDATE swarm_work_items SET executor=?,model=? WHERE id=?",
                (executor, model, goal.work["id"]),
            )
            db.execute(
                "UPDATE tasks SET state='queued',intent_json=json_set(intent_json,"
                "'$.executor',?,'$.target.sessionId',?,'$.target.providerLaunchKey',?) "
                "WHERE id=?",
                (executor, "agy-member-old", "agy-member-origin", goal.work["task_id"]),
            )

        await write(goal, seed)

        async def command(sub, *arguments, spec=None):
            if trigger == "missing_fallback":
                if sub == "recovery-status":
                    key = arguments[-1]
                    item = fixture.sessions[key]
                    return {
                        "state": "missing",
                        "sessionId": item["sessionId"],
                        "providerId": item["providerId"],
                        "executor": item["executor"],
                        "configuredModel": item["model"],
                        "allowMetered": item["allowMetered"],
                        "gatewayRouted": False,
                    }
                if sub == "launch" and spec and spec.get("key", "").startswith("native-restore:"):
                    raise DomainError("SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE", 409)
            return await fixture.command(sub, *arguments, spec=spec)

        seen_routes = []

        async def route(item):
            seen_routes.append(item)
            raise AssertionError(f"gateway route_check must never run for {executor}: {item}")

        runtime.preflight.command = command
        runtime.preflight.route_check = route

        receipt = await runtime.preflight.run(OWNER, goal.sid)
        assert receipt["status"] == "ok", receipt
        assert seen_routes == []
        rebuilt_steps = [step for step in receipt["steps"] if step.get("step") == "session_rebuild"]
        assert len(rebuilt_steps) == 2
        repaired = [
            key for key in fixture.sessions if key not in {"agy-main-origin", "agy-member-origin"}
        ]
        assert len(repaired) == 2
        for key in repaired:
            observation = await fixture.command("recovery-status", "--key", key)
            assert observation["executor"] == executor
            assert observation["gatewayRouted"] is False
    finally:
        await runtime.close()


@pytest.mark.parametrize("role", ["main", "member"])
@pytest.mark.parametrize("case", ["closed", "binding", "direct-binding", "unresolved", "budget"])
async def test_turn_l2_rebuild_keeps_original_turn_or_task(store, tmp_path, role, case):
    runtime = Runtime(store, ConversationModel())
    try:
        goal = await create_goal(runtime, with_work=role == "member")
        failure = (
            "SESSION_BINDING_UNAVAILABLE"
            if case in {"binding", "direct-binding"}
            else "SESSION_RECOVERY_EXPLICITLY_CLOSED"
        )
        native = RebuildFixture(tmp_path, initial_error=failure)
        proof = native.register(
            launch_key="prepared-source",
            session_id="old-session",
            provider_id="old-provider",
            executor="codex",
            model="test-model",
            already_closed=case not in {"binding", "direct-binding"},
        )
        submitted = []

        async def command(sub, *args, spec=None):
            if sub == "launch" and spec.get("restoreBinding"):
                raise DomainError(failure, 409)
            if sub == "launch" and spec.get("preparedFrom"):
                if spec["preparedFrom"] == "prepared-source":
                    raise DomainError(
                        failure if case == "direct-binding" else "SESSION_TARGET_NOT_FOUND", 409
                    )
                submitted.append(spec)
                binding = native.sessions[spec["preparedFrom"]]
                return stopped({"session_id": binding["sessionId"], "binding": binding["binding"]})
            return await native.command(sub, *args, spec=spec)

        def seed(db):
            member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=?", (goal.sid,))
            target = "main" if role == "main" else f"member:{member['id']}"
            if role == "main":
                db.execute(
                    "INSERT INTO coordinator_providers VALUES(?,?,?,?,?,?,?,?,?,?)",
                    (
                        OWNER,
                        goal.cid,
                        1,
                        "codex",
                        "test-model",
                        proof["launchKey"],
                        proof["sessionId"],
                        "old-provider",
                        encoded(proof["sessionBinding"]),
                        1,
                    ),
                )
            else:
                team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (goal.sid,))
                db.execute(
                    "UPDATE swarm_members SET model='test-model' WHERE id=?", (member["id"],)
                )
                bind_prepared_member(db, team, member, member["execution_generation"], proof)
                db.execute(
                    "UPDATE swarm_work_items SET model='test-model' WHERE id=?", (goal.work["id"],)
                )
                db.execute(
                    "UPDATE tasks SET state='preparing',intent_json=json_set(intent_json,"
                    "'$.target.kind','session','$.target.sessionId',?,'$.target.providerLaunchKey',?) WHERE id=?",
                    (proof["sessionId"], proof["launchKey"], goal.work["task_id"]),
                )
            if case == "budget":
                for index in range(recovery_attempts.SELF_HEAL_MAX_ATTEMPTS):
                    recovery_attempts.record(
                        db,
                        goal.sid,
                        f"preflight-{index}",
                        recovery_attempts.REBUILD_STARTED_STEP,
                        "ok",
                        stamp=now_ms(),
                        target=target,
                    )
            if case == "unresolved":
                assistant = row(
                    db,
                    "SELECT id,turn_id FROM messages WHERE conversation_id=? AND role='assistant'",
                    (goal.cid,),
                )
                db.execute(
                    "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,"
                    "effect,state,idempotency_key,created_ms,updated_ms) "
                    "VALUES('unsettled-write',?,?,'fixture','{}','write','unknown','unsettled-key',1,1)",
                    (assistant["turn_id"], assistant["id"]),
                )
            return target

        target = await store.call(seed, write=True)
        blocked = {
            "unresolved": "SESSION_RECOVERY_OUTCOME_UNRESOLVED",
            "budget": "SWARM_SELF_HEAL_EXHAUSTED",
        }.get(case)
        if role == "main":
            accepted = await runtime.swarms.send(
                OWNER, goal.sid, {"commandKey": "status", "text": "What's the status?"}
            )
            runtime.main_executions.executor = SimpleNamespace(command=command)
            if blocked:
                turn = await claim(runtime, accepted["turnId"])
                original = await store.call(lambda db: main_binding(db, OWNER, goal.cid))
                with pytest.raises(DomainError, match=blocked):
                    await runtime.main_executions.revive(original, turn)
            else:
                await runtime.start()
                await until(
                    store,
                    lambda db: row(
                        db,
                        "SELECT 1 FROM turns WHERE id=? AND state='completed'",
                        (accepted["turnId"],),
                    ),
                )
                posts = (await runtime.swarms.posts(OWNER, goal.sid))["posts"]
                assert posts[-1]["replyTo"] == posts[-2]["id"]
                assert posts[-1]["text"] == "Actual native answer"
                assert (
                    goal.sid in submitted[0]["prompt"]
                    and "What's the status?" in submitted[0]["prompt"]
                    and submitted[0]["promptFormat"] == "chat"
                )
            current = await store.call(lambda db: main_binding(db, OWNER, goal.cid))
        else:
            task, run = await store.call(
                lambda db: (
                    row(db, "SELECT * FROM tasks WHERE id=?", (goal.work["task_id"],)),
                    row(
                        db,
                        "SELECT * FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
                        (goal.work["task_id"],),
                    ),
                )
            )
            executor = SimpleNamespace(
                command=command,
                db=store,
                project_workspace=None,
                check_reserved_provider=None,
            )
            launch = {
                "executor": "codex",
                "sessionId": proof["sessionId"],
                "preparedFrom": proof["launchKey"],
                "key": run["launch_id"],
                "persistent": True,
                "prompt": "Continue the member's task.",
            }
            if blocked:
                with pytest.raises(DomainError, match=blocked):
                    await CodingExecutor.launch(executor, task, run, launch)
            else:
                await CodingExecutor.launch(executor, task, run, launch)
                assert submitted[0]["key"] == run["launch_id"]
                bound = await store.call(
                    lambda db: row(
                        db,
                        "SELECT t.intent_json,w.execution_generation FROM tasks t "
                        "JOIN swarm_work_items w ON w.task_id=t.id WHERE t.id=?",
                        (task["id"],),
                    )
                )
                destination = json.loads(bound["intent_json"])["target"]
                assert bound["execution_generation"] == 2
                assert destination["sessionId"] == submitted[0]["sessionId"]
                assert destination["providerLaunchKey"] == submitted[0]["preparedFrom"]
            current = await store.call(lambda db: provider_for_work(db, goal.work["id"]))

        started, latest = await store.call(
            lambda db: (
                recovery_attempts.recent_attempt_count(
                    db, goal.sid, target, recovery_attempts.REBUILD_STARTED_STEP, now_ms(), None
                ),
                recovery_attempts.latest(db, goal.sid),
            )
        )
        if blocked:
            assert not submitted and not native.launched_specs
            assert current["generation"] == 1
            if case == "budget":
                assert started == recovery_attempts.SELF_HEAL_MAX_ATTEMPTS
                assert (latest["step"], latest["status"]) == (
                    recovery_attempts.REBUILD_STEP,
                    "blocked",
                )
            else:
                assert started == 0 and latest is None
        else:
            assert len(submitted) == len(native.launched_specs) == 1
            assert current["generation"] == 2 and current["provider_id"] == "rebuilt-provider-1"
            assert submitted[0]["sessionId"] == current["session_id"]
            assert started == 1
            assert (latest["step"], latest["status"]) == (recovery_attempts.REBUILD_STEP, "ok")
            assert any(sub == "close" for sub, _ in native.calls) == (
                case in {"binding", "direct-binding"}
            )
            if role == "main":
                event = await store.call(
                    lambda db: row(
                        db,
                        "SELECT payload_json FROM events WHERE kind='project.main.execution.changed' "
                        "AND conversation_id=? ORDER BY id DESC LIMIT 1",
                        (goal.cid,),
                    )
                )
                assert json.loads(event["payload_json"])["replacedFrom"] == "prepared-source"
    finally:
        await runtime.close()


async def test_exhausted_breaker_reprobes_after_six_hour_cooldown_and_recovers(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.storage.swarm_goal_pulse import (
        EXHAUSTED_REPROBE_COOLDOWN_MS,
        HALF_OPEN_COOLDOWN_MS,
    )

    monkeypatch.delenv("ROAMI_AGENT_VERSION", raising=False)
    fixture = await setup_rebuild_member(recovery, tmp_path, already_closed=True)
    launches = 0
    fail_launches = True

    async def command(sub, *args, spec=None):
        nonlocal launches
        if sub == "recovery-status" and fail_launches:
            raise DomainError("SESSION_BINDING_UNAVAILABLE", 409)
        if sub == "launch":
            launches += 1
            if fail_launches:
                raise DomainError("SESSION_PREPARATION_UNCONFIRMED", 409)
        return await fixture.command(sub, *args, spec=spec)

    recovery.runtime.preflight.command = command
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE")

    for expected in (
        "SESSION_PREPARATION_UNCONFIRMED",
        "SWARM_SELF_HEAL_EXHAUSTED",
        "SWARM_SELF_HEAL_EXHAUSTED",
    ):
        await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
        assert (await ledger(recovery))["stall_reason"] == expected
        clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    assert launches == 2

    fail_launches = False
    clock[0] += EXHAUSTED_REPROBE_COOLDOWN_MS
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    recovered = await ledger(recovery)
    assert recovered["breaker_opened_ms"] is None
    assert recovered["stall_reason"] is None
    assert launches == 3
    receipt = await recovery.runtime.db.call(
        lambda db: row(
            db,
            "SELECT status,json_extract(detail_json,'$.reason') AS reason "
            "FROM swarm_recovery_attempts WHERE swarm_id=? AND step=? ORDER BY id DESC LIMIT 1",
            (recovery.sid, recovery_attempts.EXHAUSTED_REPROBE_STEP),
        )
    )
    assert receipt == {"status": "ok", "reason": "cooldown_elapsed"}


async def test_exhausted_breaker_reprobes_once_after_runtime_version_upgrade_without_thrashing(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.storage.swarm_goal_pulse import HALF_OPEN_COOLDOWN_MS

    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-old")
    fixture = await setup_rebuild_member(recovery, tmp_path, already_closed=True)
    launches = 0
    fail_launches = True

    async def command(sub, *args, spec=None):
        nonlocal launches
        if sub == "recovery-status" and fail_launches:
            raise DomainError("SESSION_BINDING_UNAVAILABLE", 409)
        if sub == "launch":
            launches += 1
            if fail_launches:
                raise DomainError("SESSION_PREPARATION_UNCONFIRMED", 409)
        return await fixture.command(sub, *args, spec=spec)

    recovery.runtime.preflight.command = command
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE")

    for expected in (
        "SESSION_PREPARATION_UNCONFIRMED",
        "SWARM_SELF_HEAL_EXHAUSTED",
        "SWARM_SELF_HEAL_EXHAUSTED",
    ):
        await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
        stalled = await ledger(recovery)
        assert stalled["stall_reason"] == expected
        clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    assert launches == 2
    assert (
        json.loads((await ledger(recovery))["heal_actions_json"])["exhaustedVersion"] == "local-old"
    )

    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-new")
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert launches == 3
    assert (await ledger(recovery))["stall_reason"] == "SWARM_SELF_HEAL_EXHAUSTED"

    # Same runtime version must not thrash on the next 15-minute half-open probe.
    clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert launches == 3
    assert (await ledger(recovery))["stall_reason"] == "SWARM_SELF_HEAL_EXHAUSTED"

    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-fixed")
    fail_launches = False
    clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert launches == 4
    recovered = await ledger(recovery)
    assert recovered["breaker_opened_ms"] is None
    assert recovered["stall_reason"] is None
    reprobes = await recovery.runtime.db.call(
        lambda db: rows(
            db,
            "SELECT json_extract(detail_json,'$.reason') AS reason,"
            "json_extract(detail_json,'$.runtimeVersion') AS version "
            "FROM swarm_recovery_attempts WHERE swarm_id=? AND step=? ORDER BY id",
            (recovery.sid, recovery_attempts.EXHAUSTED_REPROBE_STEP),
        )
    )
    assert reprobes == [
        {"reason": "runtime_version_changed", "version": "local-new"},
        {"reason": "runtime_version_changed", "version": "local-fixed"},
    ]


async def test_pre_upgrade_exhausted_breaker_without_version_reprobes_once_on_new_version(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.storage.swarm_goal_pulse import HALF_OPEN_COOLDOWN_MS

    fixture = await setup_rebuild_member(recovery, tmp_path, already_closed=True)
    recovery.runtime.preflight.command = fixture.command
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE")

    def seed_pre_upgrade_exhausted(db):
        db.execute(
            "UPDATE swarm_goal_pulse SET stall_reason='SWARM_SELF_HEAL_EXHAUSTED',"
            "heal_actions_json=? WHERE id=?",
            (
                encoded(
                    {
                        "fenceToken": "old-fence",
                        "halfOpenProbe": {
                            "atMs": clock[0] - 60_000,
                            "code": "SESSION_BINDING_UNAVAILABLE",
                            "status": "blocked",
                        },
                    }
                ),
                recovery.gid,
            ),
        )

    await write(recovery, seed_pre_upgrade_exhausted)
    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-fixed")

    # An observe-only pulse before half-open cooldown must not swallow the version-change reprobe.
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    observed = await ledger(recovery)
    assert observed["stall_reason"] == "SWARM_SELF_HEAL_EXHAUSTED"
    assert "exhaustedVersion" not in json.loads(observed["heal_actions_json"])

    clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    recovered = await ledger(recovery)
    assert recovered["breaker_opened_ms"] is None
    assert recovered["stall_reason"] is None
    assert len(fixture.launched_specs) == 1


async def test_exhausted_reprobe_never_bypasses_evidence_pending(recovery, tmp_path, monkeypatch):
    from roami_agent.storage.swarm_goal_pulse import (
        EXHAUSTED_REPROBE_COOLDOWN_MS,
        HALF_OPEN_COOLDOWN_MS,
    )

    native = await setup_member(recovery, tmp_path)
    launches = 0

    async def command(sub, *args, spec=None):
        nonlocal launches
        if sub == "launch":
            launches += 1
        return await native.command(sub, *args, spec=spec)

    recovery.runtime.preflight.command = command
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE")

    def seed_exhausted_with_evidence_pending(db):
        db.execute(
            "UPDATE swarm_goal_pulse SET stall_reason='SWARM_SELF_HEAL_EXHAUSTED' WHERE id=?",
            (recovery.gid,),
        )
        turn = row(db, "SELECT id FROM turns WHERE conversation_id=?", (recovery.cid,))["id"]
        message = row(db, "SELECT id FROM messages WHERE turn_id=? AND role='assistant'", (turn,))
        db.execute(
            "INSERT INTO tool_calls(id,turn_id,assistant_message_id,tool_name,arguments_json,"
            "effect,state,idempotency_key,created_ms,updated_ms) "
            "VALUES('unknown-exhausted',?,?,'fixture','{}','write','unknown','exhausted-key',1,1)",
            (turn, message["id"]),
        )

    await write(recovery, seed_exhausted_with_evidence_pending)
    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-new")
    clock[0] += EXHAUSTED_REPROBE_COOLDOWN_MS + HALF_OPEN_COOLDOWN_MS

    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    stalled = await ledger(recovery)
    assert stalled["stall_reason"] == "SWARM_RECOVERY_EVIDENCE_PENDING"
    assert launches == 0
    reprobe = await recovery.runtime.db.call(
        lambda db: row(
            db,
            "SELECT 1 FROM swarm_recovery_attempts WHERE swarm_id=? AND step=?",
            (recovery.sid, recovery_attempts.EXHAUSTED_REPROBE_STEP),
        )
    )
    assert reprobe is None


async def test_exhausted_reprobe_not_consumed_by_pre_launch_close_refusal(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.storage.swarm_goal_pulse import HALF_OPEN_COOLDOWN_MS

    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-old")
    fixture = await setup_rebuild_member(recovery, tmp_path, already_closed=False)
    launches = 0
    refuse_close = True
    fail_launches = True

    async def command(sub, *args, spec=None):
        nonlocal launches
        if sub == "recovery-status" and fail_launches:
            raise DomainError("SESSION_BINDING_UNAVAILABLE", 409)
        if sub == "close" and refuse_close:
            raise DomainError("SESSION_NOT_IDLE", 409)
        if sub == "launch":
            launches += 1
            if fail_launches:
                raise DomainError("SESSION_PREPARATION_UNCONFIRMED", 409)
        return await fixture.command(sub, *args, spec=spec)

    recovery.runtime.preflight.command = command
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE")

    # Exhaust on local-old with close allowed so launches actually fail twice.
    refuse_close = False
    for expected in ("SESSION_PREPARATION_UNCONFIRMED", "SWARM_SELF_HEAL_EXHAUSTED"):
        await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
        assert (await ledger(recovery))["stall_reason"] == expected
        clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    assert launches == 2

    # Upgrade to local-new, but first reprobe hits pre-launch SESSION_NOT_IDLE close refusal.
    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-new")
    fixture.sessions["origin"]["closed"] = False
    refuse_close = True
    fail_launches = False
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert launches == 2
    assert (await ledger(recovery))["stall_reason"] == "SWARM_SELF_HEAL_EXHAUSTED"

    # Once the pane becomes idle, the same version's one-shot reprobe was NOT forfeited and succeeds.
    refuse_close = False
    clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    recovered = await ledger(recovery)
    assert recovered["breaker_opened_ms"] is None
    assert recovered["stall_reason"] is None
    assert launches == 3


async def test_exhausted_version_preserved_across_transient_defer(recovery, tmp_path, monkeypatch):
    from roami_agent.storage.swarm_goal_pulse import HALF_OPEN_COOLDOWN_MS

    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-old")
    fixture = await setup_rebuild_member(recovery, tmp_path, already_closed=True)
    launches = 0
    fail_launches = True
    transient_route_failure = False

    async def command(sub, *args, spec=None):
        nonlocal launches
        if sub == "recovery-status":
            if transient_route_failure:
                raise DomainError("MODEL_GATEWAY_UNAVAILABLE", 409)
            if fail_launches:
                raise DomainError("SESSION_BINDING_UNAVAILABLE", 409)
        if sub == "launch":
            launches += 1
            if fail_launches:
                raise DomainError("SESSION_PREPARATION_UNCONFIRMED", 409)
        return await fixture.command(sub, *args, spec=spec)

    recovery.runtime.preflight.command = command
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE")

    for expected in ("SESSION_PREPARATION_UNCONFIRMED", "SWARM_SELF_HEAL_EXHAUSTED"):
        await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
        assert (await ledger(recovery))["stall_reason"] == expected
        clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    assert launches == 2

    # A transient L1 defer must preserve exhaustedVersion and not trigger a same-version reprobe.
    transient_route_failure = True
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    deferred = await ledger(recovery)
    assert deferred["stall_reason"] == "SWARM_SELF_HEAL_EXHAUSTED"
    assert json.loads(deferred["heal_actions_json"])["exhaustedVersion"] == "local-old"
    assert launches == 2

    # Even after the transient resolves on the same version, anti-thrash stays closed.
    transient_route_failure = False
    clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert launches == 2

    # Upgrading runtime version after the transient defer triggers one reprobe and recovers.
    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-new")
    fail_launches = False
    clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    recovered = await ledger(recovery)
    assert recovered["breaker_opened_ms"] is None
    assert recovered["stall_reason"] is None
    assert launches == 3


async def test_pre_revival_route_outage_blocks_without_closing_launching_or_burning_reprobe(
    recovery, tmp_path, monkeypatch
):
    from roami_agent.storage.swarm_goal_pulse import HALF_OPEN_COOLDOWN_MS

    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-old")
    fixture = await setup_rebuild_member(
        recovery, tmp_path, executor="claude", already_closed=False, allow_metered=True
    )
    closes = 0
    launches = 0
    fail_launches = True
    route_blocked = False

    async def command(sub, *args, spec=None):
        nonlocal closes, launches
        if sub == "close":
            closes += 1
        if sub == "launch":
            launches += 1
            if fail_launches:
                raise DomainError("SESSION_PREPARATION_UNCONFIRMED", 409)
        return await fixture.command(sub, *args, spec=spec)

    async def route(_):
        if route_blocked:
            return ROUTE_OK[:2] + [
                {
                    "layer": "admission",
                    "status": "blocked",
                    "code": "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
                }
            ]
        return ROUTE_OK

    recovery.runtime.preflight.command = command
    recovery.runtime.preflight.route_check = route
    clock = await open_recovery_breaker(recovery, monkeypatch, "SESSION_BINDING_UNAVAILABLE")

    for expected in ("SESSION_PREPARATION_UNCONFIRMED", "SWARM_SELF_HEAL_EXHAUSTED"):
        await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
        assert (await ledger(recovery))["stall_reason"] == expected
        clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    assert launches == 2

    # Upgrade version while upstream route is returning 503 MODEL_ROUTE_NO_AVAILABLE_MEMBER.
    monkeypatch.setenv("ROAMI_AGENT_VERSION", "local-new")
    fixture.sessions["origin"]["closed"] = False
    closes_before = closes
    fail_launches = False
    route_blocked = True
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert closes == closes_before
    assert launches == 2
    state = await ledger(recovery)
    assert state["stall_reason"] == "SWARM_SELF_HEAL_EXHAUSTED"
    assert json.loads(state["heal_actions_json"])["exhaustedVersion"] == "local-old"
    reprobes = await recovery.runtime.db.call(
        lambda db: rows(db, "SELECT id FROM swarm_recovery_attempts WHERE step='exhausted_reprobe'")
    )
    assert reprobes == []

    # Once the route recovers, the local-new reprobe is still intact and succeeds.
    route_blocked = False
    clock[0] += HALF_OPEN_COOLDOWN_MS + 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    recovered = await ledger(recovery)
    assert recovered["breaker_opened_ms"] is None
    assert recovered["stall_reason"] is None
    assert launches == 3


async def test_prepare_rebuild_reconciles_unknown_status_into_typed_gateway_error(tmp_path):
    from roami_agent.providers.native_revival import prepare_rebuild

    fixture = RebuildFixture(tmp_path)
    proof = fixture.register(
        launch_key="origin",
        session_id="session-old",
        provider_id="provider-old",
        executor="claude",
        model="workbuddy",
        already_closed=True,
    )
    binding = {
        "launch_key": "origin",
        "session_id": "session-old",
        "provider_id": "provider-old",
        "executor": "claude",
        "model": "workbuddy",
        "generation": 1,
        "binding_json": json.dumps(proof["sessionBinding"]),
    }
    reconciled_keys = []

    async def command(sub, *args, spec=None):
        if sub == "launch":
            return {"session": "exec-rebuilt", "state": "unknown"}
        if sub == "reconcile-session":
            key = args[-1]
            reconciled_keys.append(key)
            return {
                "session": "exec-rebuilt",
                "state": "failed",
                "result": {
                    "state": "failed",
                    "errorCode": "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
                    "inputStopped": True,
                    "outcomeKnown": True,
                },
            }
        return await fixture.command(sub, *args, spec=spec)

    with pytest.raises(DomainError) as exc:
        await prepare_rebuild(command, binding, fence="fence-1")
    assert exc.value.code == "MODEL_ROUTE_NO_AVAILABLE_MEMBER"
    assert len(reconciled_keys) == 1
    assert reconciled_keys[0].startswith("native-rebuild:")


@pytest.mark.parametrize(
    "historical_result",
    [
        {
            "state": "failed",
            "errorCode": "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
            "inputStopped": True,
            "outcomeKnown": True,
            "finishedMs": 1_000,
        },
        {
            "state": "failed",
            "errorCode": "WORKSPACE_OUTCOME_UNKNOWN",
            "executionStarted": False,
            "finishedMs": 1_000,
        },
    ],
)
async def test_prepare_rebuild_mints_retry_key_after_historical_terminal_failure(
    tmp_path, historical_result
):
    from roami_agent.providers.native_revival import prepare_rebuild

    fixture = RebuildFixture(tmp_path)
    proof = fixture.register(
        launch_key="origin",
        session_id="session-old",
        provider_id="provider-old",
        executor="claude",
        model="workbuddy",
        already_closed=True,
    )
    binding = {
        "launch_key": "origin",
        "session_id": "session-old",
        "provider_id": "provider-old",
        "executor": "claude",
        "model": "workbuddy",
        "generation": 1,
        "binding_json": json.dumps(proof["sessionBinding"]),
    }
    launched_keys = []

    async def command(sub, *args, spec=None):
        if sub == "launch":
            launched_keys.append(spec["key"])
            if len(launched_keys) == 1:
                return {"session": "exec-stale", "state": "failed", "result": historical_result}
        return await fixture.command(sub, *args, spec=spec)

    prepared = await prepare_rebuild(command, binding, fence="fence-1", attempt_id="res-42")
    assert prepared["ready"] is True
    assert len(launched_keys) == 2
    assert launched_keys[0] != launched_keys[1]
    assert launched_keys[1].startswith("native-rebuild:")
    assert fixture.actual_launches == 1


async def test_prepare_rebuild_does_not_double_launch_same_attempt_failure(tmp_path):
    from roami_agent.providers.native_revival import prepare_rebuild

    fixture = RebuildFixture(tmp_path)
    proof = fixture.register(
        launch_key="origin",
        session_id="session-old",
        provider_id="provider-old",
        executor="claude",
        model="workbuddy",
        already_closed=True,
    )
    binding = {
        "launch_key": "origin",
        "session_id": "session-old",
        "provider_id": "provider-old",
        "executor": "claude",
        "model": "workbuddy",
        "generation": 1,
        "binding_json": json.dumps(proof["sessionBinding"]),
    }
    launched_keys = []

    async def command(sub, *args, spec=None):
        if sub == "launch":
            launched_keys.append(spec["key"])
            return {
                "session": "exec-fresh",
                "state": "failed",
                "result": {
                    "state": "failed",
                    "errorCode": "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
                    "inputStopped": True,
                    "outcomeKnown": True,
                    "finishedMs": 9_999_999_999_999,
                },
            }
        return await fixture.command(sub, *args, spec=spec)

    with pytest.raises(DomainError) as exc:
        await prepare_rebuild(command, binding, fence="fence-1", attempt_id="res-43")
    assert exc.value.code == "MODEL_ROUTE_NO_AVAILABLE_MEMBER"
    assert len(launched_keys) == 1
