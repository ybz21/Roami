"""Inject failures at durable write boundaries in isolated SQLite databases."""

import asyncio
import hashlib
from dataclasses import replace

import pytest

from roami_agent.conversation.transcript import Conversations
from roami_agent.dispatch import turn_watchdog
from roami_agent.protocol.errors import DomainError, ToolCancellation
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.turn_progress import TurnProgress
from roami_agent.providers.native_conversation import NativeConversation
from roami_agent.providers.native_revival import assert_revival_safe
from roami_agent.storage import database as database_module
from roami_agent.storage import migrations
from roami_agent.storage.database import Database, row, rows
from roami_agent.storage.external_action_reconciliation import (
    ActionBinding,
    NativeActionStop,
    reconcile_native_action_stop,
    record_disposition,
)
from roami_agent.storage.runtime_retention import RETENTION_MS, collect_runtime_history
from roami_agent.storage.transcript_repository import message
from roami_agent.tools.gateway import ToolGateway

TURN = {
    "id": "turn",
    "owner_id": "alice",
    "conversation_id": "main",
    "branch_id": "branch",
    "revision": 3,
    "lease_epoch": 7,
}
JOB = {"id": "job", "lease_owner": "scheduler", "lease_epoch": 9}
LAUNCH = "native-conversation:turn:" + hashlib.sha256(b"[]").hexdigest()[:24]
BOUND_SESSION = {"id": "native-session", "providerConversationId": "provider"}
NO_RESULT = object()


def seed_turn(db):
    db.execute("INSERT INTO conversations VALUES('main','alice','Team',NULL,1,1,NULL)")
    db.execute("INSERT INTO branches(id,conversation_id,created_ms) VALUES('branch','main',1)")
    db.execute(
        "INSERT INTO turns(id,conversation_id,branch_id,trigger_kind,state,revision,lease_epoch,created_ms) "
        "VALUES('turn','main','branch','user','running',3,7,1)"
    )
    db.execute(
        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms,lease_owner,lease_epoch) "
        "VALUES('job','turn.run','turn','turn','{}','running',1,'scheduler',9)"
    )
    mid = message(db, "main", "branch", "assistant", {}, turn_id="turn")
    db.execute(
        "INSERT INTO prompt_manifests(id,turn_id,attempt_no,provider_key,model_key,"
        "serializer_version,prefix_sha256,memory_epoch,parts_json,created_ms) "
        "VALUES('prompt','turn',1,'fixture','fixture','v1',?,0,?,1)",
        ("a" * 64, encoded({"responseMessageId": mid})),
    )
    return mid


def tool_call(db, mid, ident="call", *, state="running", result=NO_RESULT, epoch=7, legacy=False):
    result_id = (
        None
        if result is NO_RESULT
        else message(
            db,
            "main",
            "branch",
            "tool",
            {"text": encoded(result), "tool_call_id": ident},
            turn_id="turn",
        )
    )
    db.execute(
        "INSERT INTO tool_calls(id,turn_id,assistant_message_id,result_message_id,tool_name,"
        "arguments_json,effect,state,idempotency_key,lease_epoch,created_ms,updated_ms) "
        "VALUES(?,'turn',?,?,'external_write','{}','write',?,?,?,1,1)",
        (ident, mid, result_id, state, "turn:" + ident, epoch),
    )
    if not legacy:
        db.execute(
            "UPDATE tool_calls SET native_launch_key=?,action_revision=3 WHERE id=?",
            (LAUNCH, ident),
        )


def positive_stop(*, started=False):
    return {
        "state": "cancelled",
        "result": {
            "state": "cancelled",
            "inputStopped": True,
            "outcomeKnown": True,
            "executionStarted": started,
            "finishedMs": 10,
        },
    }


async def watchdog(store, monkeypatch, *, observation=None, native_cancel_result=None):
    monkeypatch.setattr(turn_watchdog, "NO_PROGRESS_SECONDS", 0.03)
    monkeypatch.setattr(turn_watchdog, "WALL_CLOCK_SECONDS", 1)
    monkeypatch.setattr(turn_watchdog, "CHECK_SECONDS", 0.005)
    commands = []

    async def command(sub, *args, **kwargs):
        commands.append(sub)
        if sub == "launch":
            assert kwargs["spec"]["key"] == LAUNCH
        answer = native_cancel_result if sub == "cancel" else observation
        return {
            "session": BOUND_SESSION["id"],
            "sessionBinding": BOUND_SESSION,
            **(answer or {"state": "running"}),
        }

    async def run(turn, role, *, completion):
        native = NativeConversation(
            {
                **TURN,
                "session_id": BOUND_SESSION["id"],
                "binding": BOUND_SESSION,
                "executor": "claude",
                "model": "fixture",
                "provider_id": "provider",
                "launch_key": "prepared",
            },
            turn,
            command,
        )
        async for _ in native.stream([], []):
            pytest.fail("fault injection returned a native answer")

    await asyncio.wait_for(turn_watchdog.run_turn(store, TURN, JOB, run, completion=None), 2)
    assert commands.count("cancel") == 1


async def ledger(store):
    return await store.call(
        lambda db: {
            item["tool_call_id"]: item
            for item in rows(db, "SELECT * FROM tool_call_reconciliations")
        }
    )


async def test_watchdog_confirmed_stop_and_launch_preflight_are_never_action_proofs(
    store, monkeypatch
):
    def seed(db):
        mid = seed_turn(db)
        tool_call(db, mid)
        tool_call(db, mid, "other", state="planned")
        tool_call(db, mid, "prior-lease", epoch=6)

    await store.call(seed, write=True)
    await watchdog(store, monkeypatch, native_cancel_result=positive_stop())
    saved = await ledger(store)
    assert {key: item["outcome"] for key, item in saved.items()} == {
        "call": "needs_human",
        "other": "needs_human",
    }
    assert (
        await store.call(lambda db: row(db, "SELECT state FROM tool_calls WHERE id='prior-lease'"))
    )["state"] == "running"
    stop = await store.call(
        lambda db: row(
            db,
            "SELECT id,json_extract(payload_json,'$.nativeStop') AS stop FROM events WHERE kind='turn.watchdog.stop'",
        )
    )
    assert stop["stop"] == "confirmed"
    assert saved["call"]["evidence_key"] == f"turn-watchdog-stop:{stop['id']}"
    assert [
        saved["call"][field]
        for field in (
            "owner_id",
            "native_launch_key",
            "prompt_id",
            "tool_call_id",
            "intent_id",
            "task_revision",
            "manifest_sha256",
        )
    ] == [
        "alice",
        LAUNCH,
        "prompt",
        "call",
        "turn:call",
        3,
        hashlib.sha256(encoded({"tool": "external_write", "arguments": {}}).encode()).hexdigest(),
    ]


@pytest.mark.parametrize(
    ("state", "result", "expected"),
    [
        ("running", NO_RESULT, "needs_human"),
        ("succeeded", {"status": "accepted"}, "needs_human"),
        ("succeeded", {"error": "UPSTREAM_TIMEOUT"}, "needs_human"),
        ("succeeded", {"state": "timed_out"}, "needs_human"),
        ("succeeded", {"structuredContent": {"status": "timeout"}}, "needs_human"),
        ("succeeded", {"error": "INTENT_NOT_FOUND"}, "needs_human"),
        ("succeeded", {"ok": False}, "needs_human"),
        ("succeeded", {"ok": True, "externalId": "receipt-1"}, "confirmed_done"),
    ],
    ids=[
        "missing",
        "accepted",
        "timeout-error",
        "timeout-state",
        "timeout-adapter",
        "adapter-miss",
        "failed",
        "success",
    ],
)
async def test_only_a_bound_successful_tool_result_confirms_completion(
    store, monkeypatch, state, result, expected
):
    await store.call(
        lambda db: tool_call(db, seed_turn(db), state=state, result=result), write=True
    )
    stopped = positive_stop()
    del stopped["result"]["executionStarted"]
    await watchdog(store, monkeypatch, native_cancel_result=stopped)
    saved = (await ledger(store))["call"]
    assert saved["outcome"] == expected
    if expected == "confirmed_done":
        assert saved["evidence_key"] == "tool-result:" + saved["result_message_id"]


async def test_only_exact_action_bound_native_preflight_confirms_non_submission(store, monkeypatch):
    await store.call(lambda db: tool_call(db, seed_turn(db)), write=True)
    await watchdog(store, monkeypatch, native_cancel_result=positive_stop())
    saved = (await ledger(store))["call"]
    binding = ActionBinding(**{field: saved[field] for field in ActionBinding.__dataclass_fields__})

    def observe(db):
        for field, value in {
            "owner_id": "bob",
            "native_launch_key": "other-launch",
            "prompt_id": "other-prompt",
            "tool_call_id": "other-call",
            "intent_id": "other-intent",
            "task_revision": 4,
            "manifest_sha256": "b" * 64,
        }.items():
            assert (
                reconcile_native_action_stop(
                    db, NativeActionStop(replace(binding, **{field: value}), 7, positive_stop())
                )
                is None
            )
        assert (
            reconcile_native_action_stop(db, NativeActionStop(binding, 6, positive_stop())) is None
        )
        for marker in (None, 0, True):
            recorded = reconcile_native_action_stop(
                db, NativeActionStop(binding, 7, positive_stop(started=marker))
            )
            assert recorded["outcome"] == "needs_human"
        return reconcile_native_action_stop(db, NativeActionStop(binding, 7, positive_stop()))

    final = await store.call(observe, write=True)
    assert final["id"] == saved["id"]
    assert final["outcome"] == "confirmed_not_submitted"
    assert final["evidence_key"] == f"native-action-stop:{LAUNCH}:10"
    original = await store.call(lambda db: row(db, "SELECT * FROM tool_calls WHERE id='call'"))
    assert original["state"] == "unknown" and original["result_message_id"] is None


async def test_second_unknown_input_stays_uncertain_and_human_disposition_only_audits(
    store, monkeypatch
):
    await store.call(lambda db: tool_call(db, seed_turn(db)), write=True)
    await watchdog(
        store,
        monkeypatch,
        observation={"state": "unknown", "observationErrorCode": "SESSION_PROMPT_MISMATCH"},
        native_cancel_result=positive_stop(),
    )
    saved = (await ledger(store))["call"]
    assert (saved["outcome"], saved["evidence_key"]) == ("needs_human", "SESSION_PROMPT_MISMATCH")

    def decide(db):
        arguments = {
            "actor": "alice",
            "disposition": "retry",
            "reason": "User authorized disposition",
        }
        with pytest.raises(DomainError, match="ACTION_DISPOSITION_CONFLICT"):
            record_disposition(db, "bob", saved["id"], **arguments)
        audit = record_disposition(db, "alice", saved["id"], **arguments)
        assert record_disposition(db, "alice", saved["id"], **arguments) == audit
        with pytest.raises(DomainError, match="ACTION_DISPOSITION_CONFLICT"):
            record_disposition(db, "alice", saved["id"], **{**arguments, "disposition": "abandon"})
        assert audit["outcome"] == "needs_human" and audit["result_message_id"] is None
        assert audit["disposed_ms"] > 0
        assert audit["disposed_by"] == "alice" and audit["disposition"] == "retry"
        assert audit["disposition_reason"] == arguments["reason"]
        assert db.execute("SELECT COUNT(*) FROM jobs").fetchone()[0] == 1
        assert db.execute("SELECT COUNT(*) FROM swarm_commands").fetchone()[0] == 0
        assert row(db, "SELECT state,result_message_id FROM tool_calls WHERE id='call'") == {
            "state": "unknown",
            "result_message_id": None,
        }

    await store.call(decide, write=True)


@pytest.mark.parametrize("action_preflight", [False, True])
async def test_gateway_cancellation_uses_only_bound_native_preflight(store, action_preflight):
    mid = await store.call(seed_turn, write=True)
    submitted = asyncio.Event()
    dispatches = []

    class Tool:
        name = "external_write"
        effect = "write"
        cancellation_stops_execution = True

    class Tools:
        def validate(self, call, role):
            return Tool(), {}

        async def invoke(self, call, role, binding):
            dispatches.append(call["id"])
            if action_preflight:
                live = await store.call(
                    lambda db: row(
                        db, "SELECT id FROM tool_calls WHERE idempotency_key='turn:call'"
                    )
                )
                proof = NativeActionStop(
                    ActionBinding(
                        "alice",
                        LAUNCH,
                        "prompt",
                        live["id"],
                        "turn:call",
                        3,
                        hashlib.sha256(
                            encoded({"tool": "external_write", "arguments": {}}).encode()
                        ).hexdigest(),
                    ),
                    7,
                    positive_stop(),
                )
                raise ToolCancellation(input_stopped=True, native_action_stop=proof)
            submitted.set()
            await asyncio.Future()

    gateway = ToolGateway(store, Tools(), asyncio.Event())
    wire = {"id": "call", "function": {"name": "external_write", "arguments": "{}"}}
    binding = {"owner": "alice", "nativeLaunchKey": LAUNCH}
    operation = asyncio.create_task(gateway.invoke(TURN, mid, wire, "main", binding))
    if not action_preflight:
        await asyncio.wait_for(submitted.wait(), 1)
        operation.cancel()
    with pytest.raises(asyncio.CancelledError):
        await operation
    [saved] = (await ledger(store)).values()
    assert saved["native_launch_key"] == LAUNCH
    assert saved["outcome"] == ("confirmed_not_submitted" if action_preflight else "needs_human")
    assert saved["result_message_id"] is None
    if not action_preflight:
        with pytest.raises(DomainError, match="SESSION_RECOVERY_OUTCOME_UNRESOLVED"):
            await store.call(lambda db: assert_revival_safe(db, "main", "native-session"))
    await Conversations(store).recover()
    assert list((await ledger(store)).values()) == [saved]
    assert dispatches == ["call"]


async def test_retention_keeps_pending_and_receipt_or_idempotency_references(store):
    def seed(db):
        mid = seed_turn(db)
        tool_call(db, mid, "pending")
        for ident in ("live-call", "receipt", "key", "result", "unreferenced"):
            tool_call(db, mid, ident, state="succeeded", result={"ok": True})
        turn_watchdog._record_stop(db, TURN, TurnProgress(), True)
        saved = {
            item["tool_call_id"]: item
            for item in rows(db, "SELECT * FROM tool_call_reconciliations")
        }
        for ident in ("pending", "receipt", "key", "result", "unreferenced"):
            db.execute("DELETE FROM tool_calls WHERE id=?", (ident,))
            if ident not in {"pending", "result"}:
                db.execute("DELETE FROM messages WHERE id=?", (saved[ident]["result_message_id"],))
        db.execute(
            "INSERT INTO swarm_commands(owner_id,command_key,digest,receipt_json) VALUES('alice','command','hash',?)",
            (encoded({"action": {"reconciliationId": saved["receipt"]["id"]}}),),
        )
        db.execute(
            "INSERT INTO swarm_commands(owner_id,command_key,digest,receipt_json) VALUES('alice','turn:key','hash','{}')"
        )
        db.execute("UPDATE tool_call_reconciliations SET decided_ms=1")
        return saved["unreferenced"]["id"]

    archived = await store.call(seed, write=True)
    assert await collect_runtime_history(store, stamp=RETENTION_MS + 2) == 1
    assert set(await ledger(store)) == {"pending", "live-call", "receipt", "key", "result"}
    assert await store.call(lambda db: row(db, "SELECT source,source_id FROM runtime_history")) == {
        "source": "tool_call_reconciliations",
        "source_id": archived,
    }


async def test_unavailable_archived_payload_keeps_the_action_unresolved(store):
    class MissingPayload:
        def resolve(self, content):
            if content == '{"_nativePayload":{}}':
                raise DomainError("NATIVE_PAYLOAD_UNAVAILABLE", 503)
            return content

    def seed(db):
        tool_call(db, seed_turn(db), state="succeeded", result={"ok": True})
        db.execute(
            "UPDATE messages SET content_json=? WHERE id=(SELECT result_message_id FROM tool_calls)",
            ('{"_nativePayload":{}}',),
        )
        db.native_payloads = MissingPayload()
        turn_watchdog._record_stop(db, TURN, TurnProgress(), True)

    await store.call(seed, write=True)
    assert (await ledger(store))["call"]["outcome"] == "needs_human"


async def test_v44_upgrade_preserves_and_reconciles_legacy_inflight_write(tmp_path, monkeypatch):
    path = tmp_path / "runtime.db"
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", 44)
        old.setattr(database_module, "SCHEMA_VERSION", 44)
        before = Database(path, tmp_path, managed=False)
        await before.open()
        try:
            assert (
                await before.call(
                    lambda db: db.execute("SELECT MAX(version) FROM schema_meta").fetchone()[0]
                )
                == 44
            )
            assert not await before.call(
                lambda db: db.execute("PRAGMA table_info(tool_call_reconciliations)").fetchall()
            )
            await before.call(
                lambda db: tool_call(db, seed_turn(db), legacy=True, epoch=0), write=True
            )
            await before.call(
                lambda db: db.execute(
                    "INSERT INTO runtime_history VALUES('jobs','legacy-job',1,'{}')"
                ),
                write=True,
            )
        finally:
            await before.close()
    after = Database(path, tmp_path, managed=False)
    await after.open()
    try:
        await Conversations(after).recover()
        [saved] = (await ledger(after)).values()
        assert (saved["outcome"], saved["prompt_id"], saved["lease_epoch"]) == (
            "needs_human",
            "prompt",
            7,
        )
        assert saved["native_launch_key"] is None
        assert await after.call(lambda db: row(db, "SELECT source_id FROM runtime_history")) == {
            "source_id": "legacy-job",
        }
        assert (
            await after.call(
                lambda db: db.execute("SELECT MAX(version) FROM schema_meta").fetchone()[0]
            )
            == migrations.SCHEMA_VERSION
        )
        assert await after.call(
            lambda db: row(db, "SELECT version FROM schema_meta WHERE version=45")
        ) == {"version": 45}
        assert await after.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall()) == []
    finally:
        await after.close()
