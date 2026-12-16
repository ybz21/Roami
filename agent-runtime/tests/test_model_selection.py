"""Native tasks reuse their saved intent and the existing provider connection."""

import asyncio
import json
from copy import copy
from dataclasses import asdict

import httpx
from test_local_go_gateway import gateway_fixture
from test_model_proxy import consume
from test_runtime import ConversationModel, until

from roami_agent.app import Runtime
from roami_agent.conversation.transcript import Conversations
from roami_agent.dispatch.tasks import Tasks
from roami_agent.providers.factory import configured_provider
from roami_agent.server.configuration import Settings
from roami_agent.server.http import create_app
from roami_agent.storage.database import row


async def test_native_model_is_saved_in_existing_task_intent(store):
    conversations = Conversations(store)
    main = await conversations.create("owner")
    tasks = Tasks(store, conversations)
    options = {"key": "job", "model": "free-pool", "free_only": True, "record_intent": True}
    task = await tasks.create("owner", main["id"], "Review", **options)
    replay = await tasks.create("owner", main["id"], "Review", **options)
    assert replay["id"] == task["id"]
    saved = await store.call(lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (task["id"],)))
    intent = json.loads(saved["intent_json"])
    assert intent["model"] == "free-pool" and intent["freeOnly"] is True
    assert (await tasks.get("owner", task["id"]))["task"]["nativeSession"]["conversationId"]


async def test_parallel_model_choices_share_connection_without_mutating_default(tmp_path):
    settings = Settings(
        endpoint="https://never-connect.invalid/v1",
        model="default-main",
        worker_model="default-worker",
        model_gateway_socket=str(tmp_path / "gateway.sock"),
    )
    before = asdict(settings)
    provider = configured_provider(settings, "worker")
    first = provider.with_model("free-pool", free_only=True)
    second = provider.with_model("other-model")
    assert first.client is second.client is provider.client
    assert first.provider_key == second.provider_key == provider.provider_key
    assert first.settings_hash != second.settings_hash != provider.settings_hash
    seen = []
    try:
        async with gateway_fixture(settings.model_gateway_socket, seen):
            await asyncio.gather(consume(first), consume(second), consume(provider))
    finally:
        await provider.close()
    calls = {payload["model"]: (headers, payload) for _, headers, payload in seen}
    assert set(calls) == {"free-pool", "other-model", "default-worker"}
    assert calls["free-pool"][1]["roami_free_only"] is True
    for model in ("other-model", "default-worker"):
        assert "roami_free_only" not in calls[model][1]
    for headers, _ in calls.values():
        assert "x-roami-model-selection" not in headers
        assert "x-roami-model-revision" not in headers
        assert "x-roami-free-only" not in headers
    assert provider.model == "default-worker" and asdict(settings) == before
    assert provider.with_model("auto").model == "default-worker"


class SelectedModel(ConversationModel):
    def __init__(self):
        self.seen = []

    def with_model(self, model, *, free_only=False):
        selected = copy(self)
        selected.model = model
        selected.free_only = free_only
        return selected

    async def stream(self, messages, tools):
        self.seen.append((self.model, getattr(self, "free_only", False)))
        async for event in super().stream(messages, tools):
            yield event


async def test_native_task_execution_receives_selected_model(store):
    provider = SelectedModel()
    runtime = Runtime(store, provider)
    await runtime.start()
    try:
        main = await runtime.conversations.create("owner")
        task = await runtime.tasks.create(
            "owner",
            main["id"],
            "Read facts",
            key="job",
            model="free-pool",
            free_only=True,
            target={"kind": "new_session"},
            record_intent=True,
        )
        runtime.wakeup.set()
        await until(
            store,
            lambda db: row(
                db,
                "SELECT id FROM tasks WHERE id=? AND state IN ('succeeded','failed')",
                (task["id"],),
            ),
        )
        detail = await runtime.tasks.get("owner", task["id"])
        assert detail["task"]["state"] == "succeeded", detail
        assert ("free-pool", True) in provider.seen
        assert provider.model == "injected-model"
    finally:
        await runtime.close()


async def test_native_session_http_is_idempotent_and_owned(store):
    runtime = Runtime(store, ConversationModel())
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            payload = {
                "requestKey": "job",
                "title": "Review",
                "task": "Read facts",
                "model": "free-pool",
                "freeOnly": True,
            }
            response = await client.post("/v1/native-sessions", json=payload)
            assert response.status_code == 202, response.text
            receipt = response.json()["data"]
            assert receipt["session"].startswith("roami:")
            assert (
                await client.post("/v1/native-sessions", json=payload)
            ).json() == response.json()
            detail = await runtime.tasks.get("alice", receipt["taskId"])
            assert json.loads(detail["task"]["intent_json"])["model"] == "free-pool"
            assert (
                await client.get(
                    f"/v1/native-sessions/{receipt['session'][6:]}",
                    headers={"X-Roami-Owner": "bob"},
                )
            ).status_code == 404
            # Standalone native sessions must not pollute the owner's Home main conversation.
            main = await runtime.conversations.main("alice")
            main_messages = await store.call(
                lambda db: db.execute(
                    "SELECT id FROM messages WHERE conversation_id=?", (main["id"],)
                ).fetchall()
            )
            assert main_messages == []
            assert detail["task"]["origin_conversation_id"] == receipt["conversationId"]
            assert receipt["conversationId"] != main["id"]
    finally:
        await runtime.close()


async def test_standalone_native_session_supports_model_switch_and_clean_steer(store):
    provider = SelectedModel()
    runtime = Runtime(store, provider)
    await runtime.start()
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            main = await runtime.conversations.main("alice")
            created = await client.post(
                "/v1/native-sessions",
                json={
                    "requestKey": "standalone-1",
                    "title": "Build",
                    "task": "Initial step",
                    "model": "first-model",
                },
            )
            assert created.status_code == 202, created.text
            receipt = created.json()["data"]
            session_id = receipt["session"][6:]
            task_id = receipt["taskId"]

            await until(
                store,
                lambda db: row(
                    db,
                    "SELECT id FROM tasks WHERE id=? AND state='succeeded'",
                    (task_id,),
                ),
            )
            assert ("first-model", False) in provider.seen

            # Switch model for this session only via PATCH /v1/native-sessions/{id}.
            patched = await client.patch(
                f"/v1/native-sessions/{session_id}",
                json={"model": "second-model"},
            )
            assert patched.status_code == 200, patched.text
            assert patched.json()["data"]["model"] == "second-model"
            meta = (await client.get(f"/v1/native-sessions/{session_id}")).json()["data"]
            assert meta["model"] == "second-model"

            # Follow-up steer runs on the newly selected model and never duplicates user messages
            # or leaks anything to Home main conversation.
            steered = await client.post(
                f"/v1/tasks/{task_id}/steer",
                json={"requestKey": "steer-1", "text": "Follow up", "revision": 1},
            )
            assert steered.status_code == 202, steered.text
            await until(
                store,
                lambda db: row(
                    db,
                    "SELECT id FROM tasks WHERE id=? AND revision=2 AND state='succeeded'",
                    (task_id,),
                ),
            )
            assert ("second-model", False) in provider.seen

            convo = (await client.get(f"/v1/native-sessions/{session_id}/conversation")).json()[
                "data"
            ]
            user_texts = [m["content"]["text"] for m in convo["messages"] if m["role"] == "user"]
            assert user_texts == ["Initial step", "Follow up"]

            main_messages = await store.call(
                lambda db: db.execute(
                    "SELECT id FROM messages WHERE conversation_id=?", (main["id"],)
                ).fetchall()
            )
            main_turns = await store.call(
                lambda db: db.execute(
                    "SELECT id FROM turns WHERE conversation_id=?", (main["id"],)
                ).fetchall()
            )
            assert main_messages == []
            assert main_turns == []
    finally:
        await runtime.close()


async def test_standalone_native_sessions_run_concurrent_independent_loops(store, tmp_path):
    entered = asyncio.Event()
    release = asyncio.Event()
    active = 0
    peak = 0

    class ConcurrentModel(ConversationModel):
        def with_model(self, model, *, free_only=False):
            return self

        async def stream(self, messages, tools):
            nonlocal active, peak
            active += 1
            peak = max(peak, active)
            if peak >= 2:
                entered.set()
            await asyncio.wait_for(release.wait(), timeout=5)
            active -= 1
            async for event in super().stream(messages, tools):
                yield event

    workdir = tmp_path / "repo"
    workdir.mkdir()
    runtime = Runtime(store, ConcurrentModel(), settings=Settings(workers=1))
    await runtime.start()
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            first = await client.post(
                "/v1/native-sessions",
                json={
                    "requestKey": "concurrent-1",
                    "title": "Agent 1",
                    "task": "Work one",
                    "directory": str(workdir),
                },
            )
            second = await client.post(
                "/v1/native-sessions",
                json={
                    "requestKey": "concurrent-2",
                    "title": "Agent 2",
                    "task": "Work two",
                    "directory": str(workdir),
                },
            )
            assert first.status_code == 202 and second.status_code == 202
            await asyncio.wait_for(entered.wait(), timeout=5)
            assert peak == 2
            release.set()
            for receipt in (first.json()["data"], second.json()["data"]):
                await until(
                    store,
                    lambda db, tid=receipt["taskId"]: row(
                        db,
                        "SELECT id FROM tasks WHERE id=? AND state='succeeded'",
                        (tid,),
                    ),
                )
    finally:
        release.set()
        await runtime.close()


async def test_standalone_native_session_trace_avoids_cycle(store, tmp_path):
    workdir = tmp_path / "repo"
    workdir.mkdir()
    runtime = Runtime(store, ConversationModel())
    await runtime.start()
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            created = await client.post(
                "/v1/native-sessions",
                json={
                    "requestKey": "rsi-standalone-1",
                    "title": "RSI Check",
                    "task": "Inspect repository",
                    "directory": str(workdir),
                },
            )
            assert created.status_code == 202
            task_id = created.json()["data"]["taskId"]
            await until(
                store,
                lambda db: row(
                    db, "SELECT id FROM tasks WHERE id=? AND state='succeeded'", (task_id,)
                ),
            )
            trace = await runtime.traces.get("alice", task_id=task_id)
            assert trace["traceId"] == task_id

            steered = await client.post(
                f"/v1/tasks/{task_id}/steer",
                json={"requestKey": "rsi-standalone-steer", "revision": 1, "text": "Follow up"},
            )
            assert steered.status_code == 202
            await until(
                store,
                lambda db: row(
                    db,
                    "SELECT id FROM tasks WHERE id=? AND revision=2 AND state='succeeded'",
                    (task_id,),
                ),
            )
            trace_after = await runtime.traces.get("alice", task_id=task_id)
            assert trace_after["traceId"] == task_id
    finally:
        await runtime.close()


async def test_standalone_native_session_supports_blank_interactive_start(store, tmp_path):
    workdir = tmp_path / "worktree"
    workdir.mkdir()
    runtime = Runtime(store, ConversationModel())
    await runtime.start()
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            created = await client.post(
                "/v1/native-sessions",
                json={
                    "requestKey": "blank-native-1",
                    "title": "feat-demo",
                    "task": "",
                    "directory": str(workdir),
                },
            )
            assert created.status_code == 202
            receipt = created.json()["data"]
            session_id = receipt["session"][6:]
            task_id = receipt["taskId"]

            meta = (await client.get(f"/v1/native-sessions/{session_id}")).json()["data"]
            assert meta["directory"] == str(workdir)
            assert meta["taskState"] == "succeeded"
            convo = (await client.get(f"/v1/native-sessions/{session_id}/conversation")).json()[
                "data"
            ]
            assert convo["messages"] == []

            steered = await client.post(
                f"/v1/tasks/{task_id}/steer",
                json={"requestKey": "blank-native-first-msg", "revision": 1, "text": "Hello Roami"},
            )
            assert steered.status_code == 202
            await until(
                store,
                lambda db: row(
                    db,
                    "SELECT id FROM tasks WHERE id=? AND revision=2 AND state='succeeded'",
                    (task_id,),
                ),
            )
            convo_after = (
                await client.get(f"/v1/native-sessions/{session_id}/conversation")
            ).json()["data"]
            assert any(m["role"] == "assistant" for m in convo_after["messages"])
    finally:
        await runtime.close()


async def test_standalone_native_session_startup_prompt_expands_session_and_preserves_display_text(
    store, tmp_path
):
    seen_prompts = []

    class CaptureModel(ConversationModel):
        async def stream(self, messages, tools):
            if tools:
                seen_prompts.append(messages)
            async for event in super().stream(messages, tools):
                yield event

    workdir = tmp_path / "wt"
    workdir.mkdir()
    runtime = Runtime(store, CaptureModel())
    await runtime.start()
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            payload = {
                "requestKey": "startup-1",
                "title": "Fix login",
                "task": "Fix login",
                "directory": str(workdir),
                "startupPrompt": (
                    "# 任务：\n\n{{TASK}}\n\n# 开工准备：\n\n"
                    "当前会话 ID：`{{SESSION}}`\n"
                    "用 `roami session rename {{SESSION}} <name>` 改名。"
                ),
            }
            created = await client.post("/v1/native-sessions", json=payload)
            assert created.status_code == 202, created.text
            receipt = created.json()["data"]
            full_session = receipt["session"]
            session_id = full_session[6:]
            task_id = receipt["taskId"]

            # Idempotent retry with the same requestKey must succeed cleanly.
            retried = await client.post("/v1/native-sessions", json=payload)
            assert retried.status_code == 202, retried.text
            assert retried.json()["data"]["session"] == full_session

            await until(
                store,
                lambda db: row(
                    db, "SELECT id FROM tasks WHERE id=? AND state='succeeded'", (task_id,)
                ),
            )
            assert seen_prompts
            system_msgs = [m["content"] for m in seen_prompts[0] if m["role"] == "system"]
            assert not any(
                "回传 Main" in s or "task-execution" in s or "# 执行约定" in s for s in system_msgs
            )
            user_msgs = [m["content"] for m in seen_prompts[0] if m["role"] == "user"]
            assert len(user_msgs) == 1
            assert "# 任务：\n\nFix login" in user_msgs[0]
            assert f"roami session rename {full_session}" in user_msgs[0]
            assert "{{SESSION}}" not in user_msgs[0]
            assert "{{TASK}}" not in user_msgs[0]

            convo = (await client.get(f"/v1/native-sessions/{session_id}/conversation")).json()[
                "data"
            ]
            assert [m["content"]["text"] for m in convo["messages"] if m["role"] == "user"] == [
                user_msgs[0]
            ]
    finally:
        await runtime.close()


async def test_blank_standalone_native_session_injects_startup_prompt_once_on_first_turn(
    store, tmp_path
):
    seen_prompts = []

    class CaptureModel(ConversationModel):
        async def stream(self, messages, tools):
            if tools:
                seen_prompts.append(messages)
            async for event in super().stream(messages, tools):
                yield event

    workdir = tmp_path / "wt-blank"
    workdir.mkdir()
    runtime = Runtime(store, CaptureModel())
    await runtime.start()
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            payload = {
                "requestKey": "blank-startup-1",
                "title": "feat-blank",
                "task": "",
                "directory": str(workdir),
                "startupPrompt": (
                    "# 任务：\n\n{{TASK}}\n\n# 开工准备：\n\n"
                    "当前会话 ID：`{{SESSION}}`\n"
                    "用 `roami session rename {{SESSION}} <name>` 改名。"
                ),
            }
            created = await client.post("/v1/native-sessions", json=payload)
            assert created.status_code == 202, created.text
            receipt = created.json()["data"]
            full_session = receipt["session"]
            session_id = full_session[6:]
            task_id = receipt["taskId"]

            # Idempotent retry before first steer must not conflict with pendingStartupPrompt.
            retried = await client.post("/v1/native-sessions", json=payload)
            assert retried.status_code == 202, retried.text
            assert retried.json()["data"]["session"] == full_session

            convo = (await client.get(f"/v1/native-sessions/{session_id}/conversation")).json()[
                "data"
            ]
            assert convo["messages"] == []

            first = await client.post(
                f"/v1/tasks/{task_id}/steer",
                json={"requestKey": "blank-turn-1", "revision": 1, "text": "First task"},
            )
            assert first.status_code == 202, first.text
            await until(
                store,
                lambda db: row(
                    db,
                    "SELECT id FROM tasks WHERE id=? AND revision=2 AND state='succeeded'",
                    (task_id,),
                ),
            )
            first_users = [m["content"] for m in seen_prompts[0] if m["role"] == "user"]
            assert len(first_users) == 1
            assert "# 任务：\n\nFirst task" in first_users[0]
            assert f"roami session rename {full_session}" in first_users[0]

            second = await client.post(
                f"/v1/tasks/{task_id}/steer",
                json={"requestKey": "blank-turn-2", "revision": 2, "text": "Second follow-up"},
            )
            assert second.status_code == 202, second.text
            await until(
                store,
                lambda db: row(
                    db,
                    "SELECT id FROM tasks WHERE id=? AND revision=3 AND state='succeeded'",
                    (task_id,),
                ),
            )
            second_users = [m["content"] for m in seen_prompts[-1] if m["role"] == "user"]
            assert len(second_users) == 2
            assert second_users[1] == "Second follow-up"

            convo_after = (
                await client.get(f"/v1/native-sessions/{session_id}/conversation")
            ).json()["data"]
            assert [
                m["content"]["text"] for m in convo_after["messages"] if m["role"] == "user"
            ] == [first_users[0], "Second follow-up"]
    finally:
        await runtime.close()


async def test_workflow_selection_hint_does_not_repeat_after_first_tool_step(store, tmp_path):
    from roami_agent.protocol.models import ModelEvent

    seen_prompts = []

    class TwoStepModel(ConversationModel):
        async def stream(self, messages, tools):
            if not tools:
                async for event in super().stream(messages, tools):
                    yield event
                return
            seen_prompts.append(messages)
            if len(seen_prompts) == 1:
                yield ModelEvent(
                    "tool",
                    {
                        "id": "step-1",
                        "function": {"name": "tool_list", "arguments": '{"query": "arch"}'},
                    },
                )
            else:
                yield ModelEvent("text", "Done")

    workdir = tmp_path / "wt-skill"
    workdir.mkdir()
    runtime = Runtime(store, TwoStepModel())
    await runtime.capability_imports.save(
        "local",
        "skills",
        {
            "name": "mobile-only",
            "description": "Mobile app UI design only",
            "text": "Mobile UI steps",
            "files": {},
        },
    )
    await runtime.start()
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://test",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            created = await client.post(
                "/v1/native-sessions",
                json={
                    "requestKey": "no-repeat-skill-1",
                    "title": "Arch",
                    "task": "Draw architecture",
                    "directory": str(workdir),
                },
            )
            assert created.status_code == 202
            task_id = created.json()["data"]["taskId"]
            await until(
                store,
                lambda db: row(
                    db, "SELECT id FROM tasks WHERE id=? AND state='succeeded'", (task_id,)
                ),
            )
            assert len(seen_prompts) == 2
            marker = "Optional workflow selection for this request: "
            assert any(
                m["role"] == "system" and m["content"].startswith(marker) for m in seen_prompts[0]
            )
            assert not any(
                m["role"] == "system" and m["content"].startswith(marker) for m in seen_prompts[1]
            )
    finally:
        await runtime.close()
