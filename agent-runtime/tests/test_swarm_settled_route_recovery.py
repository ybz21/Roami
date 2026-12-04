import copy
import json
import shlex
from types import SimpleNamespace

import pytest
from test_native_main import stopped
from test_swarm_coordination import claim, queue
from test_swarm_coordination import coordination as coordination_fixture
from test_swarm_coordination import delegated_team as delegated_team_fixture
from test_swarm_provider_generations import prepared
from test_swarm_result_observations import build, observations, report

from roami_agent.coordinator.main_model_selection import pending_model_selection
from roami_agent.executors.targets import TargetDirectory
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.storage.database import event, row
from roami_agent.storage.swarm_coordination import admitted_batch

coordination = coordination_fixture
delegated_team = delegated_team_fixture


async def query_job(runtime, batch):
    return await runtime.db.call(
        lambda db: row(
            db, "SELECT * FROM jobs WHERE kind='turn.run' AND aggregate_id=?", (batch["turnId"],)
        )
    )


@pytest.fixture
async def failed_route(coordination, monkeypatch):
    runtime, _, team, _, _, actor = coordination
    proof = prepared("prepared-original", session="original-main-session")
    proof["sessionBinding"].update(providerHome="/profile", providerHomeProof="profile-proof")
    binding = {"session_id": proof["sessionId"], "binding": proof["sessionBinding"]}
    launches = []

    async def command(sub, *args, spec=None):
        if sub == "prepared":
            assert args == ("--key", proof["launchKey"])
            return copy.deepcopy(proof)
        assert sub == "launch"
        launches.append(spec)
        if len(launches) > 1:
            return stopped(binding)
        proof["routeRefusal"] = {
            "launchKey": spec["key"],
            "code": "CLAUDE_COMPACTION_FAILED",
            "stopEvidenceSha256": "a" * 64,
            "finishedMs": now_ms(),
        }
        # The old runtime saw a terminal native failure but returned a generic host error.
        return stopped(binding, state="failed")

    async def workspace(self, project_id):
        assert project_id == "project-a"
        return {"directory": proof["sessionBinding"]["directory"]}

    async def control(action):
        state = await runtime.swarms.snapshot("alice", team["id"], include_memory=False)
        await runtime.swarms.control(
            "alice",
            team["id"],
            {"action": action, "commandKey": action, "expectedRevision": state["revision"]},
        )

    monkeypatch.setattr(TargetDirectory, "project_workspace", workspace)
    runtime.main_executions.executor = SimpleNamespace(command=command)
    await control("pause")
    await runtime.main_executions.configure(
        "alice",
        team["mainConversationId"],
        {
            "projectId": "project-a",
            "commandKey": "prepared-original",
            "expectedGeneration": 0,
            "executor": "claude",
            "model": "free",
            "preparedLaunchKey": proof["launchKey"],
        },
    )
    await control("resume")
    await report(runtime, actor)
    batch = await queue(runtime, team)
    await runtime.scheduler._job(await query_job(runtime, batch))
    assert (await query_job(runtime, batch))["state"] == "failed"
    before = await observations(runtime)
    assert len(before) == 1
    return runtime, team, batch, proof, launches, before


async def test_restart_requeues_legacy_refusal_and_keeps_original_receipt(
    failed_route, monkeypatch
):
    runtime, team, batch, proof, launches, before = failed_route
    await runtime.main_executions.recover_settled_route_waits()
    job = await query_job(runtime, batch)
    assert job["state"] == "queued"
    assert json.loads(job["payload_json"]) == {
        "coordinationBatchId": batch["batchId"],
        "nativeRouteRetry": 1,
    }
    assert len(launches) == 1 and await observations(runtime) == before
    await runtime.main_executions.recover_settled_route_waits()
    assert await query_job(runtime, batch) == job
    monkeypatch.setattr("roami_agent.conversation.mailbox.now_ms", lambda: job["available_ms"])
    turn = await claim(runtime, batch)
    original = await runtime.db.call(lambda db: admitted_batch(db, "alice", turn["id"]))
    assert original["results"][0]["executionReceipt"]["receiptId"] == before[0]["receipt_id"]
    assert await runtime.run_turn(turn, "main") == "Actual native answer"
    assert launches[-1]["sessionId"] == launches[0]["sessionId"] == proof["sessionId"]
    assert launches[-1]["key"].endswith(":retry-1")
    status = next(
        shlex.split(line)
        for line in launches[-1]["prompt"].splitlines()
        if "--call current-team-status" in line
    )
    assert status[:5] == [runtime.settings.cli_bin, "agent", "capability", "call", "swarm_status"]
    assert json.loads(status[-1]) == {"swarmId": team["id"]}
    assert (await runtime.swarms.snapshot("alice", team["id"], include_memory=False))[
        "mainState"
    ] == "completed"


@pytest.mark.parametrize("case", ["applied", "rejected", "changed_deadline", "paused"])
async def test_confirmed_main_model_change_only_expedites_current_route_retry(
    failed_route, monkeypatch, case
):
    runtime, team, batch, proof, launches, before = failed_route
    cid = team["mainConversationId"]
    await runtime.main_executions.recover_settled_route_waits()
    retry = await query_job(runtime, batch)
    switch = {
        "commandKey": "change-while-waiting",
        "projectId": "project-a",
        "expectedGeneration": 1,
        "expectedModel": "free",
        "model": "alternate",
    }
    current_time = now_ms()
    assert retry["available_ms"] > current_time
    monkeypatch.setattr("roami_agent.coordinator.main_model_selection.now_ms", lambda: current_time)

    async def command(sub, *args, spec=None):
        if sub == "select-model":
            if case == "rejected":
                raise DomainError("SESSION_MODEL_PICKER_NOT_OPENED", 409)
            return {
                **spec,
                "sessionId": proof["sessionId"],
                "providerConversationId": proof["sessionBinding"]["providerConversationId"],
                "proof": {"sourceSha256": "a" * 64},
            }
        if sub == "prepared":
            return {**copy.deepcopy(proof), "configuredModel": "alternate"}
        assert sub == "launch"
        launches.append(spec)
        return stopped({"session_id": proof["sessionId"], "binding": proof["sessionBinding"]})

    if case == "changed_deadline":
        await runtime.db.call(
            lambda db: db.execute(
                "UPDATE jobs SET available_ms=available_ms+1000 WHERE id=?", (retry["id"],)
            ),
            write=True,
        )
    if case == "paused":
        state = await runtime.swarms.snapshot("alice", team["id"], include_memory=False)
        await runtime.swarms.control(
            "alice",
            team["id"],
            {
                "action": "pause",
                "commandKey": "pause-before-model",
                "expectedRevision": state["revision"],
            },
        )
    retry = await query_job(runtime, batch)
    runtime.main_executions.executor = SimpleNamespace(command=command)
    assert (await runtime.main_model_selections.request("alice", cid, switch))["state"] == "pending"
    operation = await runtime.db.call(lambda db: pending_model_selection(db, cid))
    await runtime.main_model_selections.advance(operation)
    receipt = await runtime.main_model_selections.request("alice", cid, switch)
    after = await query_job(runtime, batch)
    assert receipt["state"] == ("rejected" if case == "rejected" else "applied")
    if case != "applied":
        assert after == retry
        return
    assert after == {**retry, "available_ms": current_time}
    same_turn = await claim(runtime, batch)
    assert same_turn["id"] == batch["turnId"] and same_turn["native_route_retry"] == 1
    retained = await runtime.db.call(lambda db: admitted_batch(db, "alice", same_turn["id"]))
    assert retained["results"][0]["executionReceipt"]["receiptId"] == before[0]["receipt_id"]
    assert await runtime.run_turn(same_turn, "main") == "Actual native answer"
    assert len(launches) == 2 and launches[-1]["key"].endswith(":retry-1")
    assert launches[-1]["sessionId"] == launches[0]["sessionId"] == proof["sessionId"]


@pytest.fixture
async def interrupted_retry(failed_route, monkeypatch):
    runtime, team, batch, proof, launches, previous = failed_route
    await runtime.main_executions.recover_settled_route_waits()
    job = await query_job(runtime, batch)
    monkeypatch.setattr("roami_agent.conversation.mailbox.now_ms", lambda: job["available_ms"])
    turn = await claim(runtime, batch)
    assert turn["native_route_retry"] == 1
    native = (await runtime.main_executions.loop_for(runtime.loop, turn)).model
    plan, _ = await build(runtime, turn)
    await runtime.manifests.record(
        turn,
        2,
        native.model,
        "wire-retry-1",
        {**plan, "providerKey": native.provider_key, "modelSettingsHash": native.settings_hash},
        [],
        "main",
    )
    await runtime.journal.start(turn)
    started = now_ms()
    await runtime.manifests.timing(turn, 2, {"state": "running", "modelStartedMs": started})
    proof["routeRefusal"] = {
        **proof["routeRefusal"],
        "launchKey": launches[0]["key"] + ":retry-1",
        "stopEvidenceSha256": "b" * 64,
        "finishedMs": now_ms(),
    }
    await runtime.conversations.recover()
    interrupted = await runtime.db.call(
        lambda db: row(db, "SELECT * FROM turns WHERE id=?", (turn["id"],))
    )
    assert interrupted["state"] == "interrupted"
    assert (await query_job(runtime, batch))["state"] == "failed"
    assert {item["receipt_id"] for item in (await observations(runtime))} == {
        previous[0]["receipt_id"]
    }
    return runtime, team, batch, proof, launches, interrupted


async def test_runtime_restart_recovers_same_batch_from_latest_native_retry(
    interrupted_retry, monkeypatch
):
    runtime, team, batch, proof, launches, interrupted = interrupted_retry
    before = await observations(runtime)
    await runtime.main_executions.recover_settled_route_waits()
    job = await query_job(runtime, batch)
    assert job["state"] == "queued" and job["attempts"] == 2
    assert json.loads(job["payload_json"]) == {
        "coordinationBatchId": batch["batchId"],
        "nativeRouteRetry": 2,
    }
    await runtime.main_executions.recover_settled_route_waits()
    assert await query_job(runtime, batch) == job
    assert before == await observations(runtime)
    monkeypatch.setattr("roami_agent.conversation.mailbox.now_ms", lambda: job["available_ms"])
    turn = await claim(runtime, batch)
    assert turn["id"] == interrupted["id"] and turn["lease_epoch"] == interrupted["lease_epoch"] + 1
    assert turn["conversation_id"] == team["mainConversationId"]
    assert await runtime.run_turn(turn, "main") == "Actual native answer"
    assert launches[-1]["key"].endswith(":retry-2")
    assert launches[-1]["sessionId"] == launches[0]["sessionId"] == proof["sessionId"]


@pytest.mark.parametrize("change", [None, "stale_generation", "other_digest", "unknown"])
async def test_provider_recovery_preserves_current_wait_and_result(
    interrupted_retry, monkeypatch, change
):
    runtime, team, batch, original, launches, interrupted = interrupted_retry
    before = await observations(runtime)
    await runtime.main_executions.recover_settled_route_waits()
    retained = await query_job(runtime, batch)
    assert retained["state"] == "queued" and retained["attempts"] == 2
    receipt = original["routeRefusal"]
    source = receipt["launchKey"]
    if change == "stale_generation":
        source = source.removesuffix(":retry-1")
    restored = prepared("same-provider-recovery", session="new-main-session", model="alternate")
    restored["sessionBinding"].update(
        providerConversationId=original["sessionBinding"]["providerConversationId"],
        providerHome=original["sessionBinding"]["providerHome"],
        providerHomeProof=original["sessionBinding"]["providerHomeProof"],
    )
    restored["recoveredFrom"] = source

    async def command(sub, *args, spec=None):
        if sub == "prepared":
            assert args == ("--key", restored["launchKey"])
            return copy.deepcopy(restored)
        if sub == "status":
            assert args == ("--key", source)
            answer = stopped(
                {"session_id": original["sessionId"], "binding": original["sessionBinding"]},
                state="failed",
                known=change != "unknown",
            )
            answer["result"].update(
                errorCode=receipt["code"],
                finishedMs=receipt["finishedMs"],
                stopEvidenceSha256="c" * 64
                if change == "other_digest"
                else receipt["stopEvidenceSha256"],
            )
            return {"state": "failed", **answer}
        assert sub == "launch"
        launches.append(spec)
        return stopped({"session_id": restored["sessionId"], "binding": restored["sessionBinding"]})

    runtime.main_executions.executor = SimpleNamespace(command=command)
    cid = team["mainConversationId"]
    request = {
        "projectId": "project-a",
        "commandKey": "adopt-new-provider-with-current-wait",
        "expectedGeneration": 1,
        "executor": "claude",
        "model": restored["configuredModel"],
        "preparedLaunchKey": restored["launchKey"],
        "recoverProviderFromLaunchKey": source,
    }
    current_time = now_ms()
    monkeypatch.setattr("roami_agent.coordinator.main_model_selection.now_ms", lambda: current_time)
    if change:
        with pytest.raises(DomainError, match="PROJECT_MAIN_PROVIDER_RECOVERY_UNCONFIRMED"):
            await runtime.main_executions.configure("alice", cid, request)
        assert await query_job(runtime, batch) == retained
        assert len(launches) == 1
        return

    response = await runtime.main_executions.configure("alice", cid, request)
    assert response["generation"] == 2 and response["sessionId"] == restored["sessionId"]
    assert await runtime.main_executions.configure("alice", cid, request) == response
    assert await query_job(runtime, batch) == {**retained, "available_ms": current_time}
    monkeypatch.setattr("roami_agent.conversation.mailbox.now_ms", lambda: current_time)
    turn = await claim(runtime, batch)
    assert turn["id"] == interrupted["id"] and turn["native_route_retry"] == 2
    admitted = await runtime.db.call(lambda db: admitted_batch(db, "alice", turn["id"]))
    assert admitted["results"][0]["executionReceipt"]["receiptId"] == before[0]["receipt_id"]
    assert await runtime.run_turn(turn, "main") == "Actual native answer"
    assert launches[-1]["sessionId"] == restored["sessionId"]
    assert launches[-1]["key"].endswith(":retry-2")


@pytest.mark.parametrize(
    "change", ["old_key", "future_key", "late_stop", "newer_turn", "stop", "other_interruption"]
)
async def test_restart_does_not_recover_without_current_proof(interrupted_retry, change):
    runtime, team, batch, proof, _, interrupted = interrupted_retry
    refusal = proof["routeRefusal"]
    if change == "old_key":
        refusal["launchKey"] = refusal["launchKey"].removesuffix(":retry-1")
    if change == "future_key":
        refusal["launchKey"] = refusal["launchKey"].replace(":retry-1", ":retry-2")
    if change == "late_stop":
        refusal["finishedMs"] = interrupted["finished_ms"] + 1
    if change == "newer_turn":
        await runtime.conversations.accept(
            "alice", team["mainConversationId"], "new", "Use this first"
        )
    if change == "stop":
        await runtime.db.call(
            lambda db: db.execute(
                "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                "VALUES('stop','control.stop','stop','stop',?,'done',0)",
                (json.dumps({"turnId": batch["turnId"]}),),
            ),
            write=True,
        )
    if change == "other_interruption":
        await runtime.db.call(
            lambda db: event(
                db,
                interrupted["conversation_id"],
                "turn.interrupted",
                {"turnId": interrupted["id"], "error": "TURN_INTERRUPTED"},
                turn_id=interrupted["id"],
            ),
            write=True,
        )
    await runtime.main_executions.recover_settled_route_waits()
    assert (await query_job(runtime, batch))["state"] == "failed"


@pytest.mark.parametrize(
    "change", ["foreign_turn", "wrong_provider", "untyped", "newer_turn", "stop"]
)
async def test_stale_or_unproven_legacy_refusal_stays_terminal(failed_route, change):
    runtime, team, batch, proof, launches, _ = failed_route
    if change == "foreign_turn":
        proof["routeRefusal"]["launchKey"] = "project-main:" + "0" * 32 + ":" + "1" * 24
    if change == "wrong_provider":
        proof["sessionBinding"]["providerConversationId"] = "foreign"
    if change == "untyped":
        proof["routeRefusal"]["code"] = "PROJECT_MAIN_EXECUTION_FAILED"
    if change == "newer_turn":
        await runtime.conversations.accept(
            "alice", team["mainConversationId"], "new", "New request"
        )
    if change == "stop":
        await runtime.db.call(
            lambda db: db.execute(
                "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                "VALUES('stop','control.stop','stop','stop',?,'done',0)",
                (json.dumps({"turnId": batch["turnId"]}),),
            ),
            write=True,
        )
    await runtime.main_executions.recover_settled_route_waits()
    assert (await query_job(runtime, batch))["state"] == "failed"
    assert len(launches) == 1
