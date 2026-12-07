"""Restore an existing native provider using its durable launch and stop evidence."""

import asyncio
import hashlib
import json

from roami_agent.protocol.errors import DomainError, public_error_code
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.turn_progress import turn_progress
from roami_agent.replies.background_health import background_outcome
from roami_agent.storage.database import row
from roami_agent.storage.external_action_reconciliation import has_unresolved_actions

MISSING = "SESSION_TARGET_NOT_FOUND"


def assert_revival_safe(db, conversation_id, session_id, *, task_id=None, run_id=None):
    if (
        row(
            db,
            "SELECT 1 FROM tool_calls x JOIN turns t ON t.id=x.turn_id WHERE t.conversation_id=? "
            "AND x.effect='write' AND x.state IN ('planned','running','unknown')",
            (conversation_id,),
        )
        or has_unresolved_actions(db, conversation_id)
        or row(
            db,
            "SELECT 1 FROM session_dispatches WHERE session_id=? AND "
            "(delivery_state IN ('prepared','unknown') OR (delivery_state='delivered' AND final_status IS NULL))",
            (session_id,),
        )
        or row(
            db,
            "SELECT 1 FROM task_attempts WHERE (session_id=? OR task_id=?) AND id IS NOT ? AND "
            "(state IN ('starting','running','stopping','unknown') OR "
            "json_extract(native_content(result_json),'$.outcomeKnown')=0 OR "
            "json_extract(native_content(result_json),'$.inputStopped')=0)",
            (session_id, task_id, run_id),
        )
    ):
        raise DomainError("SESSION_RECOVERY_OUTCOME_UNRESOLVED", 409)


def revival_notice(db, owner, conversation_id, binding, code):
    reference = binding.get("launch_key") or binding["session_id"]
    background_outcome(
        db,
        owner,
        conversation_id,
        "native_session_recovery",
        reference,
        reference,
        code,
        message="团队会话无法自动恢复（{code}）。请检查原会话与执行状态后继续。",
        threshold=1,
        source="native_session_recovery",
    )


async def prepare_revival(command, binding, *, recovery_receipt=None):
    original = json.loads(binding["binding_json"])
    source = binding["launch_key"]
    provider_id = binding["provider_id"]
    if not provider_id or binding["executor"] not in {"claude", "codex"}:
        raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
    origin = await command("status", "--key", source)
    result = origin.get("result") or {}
    if (
        origin.get("session") != binding["session_id"]
        or (origin.get("sessionBinding") or {}).get("providerConversationId") != provider_id
        or result.get("inputStopped") is not True
        or result.get("outcomeKnown") is not True
    ):
        raise DomainError("SESSION_RECOVERY_OUTCOME_UNRESOLVED", 409)
    key = (
        "native-restore:"
        + hashlib.sha256(encoded([source, binding["session_id"], provider_id]).encode()).hexdigest()
    )
    spec = {
        "key": key,
        "title": "恢复团队会话",
        "executor": binding["executor"],
        "sessionId": binding["session_id"],
        "resumeFrom": source,
        "resumeProviderId": provider_id,
        "restoreBinding": True,
        "persistent": True,
        "model": binding["model"],
        "prompt": "Restore this conversation and confirm readiness with READY. Take no actions, "
        "call no tools, and await the next turn.",
        "timeoutSeconds": 60,
    }
    if classifier := origin.get("classifierModel"):
        spec["classifierModel"] = classifier
    progress = turn_progress.get()
    try:
        async with asyncio.timeout(65):
            if progress:
                progress.start_native(key)
            status = await command("launch", "--file", "-", spec=spec)
            adopted = status.get("recoveryAdopted") is True
            key = status.get("recoveryLaunchKey", key)
            recovered_from = status.get("recoverySourceKey", source)
            if (
                not isinstance(key, str)
                or not key
                or not isinstance(recovered_from, str)
                or not recovered_from
                or (not key.startswith("native-restore:") and "recoverySourceKey" not in status)
            ):
                raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
            if progress:
                progress.start_native(key)
            while not status.get("result"):
                await asyncio.sleep(0.5)
                status = await command("status", "--key", key)
    except (TimeoutError, OSError) as exc:
        raise DomainError("SESSION_RECOVERY_UNCONFIRMED", 409) from exc

    result = status["result"]
    if (
        status["state"] != "succeeded"
        or result.get("inputStopped") is not True
        or result.get("outcomeKnown") is not True
    ):
        raise DomainError(
            public_error_code(result.get("errorCode")) or "SESSION_RECOVERY_UNCONFIRMED", 409
        )
    proof = await command("prepared", "--key", key)
    prepared = proof.get("sessionBinding") or {}
    if (
        proof.get("ready") is not True
        or proof.get("launchKey") != key
        or proof.get("recoveredFrom") != recovered_from
        or proof.get("executor") != binding["executor"]
        or proof.get("configuredModel") != binding["model"]
        or not proof.get("sessionId")
        or proof["sessionId"] == binding["session_id"]
        or proof["sessionId"] != status.get("session")
        or prepared.get("id") != proof["sessionId"]
        or not prepared.get("nativeProcessIdentity")
        or original.get("providerConversationId") != provider_id
        or any(
            not original.get(field) or original[field] != prepared.get(field)
            for field in (
                "providerConversationId",
                "hostProof",
                "directory",
                "directoryProof",
                "providerHome",
                "providerHomeProof",
            )
        )
        or prepared.get("providerHomeExplicit") != original.get("providerHomeExplicit")
    ):
        raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
    if progress:
        progress.native_stop = "confirmed"
    if recovery_receipt is not None:
        recovery_receipt.update(
            launchKey=key,
            sourceKey=recovered_from,
            sessionId=proof["sessionId"],
            adopted=adopted,
        )
    return proof
