import json

import pytest
from test_publication_author_scope import artifact_fixture
from test_publication_manifest import bundle
from test_swarm_coordination import coordination as coordination_fixture
from test_swarm_delegations import delegated_team as delegated_team_fixture

from roami_agent.protocol.errors import DomainError

coordination = coordination_fixture
delegated_team = delegated_team_fixture


async def prepared_command(value, tmp_path, extra_files=None):
    runtime, binding, scope, _ = await artifact_fixture(value)
    (tmp_path / "post.txt").write_bytes(b"Frozen post")
    definition = bundle(scope)
    for name, body in (extra_files or {}).items():
        (tmp_path / name).write_bytes(body)
        definition["files"].extend(bundle(scope, body, path=name)["files"])
    manifest = await runtime.artifacts.put(
        "alice",
        json.dumps(definition).encode(),
        name="manifest.json",
        mime_type="application/json",
        task_id=scope["taskId"],
        metadata={
            "kind": "deliverable",
            "runId": scope["runId"],
            "provisional": False,
            "sourceFile": str(tmp_path / "manifest.json"),
        },
    )
    await runtime.db.call(
        lambda db: db.execute(
            "UPDATE task_attempts SET result_json=? WHERE id=?",
            (json.dumps({"artifactRefs": [manifest]}), scope["runId"]),
        ),
        write=True,
    )
    await runtime.db.call(
        lambda db: db.execute(
            "INSERT OR REPLACE INTO events(conversation_id,task_id,event_key,kind,payload_json,created_ms) VALUES(?,?,?,?,?,?)",
            (
                binding["conversation"],
                scope["taskId"],
                "workspace:" + scope["runId"],
                "task.workspace_prepared",
                json.dumps({"workspace": {"directory": str(tmp_path)}}),
                1,
            ),
        ),
        write=True,
    )
    binding["originMessageId"] = await runtime.db.call(
        lambda db: db.execute(
            "SELECT source_message_id FROM swarm_goal_delegations WHERE id=?",
            (scope["delegationId"],),
        ).fetchone()[0]
    )
    binding["toolCallId"] = "prepare-publication"
    args = {
        **scope,
        "businessKey": "first-real-post",
        "channel": "x",
        "manifest": {"id": manifest["id"], "sha256": manifest["sha256"]},
        "content": {"body": "post.txt"},
    }
    return runtime, binding, args


async def invoke(runtime, binding, args):
    return await runtime.tools.invoke(
        {
            "function": {
                "name": "bash",
                "arguments": json.dumps(
                    {
                        "argv": [
                            "roami",
                            "swarm",
                            "publication",
                            "prepare",
                            "--input",
                            json.dumps(args),
                        ]
                    }
                ),
            }
        },
        "main",
        binding,
    )


@pytest.mark.parametrize("wrong_body", ["Frozen post", "project/run/post.txt"])
async def test_content_path_error_allows_original_main_to_correct_same_business_item(
    coordination, tmp_path, wrong_body
):
    runtime, binding, args = await prepared_command(coordination, tmp_path)
    with pytest.raises(DomainError, match="PUBLICATION_CONTENT_USE_RELATIVE_MANIFEST_FILE_PATH"):
        await invoke(runtime, binding, {**args, "content": {"body": wrong_body}})
    result = await invoke(runtime, {**binding, "toolCallId": "correct-path"}, args)
    assert result["state"] == "frozen"
    assert (
        await runtime.db.call(
            lambda db: db.execute("SELECT count(*) FROM swarm_publication_items").fetchone()[0]
        )
        == 1
    )


async def test_original_coordinated_main_can_freeze_via_registered_cli_without_publishing(
    coordination, tmp_path
):
    runtime, binding, args = await prepared_command(coordination, tmp_path)
    first = await invoke(runtime, binding, args)
    (tmp_path / "post.txt").write_bytes(b"Later draft")
    again = await invoke(runtime, {**binding, "toolCallId": "retry-publication"}, args)
    assert first == again and first["state"] == "frozen"
    assert first["publicationAuthorized"] is False
    assert first["artifacts"][0]["path"] == "post.txt"
    count = await runtime.db.call(
        lambda db: db.execute("SELECT count(*) FROM swarm_publication_versions").fetchone()[0]
    )
    assert count == 1


async def test_bilibili_prepare_freezes_srt_for_text_review(coordination, tmp_path):
    name = "subtitles.zh-CN.srt"
    subtitles = "1\n00:00:00,000 --> 00:00:01,000\n文件工作台\n".encode()
    runtime, binding, args = await prepared_command(coordination, tmp_path, {name: subtitles})
    result = await invoke(
        runtime,
        binding,
        {**args, "channel": "bilibili", "content": {**args["content"], "subtitles": name}},
    )
    assert result["state"] == "frozen" and result["publicationAuthorized"] is False
    artifact = next(row for row in result["artifacts"] if row["path"] == name)
    assert artifact["mimeType"] == "text/plain"
    assert (await runtime.artifacts.read("alice", artifact["id"]))[1] == subtitles


async def test_prepare_reports_unsupported_source_before_freezing_files(coordination, tmp_path):
    name = "captions.unsupported"
    runtime, binding, args = await prepared_command(coordination, tmp_path, {name: b"captions"})
    with pytest.raises(DomainError, match="PUBLICATION_SOURCE_TYPE_UNSUPPORTED"):
        await invoke(runtime, binding, {**args, "content": {**args["content"], "subtitles": name}})
    count = await runtime.db.call(
        lambda db: db.execute("SELECT count(*) FROM swarm_publication_source_files").fetchone()[0]
    )
    assert count == 0


@pytest.mark.parametrize("fault", ["projectId", "delegationId", "memberId", "swarmId", "runId"])
async def test_cli_cannot_freeze_another_project_goal_member_or_run(coordination, tmp_path, fault):
    runtime, binding, args = await prepared_command(coordination, tmp_path)
    args[fault] = "another"
    with pytest.raises(DomainError):
        await invoke(runtime, binding, args)
    count = await runtime.db.call(
        lambda db: db.execute("SELECT count(*) FROM swarm_publication_versions").fetchone()[0]
    )
    assert count == 0
