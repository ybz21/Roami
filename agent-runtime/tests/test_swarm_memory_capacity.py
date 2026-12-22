import hashlib

import pytest
from test_runtime import ConversationModel

from roami_agent.app import Runtime
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.swarm_memory import MEMORY_LIMIT_BYTES
from roami_agent.storage.swarm_memory import digest
from roami_okr.swarm_memory import from_project


def test_memory_capacity_counts_utf8_bytes_not_characters():
    content = "已验证的团队知识" * 2000
    result = from_project(
        {
            "projectFiles": {
                "teamMemory": content,
                "teamMemorySha256": hashlib.sha256(content.encode()).hexdigest(),
            }
        }
    )
    assert result["sizeBytes"] == len(content.encode()) > len(content)
    assert result["limitBytes"] == 65536
    assert result["content"] == content


def test_project_memory_validates_utf8_and_byte_ceiling():
    content = "例" * (MEMORY_LIMIT_BYTES // 3) + "x"
    files = {"teamMemory": content, "teamMemorySha256": digest(content)}
    assert from_project({"projectFiles": files})["sizeBytes"] == MEMORY_LIMIT_BYTES
    for invalid in (content + "x", "\ud800"):
        files["teamMemory"] = invalid
        with pytest.raises(DomainError, match="SWARM_PROJECT_MEMORY_UNAVAILABLE"):
            from_project({"projectFiles": files})


def test_project_memory_uses_host_team_memory_path():
    content = "team knowledge"
    result = from_project(
        {
            "projectFiles": {
                "teamMemory": content,
                "teamMemorySha256": digest(content),
                "teamMemoryFile": ".roami/teams/blue/MEMORY.md",
            }
        }
    )
    assert result["source"] == ".roami/teams/blue/MEMORY.md"


async def test_swarm_memory_write_uses_full_byte_budget(store):
    runtime = Runtime(store, ConversationModel())
    try:
        swarm = await runtime.swarms.create(
            "alice", {"name": "Team", "goal": "Verify memory", "commandKey": "memory"}
        )
        content = "例" * (MEMORY_LIMIT_BYTES // 3) + "x"
        spec = {"content": content, "expectedSha256": digest("")}
        result = await runtime.swarms.memory_write("alice", swarm["id"], spec)
        assert result["content"] == content
        for invalid in (content + "x", "\ud800"):
            with pytest.raises(DomainError, match="INVALID_SWARM_MEMORY"):
                await runtime.swarms.memory_write(
                    "alice", swarm["id"], {"content": invalid, "expectedSha256": result["sha256"]}
                )
    finally:
        await runtime.close()
