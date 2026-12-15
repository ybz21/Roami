"""Restore an existing native provider using its durable launch and stop evidence."""

import asyncio
import hashlib
import json
from pathlib import Path

from roami_agent.protocol.errors import DomainError, public_error_code
from roami_agent.protocol.executor_kind import is_cli_executor
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.turn_progress import turn_progress
from roami_agent.replies.background_health import background_outcome
from roami_agent.storage.database import row
from roami_agent.storage.external_action_reconciliation import has_unresolved_actions

MISSING = "SESSION_TARGET_NOT_FOUND"
TURN_BINDING_REJECTIONS = frozenset(
    {MISSING, "SESSION_BINDING_UNAVAILABLE", "SESSION_RECOVERY_EXPLICITLY_CLOSED"}
)
RESTORE_SESSION_TITLE = "swarm.session.restore"
REBUILD_SESSION_TITLE = "swarm.session.rebuild"
READINESS_TIMEOUT_SECONDS = 120
RECOVERY_TIMEOUT_SECONDS = 130
REBUILDABLE_BINDING_CODES = frozenset(
    {
        MISSING,
        "SESSION_BINDING_UNAVAILABLE",
        "SESSION_RECOVERY_STOP_UNCONFIRMED",
        "SESSION_RECOVERY_EXPLICITLY_CLOSED",
        "SESSION_RECOVERY_WORKSPACE_CHANGED",
        "SESSION_RECOVERY_HOOKS_UNAVAILABLE",
        "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE",
        "SESSION_DIRECTORY_CHANGED",
    }
)


class RebuildCloseRefused(DomainError):
    """The original session refused to close before any replacement could launch."""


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


def _is_historical_terminal_failure(result, started_ms):
    if not isinstance(result, dict):
        return False
    if result.get("state") not in {"failed", "cancelled"}:
        return False
    settled = result.get("executionStarted") is False or (
        result.get("inputStopped") is True and result.get("outcomeKnown") is True
    )
    finished_ms = result.get("finishedMs")
    return settled and isinstance(finished_ms, int) and finished_ms < started_ms


async def _reconcile_unknown_recovery(command, key):
    try:
        async with asyncio.timeout(10):
            settled = await command("reconcile-session", "--key", key)
    except (DomainError, OSError, TimeoutError):
        return None
    return settled if isinstance(settled, dict) and settled.get("result") else None


async def _launch_recovery(command, spec):
    try:
        return await command("launch", "--file", "-", spec=spec)
    except DomainError as exc:
        if exc.code != "LAUNCH_KEY_CONFLICT":
            raise
        # Match the journaled spec for recoveries started before the timeout increase.
        return await command("launch", "--file", "-", spec={**spec, "timeoutSeconds": 60})


async def prepare_revival(command, binding, *, recovery_receipt=None):
    original = json.loads(binding["binding_json"])
    source = binding["launch_key"]
    provider_id = binding["provider_id"]
    if not provider_id or not is_cli_executor(binding["executor"]):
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
        "title": RESTORE_SESSION_TITLE,
        "executor": binding["executor"],
        "sessionId": binding["session_id"],
        "resumeFrom": source,
        "resumeProviderId": provider_id,
        "restoreBinding": True,
        "persistent": True,
        "model": binding["model"],
        "prompt": "Restore this conversation and confirm readiness with READY. Take no actions, "
        "call no tools, and await the next turn.",
        "timeoutSeconds": READINESS_TIMEOUT_SECONDS,
    }
    if classifier := origin.get("classifierModel"):
        spec["classifierModel"] = classifier
    progress = turn_progress.get()
    try:
        async with asyncio.timeout(RECOVERY_TIMEOUT_SECONDS):
            if progress:
                progress.start_native(key)
            status = await _launch_recovery(command, spec)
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
            reconciled_unknown = False
            while not status.get("result"):
                if status.get("state") == "unknown" and not reconciled_unknown:
                    reconciled_unknown = True
                    settled = await _reconcile_unknown_recovery(command, key)
                    if settled is not None:
                        status = settled
                        break
                await asyncio.sleep(0.5)
                status = await command("status", "--key", key)
    except (TimeoutError, OSError) as exc:
        settled = await _reconcile_unknown_recovery(command, key)
        if settled is not None:
            status = settled
        else:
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


async def prepare_rebuild(
    command,
    binding,
    *,
    fence,
    observation=None,
    recovery_receipt=None,
    attempt_id=None,
):
    original = json.loads(binding["binding_json"])
    source = binding["launch_key"]
    provider_id = binding["provider_id"]
    if (
        not is_cli_executor(binding["executor"])
        or not binding["model"]
        or any(
            not original.get(field) for field in ("hostProof", "providerHome", "providerHomeProof")
        )
    ):
        raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
    origin = await command("status", "--key", source)
    origin_binding = origin.get("sessionBinding") or {}
    if origin.get("session") != binding["session_id"] or (
        provider_id and origin_binding.get("providerConversationId") != provider_id
    ):
        raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
    # Require authoritative persisted permission and metering policy before closing the old session.
    spec_permission = origin.get("specPermission")
    spec_allow_metered = origin.get("specAllowMetered")
    if not isinstance(spec_permission, str) or type(spec_allow_metered) is not bool:
        raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
    directory = original.get("directory") or (origin.get("workspace") or {}).get("directory")
    if (
        not isinstance(directory, str)
        or not Path(directory).is_absolute()
        or Path(directory) == Path("/")
    ):
        raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
    already_closed = origin.get("sessionClosed") is True
    origin_result = origin.get("result")
    if not already_closed:
        result = origin_result or {}
        if (
            result.get("state") not in {"succeeded", "failed", "cancelled"}
            or result.get("inputStopped") is not True
            or result.get("outcomeKnown") is not True
        ):
            raise DomainError("SESSION_RECOVERY_OUTCOME_UNRESOLVED", 409)
        try:
            closed = await command("close", "--key", source)
        except DomainError as exc:
            if exc.code == "SESSION_NOT_IDLE":
                raise RebuildCloseRefused(exc.code, exc.status) from exc
            raise
        if closed.get("sessionClosed") is not True and closed.get("state") != "closed":
            raise DomainError("SESSION_RECOVERY_UNCONFIRMED", 409)
    elif isinstance(origin_result, dict) and (
        origin_result.get("inputStopped") is not True
        or origin_result.get("outcomeKnown") is not True
    ):
        raise DomainError("SESSION_RECOVERY_OUTCOME_UNRESOLVED", 409)

    key = (
        "native-rebuild:"
        + hashlib.sha256(
            encoded([source, binding["session_id"], binding["generation"], fence]).encode()
        ).hexdigest()
    )
    classifier = origin.get("classifierModel") or (observation or {}).get("classifierModel")
    spec = {
        "key": key,
        "title": REBUILD_SESSION_TITLE,
        "executor": binding["executor"],
        "directory": directory,
        "persistent": True,
        "model": binding["model"],
        "prompt": (
            "Prepare this replacement persistent session and confirm readiness with READY. "
            "Take no actions, call no tools, and await the next turn."
        ),
        "timeoutSeconds": READINESS_TIMEOUT_SECONDS,
    }
    if spec_permission:
        spec["permission"] = spec_permission
    if classifier:
        spec["classifierModel"] = classifier
    if spec_allow_metered:
        spec["allowMetered"] = True

    progress = turn_progress.get()
    try:
        async with asyncio.timeout(RECOVERY_TIMEOUT_SECONDS):
            if progress:
                progress.start_native(key)
            launch_started_ms = now_ms()
            status = await _launch_recovery(command, spec)
            if attempt_id and _is_historical_terminal_failure(
                status.get("result"), launch_started_ms
            ):
                key = (
                    "native-rebuild:"
                    + hashlib.sha256(
                        encoded(
                            [
                                source,
                                binding["session_id"],
                                binding["generation"],
                                fence,
                                attempt_id,
                            ]
                        ).encode()
                    ).hexdigest()
                )
                spec = {**spec, "key": key}
                if progress:
                    progress.start_native(key)
                status = await _launch_recovery(command, spec)
            reconciled_unknown = False
            while not status.get("result"):
                if status.get("state") == "unknown" and not reconciled_unknown:
                    reconciled_unknown = True
                    settled = await _reconcile_unknown_recovery(command, key)
                    if settled is not None:
                        status = settled
                        break
                await asyncio.sleep(0.5)
                status = await command("status", "--key", key)
    except (TimeoutError, OSError) as exc:
        settled = await _reconcile_unknown_recovery(command, key)
        if settled is not None:
            status = settled
        else:
            raise DomainError("SESSION_RECOVERY_UNCONFIRMED", 409) from exc

    result = status["result"]
    if (
        status.get("state") != "succeeded"
        or result.get("inputStopped") is not True
        or result.get("outcomeKnown") is not True
    ):
        raise DomainError(
            public_error_code(result.get("errorCode")) or "SESSION_RECOVERY_UNCONFIRMED", 409
        )
    proof = await command("prepared", "--key", key)
    prepared = proof.get("sessionBinding") or {}
    workspace = proof.get("workspace") or {}
    process_identity = prepared.get("nativeProcessIdentity") or prepared.get("tmuxId")
    new_provider_id = prepared.get("providerConversationId")
    if (
        proof.get("ready") is not True
        or proof.get("launchKey") != key
        or proof.get("executor") != binding["executor"]
        or proof.get("configuredModel") != binding["model"]
        or not proof.get("sessionId")
        or proof["sessionId"] == binding["session_id"]
        or proof["sessionId"] != status.get("session")
        or prepared.get("id") != proof["sessionId"]
        or not new_provider_id
        or new_provider_id == provider_id
        or not process_identity
        or not prepared.get("directoryProof")
        or any(
            prepared.get(field) != original[field]
            for field in ("hostProof", "providerHome", "providerHomeProof")
        )
        or prepared.get("providerHomeExplicit") != original.get("providerHomeExplicit")
        or prepared.get("directory") != directory
        or workspace.get("directory") != directory
    ):
        raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
    if progress:
        progress.native_stop = "confirmed"
    if recovery_receipt is not None:
        recovery_receipt.update(
            launchKey=key,
            sourceKey=source,
            previousSessionId=binding["session_id"],
            sessionId=proof["sessionId"],
            providerId=new_provider_id,
            closedSource=not already_closed,
            rebuilt=True,
            allowMetered=spec_allow_metered,
            permission=spec_permission,
        )
    return proof
