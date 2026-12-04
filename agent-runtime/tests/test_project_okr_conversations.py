import asyncio
import hashlib
import json

import httpx
import pytest
from test_runtime import ConversationModel

from roami_agent.coordinator.main import open_main
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.tool_arguments import ToolArgumentsError
from roami_agent.server.http import create_app as create_agent_app
from roami_agent.storage.database import row
from roami_okr.project import registered_project
from roami_okr.runtime import Runtime, create_app


@pytest.fixture
async def project_runtime(store, monkeypatch):
    calls = []
    state = {"workspace": None}

    async def execute(argv, **kwargs):
        calls.append((argv, kwargs))
        if argv[1:3] == ["project", "show"]:
            data = {"key": argv[3]}
        elif argv[3] == "show":
            data = state["workspace"]
        else:
            body = json.loads(kwargs["input_data"])
            if body["revision"] != (state["workspace"] or {}).get("revision", 0):
                return {"exitCode": 1, "stdout": '{"error":"OKR_CONFLICT"}'}
            data = {**body, "revision": body["revision"] + 1, "projectId": argv[4]}
            state["workspace"] = data
        return {"exitCode": 0, "stdout": json.dumps({"data": data})}

    monkeypatch.setattr("roami_okr.project.execute", execute)
    runtime = Runtime(store, ConversationModel())
    try:
        yield runtime, calls, state
    finally:
        await runtime.close()


async def create_goal(runtime, project="registered", key="goal"):
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        return await client.post(
            "/v1/conversations",
            json={"projectId": project, "title": "Goal discussion", "requestKey": key},
        )


async def legacy_team(runtime, leader, project, name="Existing team"):
    sid = "sw-" + identity()
    await runtime.db.call(
        lambda db: db.execute(
            "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,created_ms,updated_ms) VALUES(?,'alice',?,?,'Original goal',?,1,1)",
            (sid, name, leader["id"], json.dumps({"kind": "project", "projectId": project})),
        ),
        write=True,
    )
    return {"id": sid}


async def test_goal_discussion_binds_registered_project_independently_and_idempotently(
    project_runtime, store
):
    runtime, calls, _ = project_runtime
    result = await create_goal(runtime)
    assert result.status_code == 201, result.text
    cid = result.json()["data"]["id"]
    assert cid != (await runtime.conversations.main("alice"))["id"]
    binding = await store.call(
        lambda db: row(db, "SELECT * FROM project_conversations WHERE conversation_id=?", (cid,))
    )
    assert binding["project_id"] == "registered" and binding["owner_id"] == "alice"
    assert (await create_goal(runtime)).json()["data"]["id"] == cid
    assert (await create_goal(runtime, project="another-project")).status_code == 409
    assert calls[0][0] == ["roami", "project", "show", "registered", "--identity", "--json"]


async def test_base_http_intake_handles_chat_without_project_operations(project_runtime):
    runtime, calls, _ = project_runtime
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_agent_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        created = await client.post("/v1/conversations", json={"title": "Ordinary chat"})
        assert created.status_code == 201
        cid = created.json()["data"]["id"]
        path = f"/v1/conversations/{cid}/messages"
        accepted = await client.post(path, json={"text": "Hello", "requestKey": "hello"})
        assert accepted.status_code == 202
        assert (
            await client.post("/v1/conversations", json={"projectId": "registered"})
        ).status_code == 422
        assert (
            await client.post(path, json={"text": "Edit", "requestKey": "edit", "okrContext": {}})
        ).status_code == 422
        assert (await client.post(f"/v1/conversations/{cid}/wake", json={})).status_code == 404
        assert not calls


async def test_only_project_http_advertises_mounted_project_features(project_runtime):
    runtime, _, _ = project_runtime
    project_features = {
        "projectOkr",
        "projectOkrMain",
        "projectMainExecution",
        "okrMessageContext",
        "projectMainWake",
        "projectGoalDailyWake",
    }
    for factory, expected in ((create_agent_app, set()), (create_app, project_features)):
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=factory(runtime)),
            base_url="http://agent",
            headers={"X-Roami-Owner": "alice"},
        ) as client:
            response = await client.get("/v1/status")
            assert response.status_code == 200
            status = response.json()["data"]
            assert project_features & status.keys() == expected
            assert all(status[key] is True for key in expected)
            assert status["conversationIdentity"] is True
            assert status["commands"]


async def test_project_creation_replays_request_written_by_legacy_runtime(project_runtime, store):
    runtime, _, _ = project_runtime
    await runtime.conversations.main("alice")
    previous = await open_main(runtime.conversations, "alice", "registered", "Goal discussion")
    payload = ["create_conversation", "Goal discussion", {"projectId": "registered"}]
    digest = hashlib.sha256(encoded(payload).encode()).hexdigest()
    await store.call(
        lambda db: db.execute(
            "INSERT INTO requests(id,owner_id,request_key,payload_sha256,conversation_id,accepted_ms) "
            "VALUES(?,'alice','legacy-key',?,?,?)",
            (identity(), digest, previous["id"], now_ms()),
        ),
        write=True,
    )
    reply = await create_goal(runtime, key="legacy-key")
    assert reply.status_code == 201
    assert reply.json()["data"]["id"] == previous["id"]


async def test_bound_goal_tools_read_empty_goal_and_save_only_its_project(project_runtime):
    runtime, calls, _ = project_runtime
    cid = (await create_goal(runtime)).json()["data"]["id"]
    binding = {"owner": "alice", "conversation": cid, "role": "main"}
    read = runtime.tools.registry["project_okr_context"]
    update = runtime.tools.registry["project_okr_update"]
    assert await read.handler({}, binding) == {"projectId": "registered", "saved": False}
    body = {"revision": 0, "objective": "User confirmed", "keyResults": []}
    saved = await update.handler({"operation": "save", "payload": body}, binding)
    assert saved["revision"] == 1 and saved["projectId"] == "registered"
    assert calls[-1][0] == [
        "roami",
        "project",
        "okr",
        "save",
        "registered",
        "--file",
        "-",
        "--json",
    ]
    assert json.loads(calls[-1][1]["input_data"]) == body
    assert (await read.handler({}, binding))["objective"] == "User confirmed"
    with pytest.raises(DomainError, match="OKR_CONFLICT"):
        await update.handler({"operation": "save", "payload": body}, binding)
    with pytest.raises(ToolArgumentsError):
        update.validate({"operation": "save", "payload": body, "projectId": "another"})


@pytest.mark.parametrize("name", ["project_okr_update", "swarm_project_update"])
@pytest.mark.parametrize("action", ["memory", "review"])
async def test_generic_project_tools_reject_memory_and_review_before_io(
    project_runtime, name, action
):
    runtime, calls, _ = project_runtime
    tool = runtime.tools.registry[name]
    request = {"operation": action, "payload": {}}
    if name == "swarm_project_update":
        request["swarmId"] = "sw-team"
    with pytest.raises(ToolArgumentsError):
        tool.validate(request)
    with pytest.raises(DomainError, match="INVALID_OKR_OPERATION"):
        await tool.handler(request, {})
    assert not calls


async def test_project_sync_sends_only_the_host_conversation(project_runtime):
    runtime, calls, _ = project_runtime
    cid = (await create_goal(runtime)).json()["data"]["id"]
    tool = runtime.tools.registry["project_okr_update"]
    await tool.handler(
        {"operation": "sync", "payload": {"revision": 0, "conversationId": "another"}},
        {"owner": "alice", "conversation": cid, "role": "main"},
    )
    assert calls[-1][0][3] == "sync"
    assert json.loads(calls[-1][1]["input_data"]) == {"revision": 0, "conversationId": cid}
    other = await runtime.conversations.create("alice", "Other coordinator")
    await runtime.db.call(
        lambda db: db.execute(
            "INSERT INTO project_conversations VALUES(?, 'alice', 'registered')",
            (other["id"],),
        ),
        write=True,
    )
    before = len(calls)
    with pytest.raises(DomainError, match="PROJECT_OKR_MAIN_CONFLICT"):
        await tool.handler(
            {"operation": "sync", "payload": {"revision": 1, "conversationId": cid}},
            {"owner": "alice", "conversation": other["id"], "role": "main"},
        )
    assert len(calls) == before


async def test_team_save_rejects_a_reference_to_a_different_main(project_runtime, monkeypatch):
    runtime, _, _ = project_runtime
    cid = (await create_goal(runtime)).json()["data"]["id"]
    teammate = await runtime.conversations.create("alice", "Different coordinator")
    another_team = await legacy_team(runtime, teammate, "registered")
    team = await legacy_team(runtime, {"id": cid}, "registered", "Current team")

    async def snapshot(*_):
        return {"mainConversationId": cid, "archived": False, "scope": {"projectId": "registered"}}

    async def reject_write(*_, **__):
        pytest.fail("foreign team reference reached project write")

    monkeypatch.setattr(runtime.swarms, "snapshot", snapshot)
    monkeypatch.setattr("roami_okr.swarm_memory.project_context", reject_write)
    tool = runtime.tools.registry["swarm_project_update"]
    with pytest.raises(DomainError, match="PROJECT_OKR_TEAM_CONFLICT"):
        await tool.handler(
            {"swarmId": team["id"], "operation": "save", "payload": {"swarm": another_team["id"]}},
            {"owner": "alice", "conversation": cid, "role": "main"},
        )


async def test_goal_tools_reject_home_workers_and_other_owners_before_execution(project_runtime):
    runtime, calls, _ = project_runtime
    cid = (await create_goal(runtime)).json()["data"]["id"]
    home = (await runtime.conversations.main("alice"))["id"]
    read = runtime.tools.registry["project_okr_context"]
    count = len(calls)
    for binding in [
        {"owner": "alice", "conversation": home},
        {"owner": "alice", "conversation": cid, "taskId": "worker"},
        {"owner": "bob", "conversation": cid},
    ]:
        with pytest.raises(DomainError):
            await read.handler({}, binding)
    assert len(calls) == count


@pytest.mark.parametrize("pid", ["--server=https://unrelated", "", "bad\0project"])
async def test_goal_binding_rejects_option_like_project_ids_before_cli(project_runtime, pid):
    runtime, calls, _ = project_runtime
    with pytest.raises(DomainError, match="INVALID_OKR_PROJECT_ID"):
        await registered_project(runtime.settings, pid)
    assert not calls


async def test_project_identity_cannot_redirect_to_a_different_project(
    project_runtime, monkeypatch
):
    runtime, _, _ = project_runtime

    async def execute(argv, **_):
        assert argv[1:] == ["project", "show", "registered", "--identity", "--json"]
        return {"exitCode": 0, "stdout": '{"data":{"key":"another-project"}}'}

    monkeypatch.setattr("roami_okr.project.execute", execute)
    with pytest.raises(DomainError, match="PROJECT_OKR_UNAVAILABLE"):
        await registered_project(runtime.settings, "registered")


async def test_reopening_and_concurrent_windows_share_one_project_main(project_runtime, store):
    runtime, _, _ = project_runtime
    replies = await asyncio.gather(*(create_goal(runtime, key=f"window-{n}") for n in range(12)))
    assert all(reply.status_code == 201 for reply in replies)
    ids = {reply.json()["data"]["id"] for reply in replies}
    assert len(ids) == 1
    assert (await create_goal(runtime, key="reopened")).json()["data"]["id"] in ids
    assert (
        await store.call(lambda db: db.execute("SELECT count(*) FROM project_mains").fetchone()[0])
        == 1
    )
    assert await store.call(lambda db: db.execute("SELECT count(*) FROM turns").fetchone()[0]) == 0


@pytest.mark.parametrize("legacy", [False, True])
async def test_existing_project_main_opens_with_archived_team(project_runtime, store, legacy):
    runtime, calls, state = project_runtime
    first = await create_goal(runtime)
    assert first.status_code == 201
    cid = first.json()["data"]["id"]
    team = await legacy_team(runtime, {"id": cid}, "registered")

    def archive(db):
        db.execute("UPDATE swarm_groups SET archived=1 WHERE id=?", (team["id"],))
        if legacy:
            db.execute("DELETE FROM project_mains WHERE conversation_id=?", (cid,))

    await store.call(archive, write=True)
    state["workspace"] = {"swarm": team["id"]}
    calls.clear()
    for key in ("goal", "after-archive"):
        reopened = await create_goal(runtime, key=key)
        assert reopened.status_code == 201, reopened.text
        assert reopened.json()["data"]["id"] == cid
    assert all(argv[1:3] == ["project", "show"] for argv, _ in calls)


async def test_archived_team_cannot_supply_a_new_project_main(project_runtime, store):
    runtime, _, state = project_runtime
    leader = await runtime.conversations.create("alice", "Unbound leader")
    team = await legacy_team(runtime, leader, "registered")
    await store.call(
        lambda db: db.execute("UPDATE swarm_groups SET archived=1 WHERE id=?", (team["id"],)),
        write=True,
    )
    state["workspace"] = {"swarm": team["id"]}
    result = await create_goal(runtime)
    assert result.status_code == 409, result.text
    assert "PROJECT_OKR_TEAM_UNAVAILABLE" in result.text


async def test_project_main_isolated_from_home_other_projects_and_other_owners(project_runtime):
    runtime, _, _ = project_runtime
    first = (await create_goal(runtime)).json()["data"]["id"]
    second = (await create_goal(runtime, project="another", key="another")).json()["data"]["id"]
    bob = await open_main(runtime.conversations, "bob", "registered")
    assert len({first, second, bob["id"], (await runtime.conversations.main("alice"))["id"]}) == 4
    assert (await runtime.conversations.main("bob"))["id"] != bob["id"]


@pytest.mark.parametrize("other_project", [False, True])
async def test_project_coordinator_cannot_save_another_teams_binding(
    project_runtime, other_project
):
    runtime, calls, _ = project_runtime
    cid = (await create_goal(runtime)).json()["data"]["id"]
    other = await runtime.conversations.create("alice", "Other leader")
    team = await legacy_team(runtime, other, "other" if other_project else "registered")
    before = len(calls)
    with pytest.raises(DomainError, match="PROJECT_OKR_TEAM_CONFLICT"):
        await runtime.tools.registry["project_okr_update"].handler(
            {"operation": "save", "payload": {"revision": 0, "swarm": team["id"]}},
            {"owner": "alice", "conversation": cid, "role": "main"},
        )
    assert len(calls) == before


async def test_existing_dedicated_swarm_main_is_adopted_without_recreating_team(
    project_runtime, store
):
    runtime, _, state = project_runtime
    await runtime.conversations.main("alice")
    leader = await runtime.conversations.create("alice", "Existing project leader")
    swarm = await legacy_team(runtime, leader, "registered")
    state["workspace"] = {"swarm": swarm["id"]}
    before = await runtime.swarms.snapshot("alice", swarm["id"], include_memory=False)
    assert (await create_goal(runtime)).json()["data"]["id"] == leader["id"]
    after = await runtime.swarms.snapshot("alice", swarm["id"], include_memory=False)
    assert before.pop("scope") == {"kind": "unbound"}
    assert after.pop("scope") == {"kind": "project", "projectId": "registered"}
    assert after.pop("sequence") > before.pop("sequence")
    assert after == before
    assert (
        await store.call(lambda db: db.execute("SELECT count(*) FROM swarm_groups").fetchone()[0])
        == 1
    )


@pytest.mark.parametrize("invalid", ["home", "other-project", "shared"])
async def test_project_main_rejects_unsafe_existing_team_bindings(project_runtime, invalid):
    runtime, _, state = project_runtime
    home = await runtime.conversations.main("alice")
    leader = (
        home if invalid == "home" else await runtime.conversations.create("alice", "Project leader")
    )
    swarm = await legacy_team(
        runtime, leader, "other" if invalid == "other-project" else "registered"
    )
    if invalid == "shared":
        await legacy_team(runtime, leader, "other", name="Another team")
    state["workspace"] = {"swarm": swarm["id"]}
    result = await create_goal(runtime)
    assert result.status_code == 409, result.text


async def test_project_swarm_defaults_to_persistent_coordinator_and_cannot_cross_projects(
    project_runtime,
):
    runtime, _, _ = project_runtime
    first = await runtime.swarms.create(
        "alice",
        {
            "name": "Project team",
            "goal": "User goal",
            "commandKey": "first-team",
            "target": {"kind": "project", "projectId": "registered"},
        },
    )
    assert first["mainConversationId"] == (await create_goal(runtime)).json()["data"]["id"]
    assert first["mainConversationId"] != (await runtime.conversations.main("alice"))["id"]
    with pytest.raises(DomainError, match="SWARM_PROJECT_SCOPE_CONFLICT"):
        await runtime.swarms.create(
            "alice",
            {
                "name": "Wrong team",
                "goal": "Other goal",
                "commandKey": "wrong-team",
                "mainConversationId": first["mainConversationId"],
                "target": {"kind": "project", "projectId": "other"},
            },
        )


async def test_persistent_main_plans_tasks_and_keeps_instructions_in_shared_chat(
    project_runtime, store
):
    runtime, _, state = project_runtime
    cid = (await create_goal(runtime)).json()["data"]["id"]
    origin = await runtime.conversations.accept(
        "alice", cid, "plan-request", "Plan a bounded read-only check"
    )
    binding = {
        "owner": "alice",
        "conversation": cid,
        "role": "main",
        "turnId": origin["turnId"],
        "toolCallId": "create-team",
    }
    created = await runtime.tools.registry["swarm_create"].handler(
        {
            "name": "Goal team",
            "goal": "Read and check this project's evidence",
            "target": {"kind": "project", "projectId": "registered"},
        },
        binding,
    )
    sid = created["id"]
    await runtime.tools.registry["project_okr_update"].handler(
        {
            "operation": "save",
            "payload": {
                "revision": 0,
                "objective": "User confirmed goal",
                "keyResults": [],
                "swarm": sid,
            },
        },
        binding,
    )
    await runtime.tools.registry["swarm_plan"].handler(
        {
            "swarmId": sid,
            "expectedRevision": 1,
            "items": [
                {
                    "member": "reviewer",
                    "executor": "codex",
                    "title": "Read the existing report",
                    "goal": "Read the existing evidence without editing or publishing",
                    "acceptance": "Report actual findings and missing evidence",
                }
            ],
        },
        {**binding, "toolCallId": "plan"},
    )
    await runtime.swarms.advance({"id": "independent-advance", "aggregate_id": sid})
    snapshot = await runtime.swarms.snapshot("alice", sid, include_memory=False)
    assert len(snapshot["work"]) == 1 and snapshot["work"][0]["task_id"]
    task = await store.call(
        lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (snapshot["work"][0]["task_id"],))
    )
    assert task["origin_conversation_id"] == cid and task["state"] == "queued"
    await runtime.swarms.send(
        "alice",
        sid,
        {
            "commandKey": "main-instruction",
            "text": "@leader Summarize the current task before dispatch",
        },
    )
    updated = await runtime.swarms.snapshot("alice", sid, include_memory=False)
    assert updated["posts"][-1]["text"] == "@leader Summarize the current task before dispatch"
    assert state["workspace"]["swarm"] == sid
    assert (await create_goal(runtime, key="reopen-after-plan")).json()["data"]["id"] == cid


async def test_memory_append_has_concrete_contract_and_preserves_project_scope(
    project_runtime, monkeypatch
):
    runtime, _, _ = project_runtime
    cid = (await create_goal(runtime)).json()["data"]["id"]
    calls = []

    async def operation(settings, pid, action, payload):
        calls.append((pid, action, payload))
        return {"projectId": pid}

    monkeypatch.setattr("roami_okr.tools.operation", operation)
    tool = runtime.tools.registry["project_okr_memory_append"]
    args = {"content": "Verified dated knowledge", "expectedSha256": "a" * 64}
    tool.validate(args)
    binding = {"owner": "alice", "conversation": cid, "role": "main", "turnId": "turn"}
    with pytest.raises(DomainError, match="PROJECT_MEMORY_TURN_REQUIRED"):
        await tool.handler(args, {**binding, "turnId": ""})
    for _ in range(2):
        await tool.handler(args, binding)
    assert (
        calls
        == [("registered", "memory", {"mode": "append", "operationKey": "memory:turn", **args})] * 2
    )
    with pytest.raises(ToolArgumentsError):
        tool.validate({**args, "projectId": "foreign"})
    with pytest.raises(ToolArgumentsError):
        tool.validate({**args, "expectedSha256": "missing"})
    for binding in [
        {"owner": "alice", "conversation": cid, "role": "worker"},
        {"owner": "bob", "conversation": cid},
        {"owner": "alice", "conversation": await runtime.conversations.main("alice")},
    ]:
        if isinstance(binding["conversation"], dict):
            binding["conversation"] = binding["conversation"]["id"]
        with pytest.raises(DomainError):
            await tool.handler(args, binding)
    assert len(calls) == 2
