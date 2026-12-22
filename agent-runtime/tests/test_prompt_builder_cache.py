"""System prompt prefix stays stable across minutes and dynamic task state for prompt caching."""

from test_runtime import ConversationModel

from roami_agent.app import Runtime
from roami_agent.context.prompt_builder import PromptBuilder
from roami_agent.server.configuration import MAIN_INSTRUCTIONS
from roami_agent.storage.database import row


def test_main_instructions_stays_within_length_budget():
    assert len(MAIN_INSTRUCTIONS) <= 4500


async def test_system_prefix_is_stable_across_minutes_and_dynamic_task_context(store):
    runtime = Runtime(store, ConversationModel())
    try:
        conversation = await runtime.conversations.create("alice")
        receipt = await runtime.conversations.accept(
            "alice", conversation["id"], "turn-1", "Hello there"
        )
        turn = await store.call(
            lambda db: row(db, "SELECT * FROM turns WHERE id=?", (receipt["turnId"],))
        )
        turn["owner_id"] = "alice"
        builder = PromptBuilder(store, runtime.context, runtime.settings)

        base_ms = turn["created_ms"] - (turn["created_ms"] % 60_000)
        t1 = {**turn, "created_ms": base_ms}
        plan1, prompt1 = await builder.build(t1, "Stable base instructions.", [], None)

        await runtime.tasks.create(
            "alice", conversation["id"], "Background task", key="bg-1", record_intent=True
        )
        receipt2 = await runtime.conversations.accept(
            "alice", conversation["id"], "turn-2", "Check again"
        )
        turn2 = await store.call(
            lambda db: row(db, "SELECT * FROM turns WHERE id=?", (receipt2["turnId"],))
        )
        turn2["owner_id"] = "alice"
        t2 = {**turn2, "created_ms": base_ms + 120_000}
        plan2, prompt2 = await builder.build(t2, "Stable base instructions.", [], None)

        assert prompt1[0]["role"] == "system"
        assert prompt1[0]["content"] == prompt2[0]["content"]
        assert "Request UTC:" not in prompt1[0]["content"]
        assert "Recent tracked tasks" not in prompt2[0]["content"]
        assert "Unfinished tracked work" not in prompt2[0]["content"]

        turn_block1 = prompt1[1 + plan1["currentTurnStart"]]
        turn_block2 = prompt2[1 + plan2["currentTurnStart"]]
        assert turn_block1["role"] == "system"
        assert turn_block1["content"].startswith("Current request boundary:")
        assert "Request UTC:" in turn_block1["content"]
        assert "Request UTC:" in turn_block2["content"]
        assert turn_block1["content"] != turn_block2["content"]
        assert "Recent tracked tasks" in turn_block2["content"]

        # Merged into one deduplicated system block at currentTurnStart instead of two overlapping blocks.
        system_blocks_around_turn = [
            m
            for m in prompt1[1:]
            if m["role"] == "system"
            and (
                m["content"].startswith("Current request boundary:")
                or m["content"].startswith("Response contract")
            )
        ]
        assert len(system_blocks_around_turn) == 1
    finally:
        await runtime.close()


async def test_completion_and_active_work_keep_system_prefix_stable(store):
    runtime = Runtime(store, ConversationModel())
    try:
        conversation = await runtime.conversations.create("alice")
        task = await runtime.tasks.create(
            "alice", conversation["id"], "Generate report", key="comp-1", record_intent=True
        )
        receipt = await runtime.conversations.accept(
            "alice", conversation["id"], "turn-comp", "Report status"
        )
        turn = await store.call(
            lambda db: row(db, "SELECT * FROM turns WHERE id=?", (receipt["turnId"],))
        )
        turn["owner_id"] = "alice"
        builder = PromptBuilder(store, runtime.context, runtime.settings)

        completion = {
            "taskId": task["id"],
            "taskRevision": 1,
            "state": "queued",
            "result": {"state": "succeeded", "summary": "Report ready"},
        }
        base_ms = turn["created_ms"] - (turn["created_ms"] % 60_000)
        plan_c1, prompt_c1 = await builder.build(
            {**turn, "created_ms": base_ms}, "Stable base instructions.", [], completion
        )
        _plan_c2, prompt_c2 = await builder.build(
            {**turn, "created_ms": base_ms + 120_000}, "Stable base instructions.", [], completion
        )
        assert prompt_c1[0]["content"] == prompt_c2[0]["content"]
        assert prompt_c1[0]["content"].startswith("Stable base instructions.")
        assert "Request UTC:" not in prompt_c1[0]["content"]
        assert "Unfinished tracked work" not in prompt_c1[0]["content"]
        utc_messages = [
            m for m in prompt_c1[1:] if m["role"] == "system" and "Request UTC:" in m["content"]
        ]
        assert len(utc_messages) == 1
        assert prompt_c1[1 + plan_c1["currentTurnStart"]] is utc_messages[0]

        # Simulate compacted working brief so active_work is injected into the turn context, not prompt[0].
        original_project = runtime.context.project

        async def project_with_brief(*args, **kwargs):
            projected = await original_project(*args, **kwargs)
            return {**projected, "workingBriefId": "brief-1"}

        runtime.context.project = project_with_brief
        plan_aw, prompt_aw = await builder.build(
            {**turn, "created_ms": base_ms + 180_000}, "Stable base instructions.", [], None
        )
        assert prompt_aw[0]["content"] == prompt_c1[0]["content"]
        assert "Request UTC:" not in prompt_aw[0]["content"]
        assert "Unfinished tracked work" not in prompt_aw[0]["content"]
        turn_block_aw = prompt_aw[1 + plan_aw["currentTurnStart"]]
        assert "Unfinished tracked work" in turn_block_aw["content"]
        assert "Request UTC:" in turn_block_aw["content"]
        assert (
            sum(
                1 for m in prompt_aw[1:] if m["role"] == "system" and "Request UTC:" in m["content"]
            )
            == 1
        )
    finally:
        await runtime.close()
