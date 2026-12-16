import asyncio
import copy

import pytest

from roami_agent.coordinator.native_main import NativeMain
from roami_agent.protocol.errors import DomainError
from roami_agent.providers.native_conversation import NativeConversation


def fixture_binding():
    return {
        "owner_id": "alice",
        "project_id": "project-a",
        "conversation_id": "original-main",
        "executor": "claude",
        "model": "free",
        "provider_id": "native-provider",
        "session_id": "native-session",
        "launch_key": "prepared-main",
        "binding": {
            "id": "native-session",
            "providerConversationId": "native-provider",
            "pid": 1,
            "directory": "/project-a",
        },
    }


def fixture_turn():
    return {"id": "turn-one", "conversation_id": "original-main", "owner_id": "alice"}


def stopped(binding, *, state="succeeded", known=True):
    return {
        "session": binding["session_id"],
        "sessionBinding": binding["binding"],
        "result": {
            "state": state,
            "inputStopped": True,
            "outcomeKnown": known,
            "summary": "Actual native answer",
        },
    }


def test_native_conversation_rejects_replaced_process_identity():
    binding = fixture_binding()
    binding["binding"]["nativeProcessIdentity"] = "linux:1:100"
    model = NativeConversation(binding, fixture_turn(), None)
    receipt = copy.deepcopy(stopped(binding))
    model.verify(receipt)

    receipt["sessionBinding"]["nativeProcessIdentity"] = "linux:1:101"
    with pytest.raises(DomainError, match="SESSION_PROVIDER_BINDING_CHANGED"):
        model.verify(receipt)


async def test_native_conversation_uses_a_prepared_provider_without_project_fields():
    binding = fixture_binding()
    del binding["project_id"]

    async def command(sub, *args, spec):
        assert sub == "launch" and args == ("--file", "-")
        assert spec["key"].startswith("native-conversation:turn-one:")
        assert spec["sessionId"] == binding["session_id"]
        assert spec["preparedFrom"] == binding["launch_key"]
        assert "Continue this conversation" in spec["prompt"]
        return stopped(binding)

    model = NativeConversation(binding, fixture_turn(), command)
    result = await anext(
        model.stream([{"role": "user", "content": "Continue this conversation"}], [])
    )
    assert result.value == "Actual native answer"


async def test_native_main_reuses_same_provider_and_never_reexecutes_native_tools():
    binding = fixture_binding()
    calls = []

    async def command(sub, *args, **kwargs):
        calls.append((sub, args, kwargs))
        return stopped(binding)

    model = NativeMain(binding, fixture_turn(), command)
    assert model.with_model("free", free_only=True) is model
    parts = [
        event
        async for event in model.stream(
            [{"role": "user", "content": "Coordinate the original team"}],
            [{"function": {"name": "delegate"}}],
        )
    ]
    assert [(p.kind, p.value) for p in parts] == [("text", "Actual native answer")]
    spec = calls[0][2]["spec"]
    assert spec["sessionId"] == "native-session" and spec["preparedFrom"] == "prepared-main"
    assert spec["key"].startswith("project-main:turn-one:")
    assert spec["executor"] == "claude" and "model" not in spec
    assert "original-main" in spec["prompt"] and "project-a" in spec["prompt"]
    assert len(calls) == 1
    await anext(model.stream([{"role": "user", "content": "Coordinate the original team"}], []))
    assert calls[1][2]["spec"]["key"] == spec["key"]


@pytest.mark.parametrize("code", ["SESSION_NOT_IDLE", "SESSION_WORKSPACE_OCCUPIED"])
async def test_native_main_defers_proven_unsubmitted_busy_input_with_identical_identity(code):
    binding = fixture_binding()
    calls, delays = [], []

    async def command(sub, *args, **kwargs):
        calls.append((sub, args, copy.deepcopy(kwargs)))
        if len(calls) < 3:
            raise DomainError(code, 409)
        return stopped(binding)

    async def wait(delay):
        delays.append(delay)

    model = NativeMain(binding, fixture_turn(), command, sleep=wait)
    assert (await anext(model.stream([{"role": "user", "content": "continue"}], []))).value
    assert len(calls) == 3 and all(call == calls[0] for call in calls)
    assert delays == [1, 2]


@pytest.mark.parametrize("code", ["SESSION_NOT_IDLE", "SESSION_WORKSPACE_OCCUPIED"])
async def test_cancelling_unsubmitted_main_wait_does_not_cancel_previous_provider_input(code):
    calls, waiting = [], asyncio.Event()

    async def command(sub, *args, **kwargs):
        calls.append(sub)
        raise DomainError(code, 409)

    async def wait(_):
        waiting.set()
        await asyncio.Event().wait()

    model = NativeMain(fixture_binding(), fixture_turn(), command, sleep=wait)
    task = asyncio.create_task(anext(model.stream([], [])))
    await waiting.wait()
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert calls == ["launch"]


@pytest.mark.parametrize(
    "code",
    [
        "SESSION_PROVIDER_BINDING_CHANGED",
        "CODING_EXECUTOR_UNAVAILABLE",
        "EXECUTION_LAUNCH_UNCERTAIN",
    ],
)
async def test_native_main_never_replays_uncertain_launch_or_changed_binding(code):
    calls = []

    async def command(sub, *args, **kwargs):
        calls.append(sub)
        raise DomainError(code, 409)

    with pytest.raises(DomainError, match=code):
        await anext(NativeMain(fixture_binding(), fixture_turn(), command).stream([], []))
    assert calls == ["launch"]


@pytest.mark.parametrize(
    "change",
    [
        "provider",
        "session",
        "directory",
        "unknown",
        "failed",
        "empty",
        "owner",
        "conversation",
        "paid",
    ],
)
async def test_native_main_rejects_changed_scope_or_unverified_outcome(change):
    binding, turn = fixture_binding(), fixture_turn()
    response = copy.deepcopy(stopped(binding))
    if change == "provider":
        response["sessionBinding"]["providerConversationId"] = "other"
    elif change == "session":
        response["session"] = "other"
    elif change == "directory":
        response["sessionBinding"]["directory"] = "/other"
    elif change == "unknown":
        response["result"]["outcomeKnown"] = False
    elif change == "failed":
        response["result"]["state"] = "failed"
    elif change == "empty":
        response["result"]["summary"] = ""
    elif change == "owner":
        turn["owner_id"] = "bob"
    elif change == "conversation":
        turn["conversation_id"] = "homepage"

    async def command(*args, **kwargs):
        return response

    model = NativeMain(binding, turn, command)
    with pytest.raises(DomainError):
        if change == "paid":
            model.with_model("paid")
        else:
            await anext(model.stream([], []))


@pytest.mark.parametrize("known", [True, False])
async def test_native_main_cancellation_calls_real_go_cancel(known):
    binding = fixture_binding()
    launched, calls = asyncio.Event(), []

    async def command(sub, *args, **kwargs):
        calls.append(sub)
        if sub == "launch":
            launched.set()
            return {
                "session": binding["session_id"],
                "sessionBinding": binding["binding"],
                "state": "running",
            }
        if sub == "cancel":
            return stopped(binding, state="cancelled", known=known)

    async def wait(_):
        await asyncio.Event().wait()

    model = NativeMain(binding, fixture_turn(), command, sleep=wait)
    task = asyncio.create_task(anext(model.stream([], [])))
    await launched.wait()
    task.cancel("NEW_USER_INTENT")
    with pytest.raises(asyncio.CancelledError if known else DomainError):
        await task
    assert calls == ["launch", "cancel"]


@pytest.mark.parametrize("poll_error", [False, True])
async def test_native_main_waits_for_initial_unknown_and_reuses_the_same_launch(poll_error):
    binding = fixture_binding()
    pending = {
        "session": binding["session_id"],
        "sessionBinding": binding["binding"],
        "state": "unknown",
        "observationErrorCode": "SESSION_LIFECYCLE_UNKNOWN",
    }
    receipts = [pending, {**pending, "state": "running"}, stopped(binding)]
    calls = []
    errors = poll_error

    async def command(sub, *args, **kwargs):
        nonlocal errors
        calls.append((sub, args, kwargs))
        if sub == "launch":
            return copy.deepcopy(pending)
        if sub == "reconcile-session":
            raise DomainError("CODING_EXECUTOR_UNAVAILABLE", 503)
        if sub == "status":
            if errors:
                errors = False
                raise DomainError("CODING_EXECUTOR_UNAVAILABLE", 503)
            return copy.deepcopy(receipts.pop(0))
        raise AssertionError(sub)

    async def sleep(_):
        pass

    model = NativeMain(binding, fixture_turn(), command, sleep=sleep)
    parts = [part async for part in model.stream([{"role": "user", "content": "Continue"}], [])]
    assert [(part.kind, part.value) for part in parts] == [("text", "Actual native answer")]
    launches = [call for call in calls if call[0] == "launch"]
    assert len(launches) == 1
    key = launches[0][2]["spec"]["key"]
    assert all(call[1] == ("--key", key) for call in calls if call[0] != "launch")


async def test_native_main_reconciles_unknown_only_from_the_same_execution_proof():
    binding = fixture_binding()
    pending = {
        "session": binding["session_id"],
        "sessionBinding": binding["binding"],
        "state": "unknown",
    }
    calls = []

    async def command(sub, *args, **kwargs):
        calls.append((sub, args, kwargs))
        return stopped(binding) if sub == "reconcile-session" else pending

    async def sleep(_):
        pass

    parts = [
        part
        async for part in NativeMain(binding, fixture_turn(), command, sleep=sleep).stream([], [])
    ]
    assert [(part.kind, part.value) for part in parts] == [("text", "Actual native answer")]
    assert [call[0] for call in calls].count("launch") == 1
    assert [call[0] for call in calls].count("reconcile-session") == 1
    key = calls[0][2]["spec"]["key"]
    assert all(call[1] == ("--key", key) for call in calls[1:])


@pytest.mark.parametrize(
    ("reconciliation", "error"),
    [
        ("succeeded", None),
        ("failed", "PROJECT_MAIN_EXECUTION_FAILED"),
        ("unconfirmed", "SESSION_STOP_UNCONFIRMED"),
        ("denied", "SESSION_STOP_UNCONFIRMED"),
        ("foreign", "SESSION_PROVIDER_BINDING_CHANGED"),
    ],
)
async def test_native_main_checks_missing_execution_before_reporting_uncertain_stop(
    reconciliation, error
):
    binding = fixture_binding()
    missing = {
        "session": binding["session_id"],
        "sessionBinding": binding["binding"],
        "state": "unknown",
        "observationErrorCode": "SESSION_EXECUTION_MISSING",
        "result": {"state": "failed", "inputStopped": False, "outcomeKnown": False},
    }
    calls = []

    async def command(sub, *args, **kwargs):
        calls.append((sub, args, kwargs))
        if sub == "launch":
            return missing
        assert sub == "reconcile-session"
        if reconciliation == "denied":
            raise DomainError("CODING_EXECUTOR_UNAVAILABLE", 503)
        if reconciliation == "unconfirmed":
            return missing
        result = {**stopped(binding), "state": "succeeded"}
        if reconciliation == "failed":
            return {
                **result,
                "state": "failed",
                "result": {**result["result"], "state": "failed"},
            }
        if reconciliation == "foreign":
            return {**result, "session": "another-session"}
        return result

    stream = NativeMain(binding, fixture_turn(), command).stream([], [])
    if error:
        with pytest.raises(DomainError, match=error):
            await anext(stream)
    else:
        parts = [part async for part in stream]
        assert [(part.kind, part.value) for part in parts] == [("text", "Actual native answer")]
    assert [call[0] for call in calls] == ["launch", "reconcile-session"]
    assert calls[1][1] == ("--key", calls[0][2]["spec"]["key"])


@pytest.mark.parametrize(
    ("outcome", "expected_error", "reconcile_attempts"),
    [
        ("immediate", None, 0),
        ("delayed", None, 2),
        ("unconfirmed", "SESSION_STOP_UNCONFIRMED", 3),
        ("foreign", "SESSION_PROVIDER_BINDING_CHANGED", 1),
    ],
)
async def test_native_cancellation_confirms_only_the_original_launch(
    outcome, expected_error, reconcile_attempts
):
    binding = fixture_binding()
    started = asyncio.Event()
    launched_key = None
    calls, waits = [], []
    pending = {
        "session": binding["session_id"],
        "sessionBinding": binding["binding"],
        "state": "cancelling",
    }

    async def command(sub, *args, **kwargs):
        nonlocal launched_key
        calls.append(sub)
        if sub == "launch":
            launched_key = kwargs["spec"]["key"]
            started.set()
            await asyncio.Future()
        assert args == ("--key", launched_key)
        if sub == "cancel":
            return stopped(binding, state="cancelled") if outcome == "immediate" else pending
        assert sub == "reconcile-session"
        if outcome == "foreign":
            return {**stopped(binding, state="cancelled"), "session": "other-session"}
        if outcome == "delayed" and calls.count("reconcile-session") > 1:
            return stopped(binding, state="cancelled")
        raise DomainError("CODING_EXECUTOR_UNAVAILABLE", 503)

    async def sleep(delay):
        waits.append(delay)

    stream = NativeConversation(binding, fixture_turn(), command, sleep=sleep).stream([], [])
    active = asyncio.create_task(anext(stream))
    await started.wait()
    active.cancel()
    if expected_error:
        with pytest.raises(DomainError, match=expected_error):
            await active
    else:
        with pytest.raises(asyncio.CancelledError):
            await active
    assert calls == ["launch", "cancel"] + ["reconcile-session"] * reconcile_attempts
    assert len(waits) == reconcile_attempts


async def test_native_main_rejects_provider_change_while_waiting_for_startup():
    binding = fixture_binding()
    pending = {
        "session": binding["session_id"],
        "sessionBinding": binding["binding"],
        "state": "unknown",
    }

    async def command(sub, *args, **kwargs):
        if sub == "launch":
            return pending
        return {**pending, "session": "another-session"}

    async def sleep(_):
        pass

    with pytest.raises(DomainError, match="SESSION_PROVIDER_BINDING_CHANGED"):
        await anext(NativeMain(binding, fixture_turn(), command, sleep=sleep).stream([], []))


async def test_native_main_exposes_current_host_read_schema_without_native_tool_execution():
    import json

    binding, calls = fixture_binding(), []

    class Capabilities:
        async def brief(self, binding, turn):
            return "Use this turn's signed capability context."

    async def command(sub, *args, **kwargs):
        calls.append(kwargs["spec"])
        return stopped(binding)

    read = {
        "type": "function",
        "function": {
            "name": "read",
            "parameters": {
                "type": "object",
                "properties": {"path": {"type": "string"}, "offset": {"type": "integer"}},
                "required": ["path"],
            },
        },
    }
    model = NativeMain(binding, fixture_turn(), command, capabilities=Capabilities())
    messages = [{"role": "user", "content": "Continue this project"}]
    await anext(model.stream(messages, [read, {"function": {"name": "reply"}}]))
    prompt = calls[0]["prompt"]
    encoded_schemas = prompt.split("contexts from old transcripts.\n", 1)[1].split(
        "\nEnd host capability schemas.", 1
    )[0]
    assert json.loads(encoded_schemas) == [read]
    assert "artifact://" in prompt and "not native tools" in prompt
    await anext(model.stream(messages, []))
    assert calls[1]["key"] == calls[0]["key"]


async def test_native_main_swarm_user_chat_uses_minimal_chat_prompt():
    binding = fixture_binding()
    calls = []

    class Capabilities:
        async def chat_brief(self, bound, turn):
            assert bound is binding
            return f"（团队 `{turn['swarmId']}`：直接回复即可自动发到群里）"

        async def brief(self, *args, **kwargs):
            raise AssertionError("full heavy brief should not run for swarm user chat")

    async def command(sub, *args, **kwargs):
        calls.append(kwargs["spec"])
        return stopped(binding)

    turn = {
        **fixture_turn(),
        "trigger_kind": "user",
        "swarmId": "sw-promo",
        "groupChatPostId": 99,
    }
    model = NativeMain(binding, turn, command, capabilities=Capabilities())
    messages = [
        {"role": "system", "content": "Huge system prompt"},
        {"role": "user", "content": "Older history message"},
        {"role": "assistant", "content": "Older assistant reply"},
        {"role": "user", "content": "每个都能干起活来啊"},
    ]
    await anext(model.stream(messages, [{"type": "function", "function": {"name": "swarm_post"}}]))
    spec = calls[0]
    assert spec["promptFormat"] == "chat"
    assert spec["prompt"].startswith("在群聊里，用户 找了你：\n每个都能干起活来啊")
    assert "Older history message" not in spec["prompt"]
    assert "End host capability schemas" not in spec["prompt"]
    assert "The following is the host-prepared" not in spec["prompt"]
