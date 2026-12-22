"""System prompt prefix stays stable across minutes and dynamic task state for prompt caching."""

from test_runtime import ConversationModel

from roami_agent.app import Runtime
from roami_agent.context.prompt_builder import PromptBuilder
from roami_agent.storage.database import row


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
