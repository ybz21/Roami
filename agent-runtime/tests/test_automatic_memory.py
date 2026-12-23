import json

import pytest
from test_runtime import ConversationModel, until

from roami_agent.app import Runtime
from roami_agent.context.prompt_builder import PromptBuilder
from roami_agent.conversation.transcript import Conversations
from roami_agent.memory.intake import direct_user_preference
from roami_agent.memory.preference import commit_extracted_memory
from roami_agent.memory.records import Memories
from roami_agent.memory.writer import source_snapshot
from roami_agent.observability.prompt_manifests import PromptManifests
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.memory import MemoryProposal
from roami_agent.protocol.models import ModelEvent
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import row, rows


async def test_remember_request_persists_before_reply_and_is_idempotent(store):
    conversations = Conversations(store)
    c = await conversations.create("alice")
    text = "帮我记下，以后优先用codex创建任务"
    first = await conversations.accept("alice", c["id"], "remember", text)
    again = await conversations.accept("alice", c["id"], "remember", text)
    memory = Memories(store)
    hits = await memory.search("alice", "codex", conversation_id=c["id"])
    assert len(hits) == 1 and hits[0]["state"] == "active"
    assert hits[0]["body"] == "以后优先用codex创建任务"
    assert hits[0]["sourceRefs"][0]["message_id"] == first["messageId"]
    assert again["messageId"] == first["messageId"] and again["reused"]
    assert not await memory.search("bob", "codex")
    await memory.forget("alice", hits[0]["id"], forget_sources=False)
    await conversations.accept("alice", c["id"], "remember", text)
    assert not await memory.search("alice", "codex")


@pytest.mark.parametrize(
    "text",
    [
        "你还记得 codex 吗？",
        "请不要记住这个",
        "记住了吗？",
        "例如：“记住优先用codex”",
        "Remember that?",
        "帮我记下？",
    ],
)
async def test_questions_negations_and_examples_do_not_activate(store, text):
    conversations = Conversations(store)
    c = await conversations.create("alice")
    await conversations.accept("alice", c["id"], "one", text)
    assert not await Memories(store).search("alice")


def test_proposal_requires_verbatim_user_source_not_assistant_or_fabrication():
    args = {
        "title": "执行器偏好",
        "body": "以后优先用 Codex",
        "kind": "preference",
        "sourceIds": ["user"],
        "evidenceQuote": "以后优先用 Codex",
    }
    source = {
        "id": "user",
        "role": "user",
        "content_json": json.dumps({"text": "以后优先用 Codex"}),
    }
    assert direct_user_preference(MemoryProposal(**args), [source])
    assert not direct_user_preference(MemoryProposal(**args), [dict(source, role="assistant")])
    assert not direct_user_preference(MemoryProposal(**dict(args, body="以后用 Claude")), [source])
    assert not direct_user_preference(MemoryProposal(**dict(args, evidenceQuote=None)), [source])


class DirectPreferenceModel:
    model = "direct-user-preference-fixture"

    async def stream(self, messages, tools):
        sources = json.loads(messages[-1]["content"])
        source = next(source for source in sources if source["role"] == "user")
        quote = json.loads(source["content"])["text"]
        yield ModelEvent(
            "text",
            json.dumps(
                {
                    "memories": [
                        {
                            "title": "任务执行器偏好",
                            "body": quote,
                            "kind": "preference",
                            "sourceIds": [source["id"]],
                            "evidenceQuote": quote,
                        }
                    ]
                }
            ),
        )


async def test_automatic_extraction_and_recall_without_memory_tool_call(store):
    runtime = Runtime(store, ConversationModel(), memory_model=DirectPreferenceModel())
    await runtime.start()
    try:
        c = await runtime.conversations.create("alice")
        await runtime.chat.submit("alice", c["id"], "preference", "以后优先用 Codex 创建任务")
        await until(
            store,
            lambda db: row(
                db, "SELECT * FROM memory_records WHERE state='active' AND kind='preference'"
            ),
        )
        memory = await store.call(
            lambda db: row(
                db, "SELECT * FROM memory_records WHERE state='active' AND kind='preference'"
            )
        )
        assert memory["body"] == "以后优先用 Codex 创建任务"
        receipt = await runtime.conversations.accept("alice", c["id"], "next", "开始处理下一个需求")
        turn = await store.call(
            lambda db: row(db, "SELECT * FROM turns WHERE id=?", (receipt["turnId"],))
        )
        turn["owner_id"] = "alice"
        builder = PromptBuilder(store, runtime.context, runtime.settings, memory=runtime.memory)
        plan, prompt = await builder.build(turn, "", [], None)
        assert any(
            "Automatically recalled" in item.get("content", "") and "Codex" in item["content"]
            for item in prompt
        )
        assert plan["memoryEvidence"] == [
            {"memoryId": memory["id"], "revision": memory["revision"]}
        ]
        assert not await store.call(
            lambda db: row(
                db, "SELECT id FROM tool_calls WHERE tool_name IN ('memory_get','memory_search')"
            )
        )
        await PromptManifests(store).record(turn, 1, "fixture", "hash", plan, [], "main")
        await store.call(lambda db: assert_context_admitted(db, turn))
        await runtime.memory.forget("alice", memory["id"], forget_sources=False)
        with pytest.raises(DomainError, match="CONTEXT_SOURCE_FORGOTTEN"):
            await store.call(lambda db: assert_context_admitted(db, turn))
        _, prompt = await builder.build(turn, "", [], None)
        assert not any("Automatically recalled" in item.get("content", "") for item in prompt)
    finally:
        await runtime.close()


async def test_forget_traces_automatically_recalled_memories(store):
    runtime = Runtime(store, ConversationModel())
    c = await runtime.conversations.create("alice")
    await runtime.conversations.accept("alice", c["id"], "remember", "记住，以后优先用 Codex")
    memory = (await runtime.memory.search("alice", "Codex"))[0]
    await runtime.start()
    try:
        receipt = await runtime.chat.submit("alice", c["id"], "next", "处理下一件事")
        await until(
            store,
            lambda db: row(
                db, "SELECT id FROM turns WHERE id=? AND state='completed'", (receipt["turnId"],)
            ),
        )
        await runtime.memory.forget("alice", memory["id"])
        omitted = await store.call(
            lambda db: rows(
                db,
                "SELECT o.message_id FROM context_omissions o JOIN messages m ON m.id=o.message_id WHERE m.turn_id=?",
                (receipt["turnId"],),
            )
        )
        assert omitted
        plan = await runtime.context.project("alice", c["id"])
        assert not any(
            "Automatically recalled" in item.get("content", "") for item in plan["messages"]
        )
    finally:
        await runtime.close()


async def test_late_automatic_preference_cannot_override_newer_user_source(store):
    from roami_agent.memory.writer import commit_memory

    conversations = Conversations(store)
    c = await conversations.create("alice")
    old = await conversations.accept("alice", c["id"], "old", "优先用 Claude")
    new = await conversations.accept("alice", c["id"], "new", "改成优先用 Codex")

    def write(db):
        db.execute("UPDATE messages SET created_ms=1 WHERE id=?", (old["messageId"],))
        db.execute("UPDATE messages SET created_ms=2 WHERE id=?", (new["messageId"],))
        current = commit_memory(
            db,
            "alice",
            "任务执行器",
            "优先用 Codex",
            [new["messageId"]],
            kind="preference",
            conversation_id=c["id"],
            confirmed=True,
        )
        late = commit_memory(
            db,
            "alice",
            "任务执行器",
            "优先用 Claude",
            [old["messageId"]],
            kind="preference",
            conversation_id=c["id"],
            confirmed=True,
            automatic=True,
        )
        return current, late

    current, late = await store.call(write, write=True)
    assert late["state"] == "conflict"
    assert (await Memories(store).get("alice", current["id"]))["body"] == "优先用 Codex"


class UserScopePreferenceModel:
    model = "user-scope-preference-fixture"

    def __init__(self, scope="user_preference", direct=True, strip_request=False):
        self.scope, self.direct, self.strip_request = scope, direct, strip_request

    async def stream(self, messages, tools):
        source = next(
            item for item in json.loads(messages[-1]["content"]) if item["role"] == "user"
        )
        quote = json.loads(source["content"])["text"]
        if self.strip_request:
            quote = quote.split("：", 1)[-1]
        yield ModelEvent(
            "text",
            json.dumps(
                {
                    "memories": [
                        {
                            "title": "用户报告偏好",
                            "body": quote,
                            "kind": "preference",
                            "sourceIds": [source["id"]],
                            "proposedScope": self.scope,
                            **({"evidenceQuote": quote} if self.direct else {}),
                        }
                    ]
                }
            ),
        )


@pytest.mark.parametrize("scope", ["source", "user_preference"])
@pytest.mark.parametrize("strip_request", [False, True])
async def test_explicit_preference_extraction_keeps_one_active_memory(store, scope, strip_request):
    runtime = Runtime(
        store,
        ConversationModel(),
        memory_model=UserScopePreferenceModel(scope, strip_request=strip_request),
    )
    conversation = await runtime.conversations.create("alice")
    receipt = await runtime.conversations.accept(
        "alice", conversation["id"], "remember", "帮我记住：以后分配复杂任务，首选codex"
    )
    original = (await runtime.memory.search("alice", "codex"))[0]
    await runtime.start()
    try:
        await until(
            store,
            lambda db: row(db, "SELECT id FROM jobs WHERE kind='memory.extract' AND state='done'"),
        )
        catalog = await runtime.memory.catalog.list("alice", kind="preference")
        assert catalog["total"] == 1
        memory = catalog["items"][0]
        assert memory["conversation_id"] == (
            None if scope == "user_preference" else conversation["id"]
        )
        assert (await runtime.memory.evidence("alice", memory["id"]))[0]["messageId"] == receipt[
            "messageId"
        ]
        assert len(await runtime.memory.search("alice", "codex")) == 1
        if scope == "source":
            assert memory["id"] == original["id"]
        else:
            historical = await store.call(
                lambda db: row(db, "SELECT state FROM memory_records WHERE id=?", (original["id"],))
            )
            assert historical["state"] == "superseded"
        await runtime.memory.forget("alice", memory["id"], forget_sources=False)
        assert not await runtime.memory.search("alice", "codex")
    finally:
        await runtime.close()


@pytest.mark.parametrize(
    "proposed_scope,direct",
    [("source", True), ("user_preference", True), ("user_preference", False)],
)
async def test_personal_preference_scope_requires_direct_source_and_forgetting_invalidates_promotion(
    store, proposed_scope, direct
):
    runtime = Runtime(
        store, ConversationModel(), memory_model=UserScopePreferenceModel(proposed_scope, direct)
    )
    await runtime.start()
    try:
        first = await runtime.conversations.create("alice")
        await runtime.chat.submit(
            "alice",
            first["id"],
            "remember-personal",
            "帮我记住：我的报告偏好编号是 oak-8372，默认简洁。",
        )
        await until(
            store,
            lambda db: row(db, "SELECT id FROM jobs WHERE kind='memory.extract' AND state='done'"),
        )
        records = await store.call(
            lambda db: rows(
                db,
                "SELECT * FROM memory_records WHERE owner_id='alice' AND conversation_id IS NULL AND state='active'",
            )
        )
        assert bool(records) is (proposed_scope == "user_preference" and direct)
        second = await runtime.conversations.create("alice")
        receipt = await runtime.conversations.accept(
            "alice", second["id"], "recall", "沿用我的报告偏好"
        )
        turn = await store.call(
            lambda db: row(db, "SELECT * FROM turns WHERE id=?", (receipt["turnId"],))
        )
        turn["owner_id"] = "alice"
        builder = PromptBuilder(store, runtime.context, runtime.settings, memory=runtime.memory)
        plan, prompt = await builder.build(turn, "", [], None)
        assert bool(plan["memoryEvidence"]) is bool(records)
        if records:
            assert "oak-8372" in json.dumps(prompt)
            assert not await runtime.memory.search("bob", "oak-8372")
            local = await store.call(
                lambda db: row(
                    db,
                    "SELECT id FROM memory_records WHERE conversation_id=? AND state='superseded' ORDER BY created_ms LIMIT 1",
                    (first["id"],),
                )
            )
            await runtime.memory.forget("alice", local["id"], forget_sources=False)
            plan, _ = await builder.build(turn, "", [], None)
            assert not plan["memoryEvidence"]
    finally:
        await runtime.close()


async def test_task_preference_cannot_be_promoted_to_user_scope(store):
    runtime = Runtime(store, ConversationModel(), memory_model=UserScopePreferenceModel())
    await runtime.start()
    try:
        conversation = await runtime.conversations.create("alice")
        task = await runtime.tasks.create(
            "alice",
            conversation["id"],
            "这个任务的报告用 local-scope-4821 格式",
            key="scoped-preference",
            record_intent=True,
        )
        await until(
            store,
            lambda db: row(
                db,
                "SELECT id FROM memory_records WHERE task_id=? AND state='active'",
                (task["id"],),
            ),
        )
        assert not await store.call(
            lambda db: row(
                db, "SELECT id FROM memory_records WHERE conversation_id IS NULL AND state='active'"
            )
        )
    finally:
        await runtime.close()


async def test_forgetting_user_preference_excludes_other_records_of_original_source(store):
    runtime = Runtime(store, ConversationModel(), memory_model=UserScopePreferenceModel())
    await runtime.start()
    try:
        conversation = await runtime.conversations.create("alice")
        await runtime.chat.submit(
            "alice", conversation["id"], "personal-source", "记住：我的偏好编号是 pine-3571"
        )
        await until(
            store,
            lambda db: row(
                db, "SELECT id FROM memory_records WHERE conversation_id IS NULL AND state='active'"
            ),
        )
        records = await runtime.memory.search("alice", "pine-3571")
        global_record = next(item for item in records if item["conversation_id"] is None)
        assert len(records) == 1
        local_record = await store.call(
            lambda db: row(
                db,
                "SELECT id FROM memory_records WHERE conversation_id=? AND state='superseded'",
                (conversation["id"],),
            )
        )
        await runtime.memory.forget("alice", global_record["id"])
        assert not await runtime.memory.search("alice", "pine-3571")
        assert (await runtime.memory.catalog.list("alice", query="pine-3571"))["total"] == 0
        with pytest.raises(DomainError, match="MEMORY_NOT_FOUND"):
            await runtime.memory.get("alice", local_record["id"])
    finally:
        await runtime.close()


async def test_reextraction_reuses_promoted_preference_and_retires_legacy_duplicate(store):
    conversations, memory = Conversations(store), Memories(store)
    conversation = await conversations.create("alice")
    text = "帮我记下，以后分配复杂任务，首选codex"
    receipt = await conversations.accept("alice", conversation["id"], "remember", text)
    local = (await memory.search("alice", "codex"))[0]
    promoted = await memory.save(
        "alice", "复杂任务首选 Codex", text, receipt["messageId"], kind="preference"
    )

    def extract(db, scope):
        source = source_snapshot(db, "alice", receipt["messageId"])
        return commit_extracted_memory(
            db,
            "alice",
            MemoryProposal(
                title="另一种标题",
                body="以后分配复杂任务，首选codex",
                kind="preference",
                sourceIds=[source["id"]],
                evidenceQuote="以后分配复杂任务，首选codex",
                proposedScope=scope,
            ),
            [source],
            {"conversation_id": conversation["id"], "project_id": None, "task_id": None},
            {source["id"]: source["sha256"]},
            None,
        )

    for scope in ("user_preference", "source", "user_preference"):
        assert (await store.call(lambda db, scope=scope: extract(db, scope), write=True))[
            "id"
        ] == promoted["id"]
        assert (await memory.catalog.list("alice", kind="preference"))["total"] == 1
    assert (
        await store.call(lambda db: db.execute("SELECT COUNT(*) FROM memory_records").fetchone()[0])
        == 2
    )
    await memory.forget("alice", local["id"], forget_sources=False)
    assert not await memory.search("alice", "codex")


@pytest.mark.parametrize("different", ["body", "source", "project"])
async def test_preference_reconciliation_preserves_distinct_content_sources_and_scopes(
    store, different
):
    conversations, memory = Conversations(store), Memories(store)
    conversation = await conversations.create("alice")
    text = "记住：以后复杂任务优先 Codex，简单任务优先 Claude"
    first = await conversations.accept("alice", conversation["id"], "first", text)
    source_id = first["messageId"]
    if different == "source":
        second = await conversations.accept("alice", conversation["id"], "second", text)
        source_id = second["messageId"]
    body = "简单任务优先 Claude" if different == "body" else text

    def extract(db):
        source = source_snapshot(db, "alice", source_id)
        return commit_extracted_memory(
            db,
            "alice",
            MemoryProposal(
                title="独立偏好",
                body=body,
                kind="preference",
                sourceIds=[source_id],
                evidenceQuote=body,
                proposedScope="user_preference",
            ),
            [source],
            {
                "conversation_id": conversation["id"],
                "project_id": "project" if different == "project" else None,
                "task_id": None,
            },
            {source_id: source["sha256"]},
            None,
        )

    extracted = await store.call(extract, write=True)
    assert (await memory.catalog.list("alice", kind="preference"))["total"] == 2
    if different == "project":
        assert extracted["project_id"] == "project"
        assert extracted["conversation_id"] == conversation["id"]


@pytest.mark.parametrize("difference", [None, "body", "source", "project", "expired"])
async def test_startup_reconciles_only_equivalent_legacy_promotions(store, difference):
    runtime = Runtime(store, ConversationModel())
    conversation = await runtime.conversations.create("alice")
    body = "以后分配复杂任务，首选codex"
    text = "帮我记下，" + body
    receipt = await runtime.conversations.accept("alice", conversation["id"], "first", text)
    local = (await runtime.memory.search("alice", "codex"))[0]
    if difference == "project":
        local = await runtime.memory.save(
            "alice",
            "项目执行偏好",
            body,
            receipt["messageId"],
            kind="preference",
            conversation_id=conversation["id"],
            project_id="project",
        )
    source_id = receipt["messageId"]
    if difference == "source":
        other = await runtime.conversations.accept("alice", conversation["id"], "second", body)
        source_id = other["messageId"]
    promoted = await runtime.memory.save(
        "alice",
        "复杂任务首选 Codex",
        "首选codex" if difference == "body" else text,
        source_id,
        kind="preference",
    )

    def seed(db):
        db.execute("INSERT INTO memory_edges VALUES(?,?)", (local["id"], promoted["id"]))
        if difference == "expired":
            db.execute("UPDATE memory_records SET expires_ms=1 WHERE id=?", (promoted["id"],))

    await store.call(seed, write=True)
    await runtime.memory_jobs.recover()
    await runtime.memory_jobs.recover()
    state = await store.call(
        lambda db: row(db, "SELECT state FROM memory_records WHERE id=?", (local["id"],))
    )
    assert state["state"] == ("superseded" if difference is None else "active")
    if difference != "expired":
        assert (await runtime.memory.get("alice", promoted["id"]))["id"] == promoted["id"]
    if difference is None:
        assert (await runtime.memory.catalog.list("alice", kind="preference"))["total"] == 1
        await runtime.memory.forget("alice", local["id"], forget_sources=False)
        assert not await runtime.memory.search("alice", "codex")


class RejectedMemoryRoute:
    model = "existing-main"

    async def stream(self, messages, tools):
        if messages:
            raise DomainError("MODEL_HTTP_403", 502)
        yield


async def test_memory_extraction_uses_current_worker_after_stale_route_and_alerts_once(store):
    runtime = Runtime(
        store,
        ConversationModel(),
        worker_model=DirectPreferenceModel(),
        memory_model=RejectedMemoryRoute(),
    )
    await runtime.start()
    try:
        conversation = await runtime.conversations.create("alice")
        for index in range(2):
            turn = await runtime.chat.submit(
                "alice", conversation["id"], f"route-fallback-{index}", "以后优先用 Codex 创建任务"
            )

            def extraction(db, turn_id=turn["turnId"]):
                return row(
                    db,
                    "SELECT j.payload_json FROM jobs j JOIN events e ON e.id=j.aggregate_id "
                    "WHERE j.kind='memory.extract' AND j.state='done' AND e.turn_id=?",
                    (turn_id,),
                )

            await until(store, extraction)
            result = json.loads((await store.call(extraction))["payload_json"])
            assert result["model"] == DirectPreferenceModel.model
            assert result["fallbackFromError"] == "MODEL_HTTP_403"

        notices = await store.call(
            lambda db: rows(
                db,
                "SELECT kind,message_id,payload_json FROM events WHERE conversation_id=? "
                "AND json_extract(payload_json,'$.source')='background_health'",
                (conversation["id"],),
            )
        )
        assert len(notices) == 1
        assert notices[0]["kind"] == "notification.system"
        assert notices[0]["message_id"] is None
        assert json.loads(notices[0]["payload_json"])["priority"] == "attention"
    finally:
        await runtime.close()


async def test_memory_failures_alert_in_inbox_without_changing_chat(store):
    class MemoryModel:
        model = "memory"
        response = "invalid JSON"

        async def stream(self, messages, tools):
            yield ModelEvent("text", self.response)

    model = MemoryModel()
    runtime = Runtime(store, ConversationModel(), memory_model=model)
    await runtime.start()
    try:
        cid = (await runtime.conversations.create("alice"))["id"]
        for index, (outcome, notice_count) in enumerate(
            [("failed", 0), ("failed", 1), ("failed", 1), ("done", 1), ("failed", 1), ("failed", 2)]
        ):
            model.response = '{"memories":[]}' if outcome == "done" else "invalid JSON"
            prompt = f"Remember facts from note {index}"
            turn = await runtime.chat.submit("alice", cid, f"health-{index}", prompt)
            await until(
                store,
                lambda db, state=outcome, turn_id=turn["turnId"]: row(
                    db,
                    "SELECT j.id FROM jobs j JOIN events e ON e.id=j.aggregate_id "
                    "WHERE j.kind='memory.extract' AND j.state=? AND e.turn_id=?",
                    (state, turn_id),
                ),
            )
            messages = (await runtime.conversations.messages("alice", cid))["messages"]
            assert [item["role"] for item in messages] == ["user", "assistant"] * (index + 1)
            assert messages[-1]["content"]["text"] == "Answer: " + prompt
            notices = (await runtime.notifications.page("alice", conversation_id=cid))["items"]
            alerts = [item for item in notices if item["priority"] == "attention"]
            assert len(alerts) == notice_count
            assert all(
                alert["message_id"] is None and "MEMORY_EXTRACTION_FAILED" in alert["summary"]
                for alert in alerts
            )
    finally:
        await runtime.close()
