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


class RebuildFixture:
    def __init__(self, directory, *, initial_error="SESSION_BINDING_UNAVAILABLE"):
        self.directory = str(directory)
        self.initial_error = initial_error
        self.calls = []
        self.launched_specs = []
        self.counter = 0
        self.sessions = {}
        self.broken_keys = set()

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
        permission="auto",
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
            }
        if sub == "status":
            key = arguments[-1]
            item = self.sessions[key]
            return {
                "state": "closed" if item["closed"] else "succeeded",
                "session": item["sessionId"],
                "sessionBinding": item["binding"],
                "workspace": item["workspace"],
                "configuredModel": item["model"],
                **({"classifierModel": item["classifierModel"]} if item["classifierModel"] else {}),
                "allowMetered": item["allowMetered"],
                "permission": item["permission"],
                "sessionClosed": item["closed"],
                "result": {"state": "succeeded", "inputStopped": True, "outcomeKnown": True},
            }
        if sub == "close":
            key = arguments[-1]
            item = self.sessions[key]
            item["closed"] = True
            return {"state": "closed", "session": item["sessionId"], "sessionClosed": True}
        if sub == "launch":
            assert spec is not None and spec.get("persistent") is True
            self.launched_specs.append(spec)
            self.counter += 1
            sid = f"rebuilt-session-{self.counter}"
            pid = f"rebuilt-provider-{self.counter}"
            self.register(
                launch_key=spec["key"],
                session_id=sid,
                provider_id=pid,
                executor=spec["executor"],
                model=spec["model"],
                classifier_model=spec.get("classifierModel"),
                allow_metered=bool(spec.get("allowMetered")),
                permission=spec.get("permission", "auto"),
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
            return {
                "ready": True,
                "launchKey": key,
                "sessionId": item["sessionId"],
                "executor": item["executor"],
                "configuredModel": item["model"],
                **({"classifierModel": item["classifierModel"]} if item["classifierModel"] else {}),
                "sessionBinding": item["binding"],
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

    # A scheduled wake encountering an L1 transient error backs off without opening the goal breaker.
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

    # Once transient failures clear, state returns to healthy and transient counters reset.
    index = len(codes)
    stamp = (len(codes) + 2) * 900
    monkeypatch.setattr(goal_reconciler, "now_ms", lambda stamp=stamp: stamp)
    await recovery.runtime.goal_reconciler.run(await due(recovery, stamp))
    recovered = await ledger(recovery)
    assert recovered["state"] == "healthy"
    assert recovered["breaker_opened_ms"] is None
    assert recovered["breaker_attempts"] == 0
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
            permission="auto",
        )
        member_proof = fixture.register(
            launch_key="member-origin",
            session_id="member-old",
            provider_id="member-provider-old",
            executor="codex",
            model="codex-worker",
            allow_metered=False,
            permission="auto",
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
        assert main_spec["directory"] == str(tmp_path)
        assert main_spec["executor"] == "claude" and main_spec["model"] == "claude-main"
        assert main_spec["classifierModel"] == "claude-classifier"
        assert main_spec["allowMetered"] is True and main_spec["permission"] == "auto"
        assert member_spec["directory"] == str(tmp_path)
        assert member_spec["executor"] == "codex" and member_spec["model"] == "codex-worker"
        assert member_spec["permission"] == "auto" and "allowMetered" not in member_spec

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


async def test_l2_rebuild_bounded_to_two_per_15m_window_then_escalates_to_l3(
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

    # Rebuild #1 at t=0
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert (await ledger(recovery))["breaker_opened_ms"] is None
    assert len(fixture.launched_specs) == 1
    first_key = fixture.launched_specs[0]["key"]

    # Mark rebuilt session broken again -> Rebuild #2 at t+5m
    fixture.broken_keys.add(first_key)
    clock[0] += 5 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    assert (await ledger(recovery))["breaker_opened_ms"] is None
    assert len(fixture.launched_specs) == 2
    second_key = fixture.launched_specs[1]["key"]

    # Mark rebuilt session broken a 3rd time within 15m -> exceeds cap (2), escalates to L3!
    fixture.broken_keys.add(second_key)
    clock[0] += 5 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    stalled = await ledger(recovery)
    assert stalled["state"] == "stalled"
    assert stalled["breaker_opened_ms"] == clock[0]
    assert stalled["stall_reason"] == "SWARM_SELF_HEAL_EXHAUSTED"
    assert len(fixture.launched_specs) == 2

    # Advance past 15m half-open cooldown (and past rebuild sliding window) -> auto-heals!
    clock[0] += 16 * 60_000
    await recovery.runtime.goal_reconciler.run(await due(recovery, clock[0]))
    recovered = await ledger(recovery)
    assert recovered["state"] == "healthy"
    assert recovered["breaker_opened_ms"] is None
    assert len(fixture.launched_specs) == 3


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

    # Even if breaker is open with EVIDENCE_PENDING and cooldown has long elapsed, half-open probe is forbidden.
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

        # Open breaker via L3 admission limit.
        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        opened = await ledger(goal)
        assert opened["state"] == "stalled"
        assert opened["breaker_opened_ms"] == clock[0]
        assert route_calls == 1

        # Queue a real handoff to prove half-open probe does NOT directly dispatch external actions.
        await post(goal)

        # Within cooldown (+5m): observe only, no probe.
        clock[0] += 5 * 60_000
        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        assert route_calls == 1
        assert (await ledger(goal))["breaker_opened_ms"] == 1_060_000

        # At +15m cooldown while gateway is still blocked: probe runs once, fails, resets probe cooldown.
        clock[0] += 10 * 60_000
        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        assert route_calls == 2
        assert (await ledger(goal))["breaker_opened_ms"] == 1_060_000

        # +5m after failed probe: still cooling down, no probe.
        clock[0] += 5 * 60_000
        await runtime.goal_reconciler.run(await due(goal, clock[0]))
        assert route_calls == 2

        # +15m after failed probe, gateway healthy: half-open probe recovers breaker without dispatching!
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

        # Next normal pulse resumes real dispatch cleanly!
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


async def test_gateway_preflight_classifies_timeout_503_and_429_as_l1_retryable(
    tmp_path, monkeypatch
):
    from roami_agent.dispatch.preflight_gate import RETRYABLE, classify_fault
    from roami_agent.providers.gateway_preflight import check_route, configured_route
    from roami_agent.server.configuration import Settings

    socket = str(tmp_path / "gw.sock")
    monkeypatch.setenv("ROAMI_MODEL_GATEWAY_SOCKET", socket)
    settings = Settings(endpoint="https://fixture.invalid/v1", model="fixture")
    route = configured_route(settings, "main")

    async def serve(status_line, delay=0.0):
        async def handle(reader, writer):
            try:
                await reader.readuntil(b"\r\n\r\n")
                if delay:
                    await asyncio.sleep(delay)
                writer.write(
                    f"HTTP/1.1 {status_line}\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{{}}".encode()
                )
                await writer.drain()
            finally:
                writer.close()
                await writer.wait_closed()

        return await asyncio.start_unix_server(handle, path=socket)

    for status_line, expected_code in (
        ("429 Too Many Requests", "MODEL_GATEWAY_RATE_LIMITED"),
        ("503 Service Unavailable", "MODEL_GATEWAY_UNAVAILABLE"),
    ):
        server = await serve(status_line)
        try:
            with pytest.raises(DomainError) as exc:
                await check_route(settings, route)
            assert exc.value.code == expected_code
            assert expected_code in RETRYABLE and classify_fault(expected_code) == "L1"
        finally:
            server.close()
            await server.wait_closed()
            if (tmp_path / "gw.sock").exists():
                (tmp_path / "gw.sock").unlink()
