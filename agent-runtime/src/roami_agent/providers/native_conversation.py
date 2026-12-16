"""Per-turn CLI model port; native tools execute only inside the bound provider."""

import asyncio
import hashlib
import re

from roami_agent.context.native_prompt import INLINE_LIMIT, NativePrompt
from roami_agent.protocol.errors import (
    NATIVE_ADMISSION_DEFERRED,
    DomainError,
    NativeRouteUnavailable,
)
from roami_agent.protocol.models import ModelEvent
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.turn_progress import turn_progress
from roami_agent.providers.native_revival import TURN_BINDING_REJECTIONS


class LaunchBindingRejected(DomainError):
    pass


class NativeConversation:
    native_cli = True
    launch_namespace = "native-conversation"
    model_conflict = "NATIVE_CONVERSATION_MODEL_CONFLICT"
    identity_mismatch = "NATIVE_CONVERSATION_IDENTITY_MISMATCH"
    execution_failed = "NATIVE_CONVERSATION_EXECUTION_FAILED"
    empty_result = "NATIVE_CONVERSATION_EMPTY_RESULT"
    admission_retry_limit = None

    def __init__(
        self,
        binding,
        turn,
        command,
        *,
        sleep=asyncio.sleep,
        capabilities=None,
        delivery=None,
        revive=None,
    ):
        self.binding, self.turn, self.command, self.sleep = binding, turn, command, sleep
        self.capabilities = capabilities
        self.delivery = delivery
        self.revive = revive
        self.stream_count = 0
        self.model = binding["model"]
        self.provider_key = "native-cli:" + binding["executor"] + ":" + binding["provider_id"]
        self.settings_hash = hashlib.sha256(encoded(binding).encode()).hexdigest()

    def with_model(self, model, *, free_only=False):
        if model not in {None, "auto", self.model, "roami-claude/" + self.model}:
            raise DomainError(self.model_conflict, 409)
        if free_only and self.model != "free":
            raise DomainError(self.model_conflict, 409)
        return self

    def verify(self, receipt):
        binding = receipt.get("sessionBinding") or {}
        original = self.binding["binding"]
        fields = (
            "id",
            "name",
            "nativeProcessIdentity",
            "created",
            "server",
            "pane",
            "pid",
            "directory",
            "providerConversationId",
            "hostProof",
            "directoryProof",
            "providerHome",
            "providerHomeProof",
        )
        if receipt.get("session") != self.binding["session_id"] or any(
            binding.get(key) != original.get(key) for key in fields
        ):
            raise DomainError("SESSION_PROVIDER_BINDING_CHANGED", 409)

    def prompt_intro(self):
        return (
            "Continue the bound conversation. Use the native tools for actual work and return "
            "the final human-readable answer to this conversation. Reconcile unknown outcomes "
            "by their original identity before resending."
        )

    async def stream(self, messages, tools):
        try:
            async for part in self._stream(messages, tools):
                yield part
            return
        except LaunchBindingRejected as error:
            if self.revive is None:
                raise
            self.binding = await self.revive(self.binding, error.code)
        self.provider_key = (
            "native-cli:" + self.binding["executor"] + ":" + self.binding["provider_id"]
        )
        self.settings_hash = hashlib.sha256(encoded(self.binding).encode()).hexdigest()
        self.stream_count -= 1
        async for part in self._stream(messages, tools):
            yield part

    async def _stream(self, messages, tools):
        if (
            self.turn["conversation_id"] != self.binding["conversation_id"]
            or self.turn["owner_id"] != self.binding["owner_id"]
        ):
            raise DomainError(self.identity_mismatch, 409)
        payload = encoded(messages)
        payload_bytes = payload.encode()
        self.stream_count += 1
        key = f"{self.launch_namespace}:{self.turn['id']}:{hashlib.sha256(payload_bytes).hexdigest()[:24]}"
        retry = self.turn.get("native_route_retry", 0)
        if retry:
            key += ":retry-" + str(retry)
        prompt = self.prompt_intro()
        prepared = None
        launch_turn = {**self.turn, "native_launch_key": key}
        swarm_user_chat = (
            bool(self.turn.get("swarmId"))
            and self.turn.get("trigger_kind") == "user"
            and (self.capabilities is None or hasattr(self.capabilities, "chat_brief"))
        )
        if swarm_user_chat:
            user_text = ""
            for msg in reversed(messages or []):
                if msg.get("role") == "user":
                    content = msg.get("content")
                    if isinstance(content, str) and content.strip():
                        user_text = content.strip()
                        break
                    if isinstance(content, list):
                        parts = [
                            item.get("text", "").strip()
                            for item in content
                            if isinstance(item, dict) and item.get("text")
                        ]
                        joined = "\n".join(p for p in parts if p)
                        if joined:
                            user_text = joined
                            break
            if user_text:
                prefix = (
                    "在群聊里，用户 找了你：\n"
                    if self.turn.get("groupChatPostId") is not None
                    else ""
                )
                prompt = prefix + user_text
                if self.capabilities:
                    prompt += "\n\n" + await self.capabilities.chat_brief(self.binding, launch_turn)
                spec = {
                    "key": key,
                    "executor": self.binding["executor"],
                    "sessionId": self.binding["session_id"],
                    "preparedFrom": self.binding["launch_key"],
                    "persistent": True,
                    "promptFormat": "chat",
                    "prompt": prompt.rstrip(),
                }
            else:
                swarm_user_chat = False
        if not swarm_user_chat:
            if (
                self.capabilities
                and self.binding["executor"] == "claude"
                and self.turn.get("trigger_kind") == "continuation"
                and len(payload_bytes) > INLINE_LIMIT
            ):
                packet = NativePrompt(messages)
                if packet.batch_index is not None:
                    prepared = packet
            if prepared is None:
                prompt += (
                    "\nThe following is the host-prepared conversation context, with its original roles:\n"
                    + payload
                )
            if self.capabilities:
                if prepared is not None:
                    prompt += await self.capabilities.brief(
                        self.binding,
                        launch_turn,
                        prepared_context=prepared,
                        available_bytes=INLINE_LIMIT - len(prompt.encode()),
                    )
                else:
                    schemas = [
                        tool
                        for tool in tools or []
                        if tool.get("function", {}).get("name") != "reply"
                    ]
                    prompt += (
                        "\nHost capability schemas for this turn follow. These are not native tools: "
                        "invoke their exact names and arguments through the signed capability call below. "
                        "Core read supports retained artifact:// paths; do not recover syntax or signed "
                        "contexts from old transcripts.\n"
                        + encoded(schemas)
                        + "\nEnd host capability schemas.\n"
                    )
                    prompt += await self.capabilities.brief(self.binding, launch_turn)
            spec = {
                "key": key,
                "executor": self.binding["executor"],
                "sessionId": self.binding["session_id"],
                "preparedFrom": self.binding["launch_key"],
                "persistent": True,
                "prompt": prompt.rstrip(),
            }
        may_have_submitted = False
        progress = turn_progress.get()
        try:
            admission_waits = 0
            while True:
                if progress:
                    progress.start_native(key)
                may_have_submitted = True
                try:
                    receipt = await self.command("launch", "--file", "-", spec=spec)
                    break
                except DomainError as error:
                    if error.code in TURN_BINDING_REJECTIONS:
                        if progress:
                            progress.native_stop = "not_submitted"
                        raise LaunchBindingRejected(error.code, error.status) from error
                    if error.code not in NATIVE_ADMISSION_DEFERRED:
                        raise
                    # Go rejects this before writing the launch spec or submitting input.
                    may_have_submitted = False
                    if progress:
                        progress.native_stop = "not_submitted"
                    admission_waits += 1
                    if (
                        self.admission_retry_limit is not None
                        and admission_waits >= self.admission_retry_limit
                        and self.stream_count == 1
                        and self.turn.get("trigger_kind") == "continuation"
                    ):
                        raise NativeRouteUnavailable(error.code, None) from error
                    if self.admission_retry_limit is not None and admission_waits >= max(
                        self.admission_retry_limit * 2, 6
                    ):
                        raise DomainError(error.code, 409) from error
                    await self.sleep(min(admission_waits, 10))
            unknown_polls = 0
            delivery_pending = False
            missing_execution_checked = False
            while True:
                self.verify(receipt)
                if progress:
                    progress.observe_native(receipt)
                if (
                    not missing_execution_checked
                    and self.binding["executor"] == "claude"
                    and receipt.get("state") == "unknown"
                    and receipt.get("observationErrorCode") == "SESSION_EXECUTION_MISSING"
                ):
                    missing_execution_checked = True
                    # A missing observation carries a synthetic result. Check the original launch first.
                    try:
                        checked = await self.command("reconcile-session", "--key", key)
                    except DomainError as error:
                        if error.code != "CODING_EXECUTOR_UNAVAILABLE":
                            raise
                    except (TimeoutError, OSError):
                        pass
                    else:
                        self.verify(checked)
                        outcome = checked.get("result")
                        if (
                            isinstance(outcome, dict)
                            and checked.get("state") in {"failed", "cancelled", "succeeded"}
                            and outcome.get("state") == checked["state"]
                            and outcome.get("inputStopped") is True
                            and outcome.get("outcomeKnown") is True
                        ):
                            receipt = checked
                result = receipt.get("result")
                if self.delivery:
                    if (
                        not delivery_pending
                        and receipt.get("state") == "unknown"
                        and receipt.get("observationErrorCode") == "SESSION_SUBMISSION_UNCONFIRMED"
                    ):
                        await self.delivery(key, "awaiting_native")
                        delivery_pending = True
                    elif delivery_pending and (
                        result is not None or receipt.get("state") in {"running", "cancelling"}
                    ):
                        await self.delivery(key, "closed")
                        delivery_pending = False
                if result is not None:
                    if (
                        result.get("inputStopped") is not True
                        or result.get("outcomeKnown") is not True
                    ):
                        raise DomainError("SESSION_STOP_UNCONFIRMED", 409)
                    if progress:
                        progress.native_stop = "confirmed"
                    if result.get("state") != "succeeded":
                        # The CLI only emits this compaction code for proven route exhaustion.
                        if (
                            self.binding["executor"] == "claude"
                            and self.stream_count == 1
                            and result.get("state") == "failed"
                            and result.get("errorCode")
                            in ("MODEL_ROUTE_NO_AVAILABLE_MEMBER", "CLAUDE_COMPACTION_FAILED")
                            and isinstance(result.get("stopEvidenceSha256"), str)
                            and re.fullmatch(r"[a-f0-9]{64}", result["stopEvidenceSha256"])
                        ):
                            raise NativeRouteUnavailable(
                                result["errorCode"], result["stopEvidenceSha256"]
                            )
                        raise DomainError(self.execution_failed, 409)
                    text = result.get("summary")
                    if not isinstance(text, str) or not text.strip():
                        raise DomainError(self.empty_result, 409)
                    yield ModelEvent("text", text)
                    return
                if receipt.get("state") in {"failed", "cancelled"}:
                    raise DomainError("SESSION_STOP_UNCONFIRMED", 409)
                unknown_polls = unknown_polls + 1 if receipt.get("state") == "unknown" else 0
                await self.sleep(min(1 + unknown_polls, 10))
                try:
                    # Startup hooks and terminal proofs can arrive after the launch receipt.
                    sub = (
                        "reconcile-session"
                        if unknown_polls and unknown_polls % 10 == 0
                        else "status"
                    )
                    receipt = await self.command(sub, "--key", key)
                except DomainError as error:
                    if error.code != "CODING_EXECUTOR_UNAVAILABLE":
                        raise
                except (TimeoutError, OSError):
                    pass
        except asyncio.CancelledError:
            if not may_have_submitted:
                raise
            # Cancellation of the host await alone does not stop a native provider.
            receipt = await asyncio.shield(self.command("cancel", "--key", key))
            await self.confirm_cancel(key, receipt)
            if progress:
                progress.native_stop = "confirmed"
            raise
        finally:
            if prepared is not None:
                self.capabilities.release_prompt(launch_turn)

    async def confirm_cancel(self, key, receipt):
        progress = turn_progress.get()
        self.verify(receipt)
        if progress:
            progress.observe_native(receipt)
        if self.stopped(receipt):
            return
        if receipt.get("state") in {"cancelling", "unknown"}:
            # The interrupt is already delivered. Only observe this launch while its stop record settles.
            for delay in (0.25, 0.75, 2):
                await self.sleep(delay)
                try:
                    checked = await asyncio.shield(self.command("reconcile-session", "--key", key))
                except DomainError as error:
                    if error.code != "CODING_EXECUTOR_UNAVAILABLE":
                        raise
                    continue
                except (TimeoutError, OSError):
                    continue
                self.verify(checked)
                if progress:
                    progress.observe_native(checked)
                if self.stopped(checked):
                    return
        raise DomainError("SESSION_STOP_UNCONFIRMED", 409) from None

    @staticmethod
    def stopped(receipt):
        result = receipt.get("result") or {}
        return result.get("inputStopped") is True and result.get("outcomeKnown") is True
