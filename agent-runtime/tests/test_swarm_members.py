"""Stable roles survive execution revisions without promoting reports to acceptance."""

import asyncio
import json

import httpx
import pytest
from swarm_socket_fixtures import host_transport
from test_runtime import ConversationModel

from roami_agent.app import Runtime
from roami_agent.protocol.errors import DomainError
from roami_agent.server.http import create_app
from roami_agent.storage.database import row


@pytest.fixture
async def team(store):
    runtime = Runtime(store, ConversationModel())
    runtime.swarms.chat = None
    main = await runtime.conversations.main("alice")
    origin = await runtime.conversations.accept(
        "alice", main["id"], "source", "Read reference files"
    )
    group = await runtime.swarms.create(
        "alice",
        {
            "name": "Stable team",
            "goal": "Read and verify",
            "commandKey": "team",
            "mainConversationId": main["id"],
        },
        binding={"turnId": origin["turnId"]},
    )
    try:
        yield runtime, group
    finally:
        await runtime.close()


async def register(runtime, group, *, key="roles", revision=1):
    return await runtime.swarms.register_members(
        "alice",
        group["id"],
        {
            "commandKey": key,
            "expectedRevision": revision,
            "members": [
                {"name": "research", "executor": "native", "duty": "Research and retain references"}
            ],
        },
    )


async def assigned(runtime, group):
    registered = await register(runtime, group)
    member = registered["members"][0]
    await runtime.swarms.plan(
        "alice",
        group["id"],
        {
            "commandKey": "work",
            "expectedRevision": 2,
            "items": [
                {
                    "memberId": member["id"],
                    "member": "research",
                    "executor": "native",
                    "title": "Read references",
                    "goal": "Read reference one",
                    "acceptance": "Check references",
                }
            ],
        },
    )
    await runtime.swarms.advance({"id": "advance", "aggregate_id": group["id"]})
    snapshot = await runtime.swarms.snapshot("alice", group["id"])
    return member, snapshot["work"][0]


async def finish_round(runtime, work, revision):
    task_id = work["task_id"]
    run = await runtime.db.call(
        lambda db: row(
            db,
            "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
            (task_id, revision),
        )
    )
    await runtime.db.call(
        lambda db: db.execute("UPDATE tasks SET state='running' WHERE id=?", (task_id,)), write=True
    )
    await runtime.tasks.report(
        "alice",
        task_id,
        run["id"],
        revision,
        {"state": "succeeded", "summary": "Fixture reference checked", "checks": []},
    )
    job = await runtime.db.call(
        lambda db: row(
            db,
            "SELECT * FROM jobs WHERE kind='task.verify' AND aggregate_id=? AND json_extract(payload_json,'$.runId')=?",
            (task_id, run["id"]),
        )
    )
    await runtime.dispatch.verify(job)
    state = await runtime.db.call(
        lambda db: row(db, "SELECT state FROM tasks WHERE id=?", (task_id,))
    )
    if state["state"] == "waiting_user":
        await runtime.dispatch.confirm("alice", task_id, True, revision=revision, run_id=run["id"])
    return run


async def test_registration_has_identity_without_fabricating_a_task_or_instance(team, store):
    runtime, group = team
    created = await register(runtime, group)
    assert await register(runtime, group) == created
    snapshot = await runtime.swarms.snapshot("alice", group["id"])
    member = snapshot["members"][0]
    assert member["id"] == created["members"][0]["id"]
    assert member["state"] == "unassigned" and member["taskId"] is None
    assert not snapshot["work"] and not await runtime.tasks.list("alice")
    assert member["roundCount"] == 0 and member["id"] in member["memoryPath"]
    assert (
        await store.call(
            lambda db: db.execute("SELECT count(*) FROM native_sessions").fetchone()[0]
        )
        == 0
    )
    with pytest.raises(DomainError, match="SWARM_NOT_FOUND"):
        await runtime.swarms.member("bob", group["id"], member["id"])
    changed = {
        "commandKey": "roles",
        "expectedRevision": 1,
        "members": [{"name": "other", "executor": "native", "duty": "Other"}],
    }
    with pytest.raises(DomainError, match="REQUEST_KEY_CONFLICT"):
        await runtime.swarms.register_members("alice", group["id"], changed)


async def test_three_rounds_keep_member_task_native_conversation_and_old_artifacts(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    native = await store.call(
        lambda db: row(db, "SELECT * FROM native_sessions WHERE task_id=?", (work["task_id"],))
    )
    artifact_ids = []
    run_ids = []
    for revision in (1, 2, 3):
        run = await finish_round(runtime, work, revision)
        run_ids.append(run["id"])
        artifact = await runtime.artifacts.put(
            "alice",
            f"reference {revision}".encode(),
            task_id=work["task_id"],
            mime_type="text/plain",
            metadata={"runId": run["id"]},
        )
        artifact_ids.append(artifact["id"])
        detail = await runtime.swarms.member("alice", group["id"], member["id"])
        assert detail["member"]["roundCount"] == revision
        assert detail["rounds"]["items"][0]["state"] == "succeeded"
        if revision < 3:
            operation = await runtime.tasks.revisions.request(
                "alice",
                work["task_id"],
                f"Read reference {revision + 1}",
                revision,
                f"round-{revision + 1}",
            )
            # A queued delivery has not created a new round or completed it.
            assert (await runtime.swarms.member("alice", group["id"], member["id"]))["member"][
                "roundCount"
            ] == revision
            await runtime.tasks.revisions.advance()
            applied = await runtime.tasks.revisions.get(
                "alice", work["task_id"], operation["operationId"]
            )
            assert applied["state"] == "applied"
    snapshot = await runtime.swarms.snapshot("alice", group["id"])
    assert len(snapshot["members"]) == len(snapshot["work"]) == 1
    assert snapshot["work"][0]["memberId"] == member["id"]
    assert snapshot["work"][0]["task_id"] == work["task_id"]
    continued_native = await store.call(
        lambda db: row(db, "SELECT * FROM native_sessions WHERE task_id=?", (work["task_id"],))
    )
    for key in (
        "id",
        "task_id",
        "conversation_id",
        "branch_id",
        "root_conversation_id",
        "parent_session_id",
    ):
        assert continued_native[key] == native[key]
    assert continued_native["last_seq"] > native["last_seq"]
    first_page = await runtime.swarms.member("alice", group["id"], member["id"], limit=2)
    second_page = await runtime.swarms.member(
        "alice", group["id"], member["id"], before=first_page["rounds"]["nextBefore"], limit=2
    )
    rounds = first_page["rounds"]["items"] + second_page["rounds"]["items"]
    assert [item["revision"] for item in rounds] == [3, 2, 1]
    assert all(item["state"] == "succeeded" for item in rounds)
    assert [item["attempts"][0]["runId"] for item in reversed(rounds)] == run_ids
    assert [item["artifacts"][0]["id"] for item in reversed(rounds)] == artifact_ids
    assert rounds[0]["request_text"] == "Read reference 3"
    assert rounds[1]["request_text"] == "Read reference 2"
    assert not second_page["rounds"]["hasMore"]


async def test_unknown_result_does_not_create_another_round_or_replace_member(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    await store.call(
        lambda db: db.execute("UPDATE tasks SET state='failed' WHERE id=?", (work["task_id"],)),
        write=True,
    )
    await store.call(
        lambda db: db.execute(
            "UPDATE task_attempts SET state='unknown',result_json=? WHERE task_id=?",
            ('{"outcomeKnown":false,"inputStopped":false}', work["task_id"]),
        ),
        write=True,
    )
    with pytest.raises(DomainError, match="TASK_OUTCOME_UNRESOLVED"):
        await runtime.tasks.revisions.request(
            "alice", work["task_id"], "Retry the write", 1, "unsafe"
        )
    detail = await runtime.swarms.member("alice", group["id"], member["id"])
    assert detail["member"]["roundCount"] == 1
    assert detail["rounds"]["items"][0]["state"] == "unknown"
    assert await store.call(lambda db: db.execute("SELECT count(*) FROM tasks").fetchone()[0]) == 1


async def test_forgotten_source_is_not_reexposed_by_round_history(team, store):
    runtime, group = team
    member, _ = await assigned(runtime, group)
    source = (await runtime.swarms.member("alice", group["id"], member["id"]))["rounds"]["items"][
        0
    ]["source_message_id"]
    await store.call(
        lambda db: db.execute(
            "INSERT INTO context_omissions VALUES(?,?,NULL,'user forget',0)", ("alice", source)
        ),
        write=True,
    )
    round_ = (await runtime.swarms.member("alice", group["id"], member["id"]))["rounds"]["items"][0]
    assert round_["request_text"] is None and round_["sourceUnavailable"]
    assert not round_["attempts"] and not round_["artifacts"]


async def test_registration_and_plan_cannot_rebind_role_executor_or_foreign_identity(team, store):
    runtime, group = team
    registered = await register(runtime, group)
    role = registered["members"][0]
    for field, value, code in [
        ("executor", "codex", "EXECUTOR"),
        ("duty", "A changed role", "DUTY"),
    ]:
        item = {
            "name": "research",
            "executor": "native",
            "duty": "Research and retain references",
            field: value,
        }
        with pytest.raises(DomainError, match=f"SWARM_MEMBER_{code}_CONFLICT"):
            await runtime.swarms.register_members(
                "alice",
                group["id"],
                {"commandKey": field, "expectedRevision": 2, "members": [item]},
            )
    with pytest.raises(DomainError, match="SWARM_MEMBER_NOT_FOUND"):
        await runtime.swarms.plan(
            "alice",
            group["id"],
            {
                "commandKey": "wrong-id",
                "expectedRevision": 2,
                "items": [
                    {
                        "memberId": "foreign",
                        "member": role["name"],
                        "executor": "native",
                        "title": "Read",
                        "goal": "Read file",
                        "acceptance": "Check references",
                    }
                ],
            },
        )
    assert not (await runtime.swarms.snapshot("alice", group["id"]))["work"]


async def test_http_and_discovered_cli_read_owned_member_rounds(team):
    runtime, group = team
    async with httpx.AsyncClient(
        transport=host_transport(create_app, runtime, manage_lifecycle=False),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        result = await client.post(
            f"/v1/swarms/{group['id']}/members",
            json={
                "commandKey": "api",
                "expectedRevision": 1,
                "members": [{"name": "review", "executor": "codex", "duty": "Review evidence"}],
            },
        )
        assert result.status_code == 200
        member_id = result.json()["data"]["members"][0]["id"]
        assert (await client.get(f"/v1/swarms/{group['id']}/members")).json()["data"][0][
            "id"
        ] == member_id
        detail = await client.get(f"/v1/swarms/{group['id']}/members/{member_id}")
        assert detail.json()["data"]["rounds"]["items"] == []
        assert (
            await client.get(
                f"/v1/swarms/{group['id']}/members/{member_id}", headers={"X-Roami-Owner": "bob"}
            )
        ).status_code == 404
        assert (
            await client.get(f"/v1/swarms/{group['id']}/members/{member_id}?limit=0")
        ).status_code == 422
        retired = await client.post(
            f"/v1/swarms/{group['id']}/members/lifecycle",
            json={
                "commandKey": "retire-via-http",
                "expectedRevision": 2,
                "action": "retire",
                "memberIds": [member_id],
            },
        )
        assert retired.status_code == 200 and retired.json()["data"]["revision"] == 3
        assert (await client.get(f"/v1/swarms/{group['id']}/members")).json()["data"] == []
    call = {
        "function": {
            "name": "bash",
            "arguments": json.dumps(
                {
                    "argv": [
                        "roami",
                        "swarm",
                        "member",
                        "inspect",
                        "--input",
                        json.dumps({"swarmId": group["id"], "memberId": member_id}),
                    ]
                }
            ),
        }
    }
    binding = {
        "owner": "alice",
        "conversation": group["mainConversationId"],
        "turnId": "read",
        "toolCallId": "read-member",
    }
    result = await runtime.tools.invoke(call, "main", binding)
    assert result["member"]["id"] == member_id


async def test_schema19_upgrade_preserves_separate_legacy_roles_and_unknown_attempt(
    tmp_path, monkeypatch
):
    from roami_agent.conversation.transcript import Conversations
    from roami_agent.dispatch.tasks import Tasks
    from roami_agent.storage import database as database_module
    from roami_agent.storage import migrations

    root = tmp_path / "legacy"
    path = root / "database/agents/runtime.db"
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", 19)
        old.setattr(database_module, "SCHEMA_VERSION", 19)
        database = database_module.Database(path, root, managed=False)
        await database.open()
        try:
            conversations = Conversations(database)
            tasks = Tasks(database, conversations)

            def legacy_main(db):
                value = Conversations._new(db, "alice", "Legacy Main")
                db.execute("INSERT INTO main_conversations VALUES(?,?,1)", ("alice", value["id"]))
                return value

            main = await database.call(legacy_main, write=True)
            origin = await conversations.accept(
                "alice", main["id"], "original", "Read original references"
            )
            await database.call(
                lambda db: db.execute(
                    "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,created_ms,updated_ms) VALUES('legacy','alice','Legacy',?,'Read','{}',1,1)",
                    (main["id"],),
                ),
                write=True,
            )
            for name in ("research", "research-r2"):
                task = await tasks.create(
                    "alice",
                    main["id"],
                    "Read " + name,
                    key=name,
                    executor="native",
                    origin_message_id=origin["messageId"],
                )
                await database.call(
                    lambda db, name=name, task=task: db.execute(
                        "INSERT INTO swarm_work_items(id,swarm_id,member_name,executor,title,goal,acceptance,task_id) VALUES(?,'legacy',?,'native','Read','Read','Check',?)",
                        (name, name, task["id"]),
                    ),
                    write=True,
                )
            await database.call(
                lambda db: db.execute(
                    "UPDATE task_attempts SET state='unknown',result_json=? WHERE task_id=?",
                    ('{"outcomeKnown":false,"summary":"pending original callback"}', task["id"]),
                ),
                write=True,
            )
            original = await database.call(
                lambda db: [
                    dict(item) for item in db.execute("SELECT * FROM task_attempts ORDER BY id")
                ]
            )
            native = await database.call(
                lambda db: [
                    dict(item) for item in db.execute("SELECT * FROM native_sessions ORDER BY id")
                ]
            )
        finally:
            await database.close()
    database = database_module.Database(path, root, managed=False)
    await database.open()
    try:
        assert (
            await database.call(
                lambda db: [
                    dict(item) for item in db.execute("SELECT * FROM task_attempts ORDER BY id")
                ]
            )
            == original
        )
        migrated = await database.call(
            lambda db: [
                dict(item) for item in db.execute("SELECT * FROM native_sessions ORDER BY id")
            ]
        )
        assert [
            {key: value for key, value in item.items() if key != "label"} for item in migrated
        ] == native
        assert {item["label"] for item in migrated} == {"Read research", "Read research-r2"}
        roles = await database.call(
            lambda db: [
                dict(item) for item in db.execute("SELECT * FROM swarm_members ORDER BY name")
            ]
        )
        assert [item["name"] for item in roles] == ["research", "research-r2"]
        assert all(item["id"] == item["name"] and item["legacy"] == 1 for item in roles)
        rounds = await database.call(
            lambda db: [dict(item) for item in db.execute("SELECT * FROM swarm_member_rounds")]
        )
        assert len(rounds) == 2 and all(
            item["request_text"] is None and item["legacy"] for item in rounds
        )
    finally:
        await database.close()


async def test_binding_cannot_move_a_work_item_into_another_team(team, store):
    import sqlite3

    runtime, group = team
    member, work = await assigned(runtime, group)
    other = await runtime.swarms.create(
        "alice",
        {
            "name": "Other team",
            "goal": "Separate work",
            "commandKey": "other-team",
            "mainConversationId": group["mainConversationId"],
        },
    )
    registered = await runtime.swarms.register_members(
        "alice",
        other["id"],
        {
            "commandKey": "other-role",
            "expectedRevision": 1,
            "members": [{"name": "research", "executor": "native", "duty": "Other research"}],
        },
    )
    other_member = registered["members"][0]["id"]
    with pytest.raises(sqlite3.IntegrityError, match="SWARM_MEMBER_BINDING_CONFLICT"):
        await store.call(
            lambda db: db.execute(
                "INSERT INTO swarm_member_work VALUES(?,?)", (other_member, work["id"])
            ),
            write=True,
        )
    assert (await runtime.swarms.member("alice", group["id"], member["id"]))["member"][
        "taskId"
    ] == work["task_id"]
    assert (await runtime.swarms.member("alice", other["id"], other_member))["rounds"][
        "items"
    ] == []


async def test_worker_can_read_own_rounds_but_not_other_roles_or_register_replacements(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    native = await store.call(
        lambda db: row(db, "SELECT * FROM native_sessions WHERE task_id=?", (work["task_id"],))
    )
    registered = await runtime.swarms.register_members(
        "alice",
        group["id"],
        {
            "commandKey": "review-role",
            "expectedRevision": 3,
            "members": [{"name": "review", "executor": "native", "duty": "Verify outputs"}],
        },
    )
    other_member = registered["members"][0]["id"]
    binding = {
        "owner": "alice",
        "conversation": native["conversation_id"],
        "taskId": work["task_id"],
        "turnId": "worker",
        "toolCallId": "read",
    }

    def call(operation, spec):
        return {
            "function": {
                "name": "bash",
                "arguments": json.dumps(
                    {"argv": ["roami", "swarm", "member", operation, "--input", json.dumps(spec)]}
                ),
            }
        }

    own = await runtime.tools.invoke(
        call("inspect", {"swarmId": group["id"], "memberId": member["id"]}), "worker", binding
    )
    assert own["member"]["id"] == member["id"]
    with pytest.raises(DomainError, match="SWARM_MEMBER_REQUIRED"):
        await runtime.tools.invoke(
            call("inspect", {"swarmId": group["id"], "memberId": other_member}), "worker", binding
        )
    with pytest.raises(DomainError, match="SWARM_MAIN_REQUIRED"):
        await runtime.tools.invoke(
            call(
                "register",
                {
                    "swarmId": group["id"],
                    "expectedRevision": 4,
                    "members": [
                        {"name": "replacement", "executor": "native", "duty": "Do other work"}
                    ],
                },
            ),
            "worker",
            binding,
        )
    assert len((await runtime.swarms.snapshot("alice", group["id"]))["members"]) == 2


async def test_registered_team_rejects_implicit_new_roles_in_later_plans(team):
    runtime, group = team
    await register(runtime, group)
    snapshot = await runtime.swarms.snapshot("alice", group["id"])
    assert snapshot["memberProtocol"] == 1
    with pytest.raises(DomainError, match="SWARM_MEMBER_ID_REQUIRED"):
        await runtime.swarms.plan(
            "alice",
            group["id"],
            {
                "commandKey": "replacement",
                "expectedRevision": 2,
                "items": [
                    {
                        "member": "research-r2",
                        "executor": "native",
                        "title": "Read references",
                        "goal": "Read again",
                        "acceptance": "Check references",
                    }
                ],
            },
        )
    assert len((await runtime.swarms.snapshot("alice", group["id"]))["members"]) == 1
    assert not (await runtime.swarms.snapshot("alice", group["id"]))["work"]


async def test_legacy_http_plan_receipt_replays_without_a_new_null_field(team):
    from roami_agent.server.swarm_routes import PlanSwarm

    runtime, group = team
    body = {
        "commandKey": "pre-upgrade-plan",
        "expectedRevision": 1,
        "items": [
            {
                "member": "legacy-role",
                "executor": "native",
                "title": "Read",
                "goal": "Read references",
                "acceptance": "Check references",
            }
        ],
    }
    previous_payload = PlanSwarm(**body).model_dump()
    for item in previous_payload["items"]:
        item.pop("memberId", None)
    original = await runtime.swarms.plan("alice", group["id"], previous_payload)
    async with httpx.AsyncClient(
        transport=host_transport(create_app, runtime, manage_lifecycle=False),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        replay = await client.post(f"/v1/swarms/{group['id']}/plan", json=body)
        assert replay.status_code == 200 and replay.json()["data"] == original
    snapshot = await runtime.swarms.snapshot("alice", group["id"])
    assert len(snapshot["members"]) == len(snapshot["work"]) == 1
    assert snapshot["revision"] == original["revision"]


async def test_dependency_edit_keeps_legacy_protocol(team):
    runtime, group = team

    def item(name):
        return {
            "member": name,
            "executor": "native",
            "title": name,
            "goal": "Read " + name,
            "acceptance": "Verify files",
        }

    await runtime.swarms.plan(
        "alice", group["id"], {"commandKey": "one", "expectedRevision": 1, "items": [item("first")]}
    )
    snapshot = await runtime.swarms.snapshot("alice", group["id"])
    assert snapshot["memberProtocol"] == 0
    await runtime.swarms.dependencies(
        "alice",
        group["id"],
        {
            "commandKey": "deps",
            "expectedRevision": 2,
            "workId": snapshot["work"][0]["id"],
            "dependencies": [],
        },
    )
    assert (await runtime.swarms.snapshot("alice", group["id"]))["memberProtocol"] == 0
    await runtime.swarms.plan(
        "alice",
        group["id"],
        {"commandKey": "two", "expectedRevision": 3, "items": [item("second")]},
    )


async def test_revision_between_create_and_binding_keeps_history(team, monkeypatch):
    runtime, group = team
    registered = await register(runtime, group)
    member = registered["members"][0]
    await runtime.swarms.plan(
        "alice",
        group["id"],
        {
            "commandKey": "work",
            "expectedRevision": 2,
            "items": [
                {
                    "member": "research",
                    "memberId": member["id"],
                    "executor": "native",
                    "title": "Read",
                    "goal": "Read reference one",
                    "acceptance": "Verify",
                }
            ],
        },
    )
    create = runtime.tasks.create

    async def interleave(*args, **kwargs):
        task = await create(*args, **kwargs)
        snapshot = await runtime.swarms.snapshot("alice", group["id"])
        assert snapshot["work"][0]["task_id"] == task["id"]
        assert snapshot["members"][0]["roundCount"] == 1
        await finish_round(runtime, {"task_id": task["id"]}, 1)
        operation = await runtime.tasks.revisions.request(
            "alice", task["id"], "Read reference two", 1, "race-round-two"
        )
        await runtime.tasks.revisions.advance()
        assert (await runtime.tasks.revisions.get("alice", task["id"], operation["operationId"]))[
            "revision"
        ] == 2
        return task

    monkeypatch.setattr(runtime.tasks, "create", interleave)
    await runtime.swarms.advance({"id": "advance", "aggregate_id": group["id"]})
    detail = await runtime.swarms.member("alice", group["id"], member["id"])
    assert [entry["revision"] for entry in detail["rounds"]["items"]] == [2, 1]


async def test_retirement_preserves_task_rounds_and_restores_original_conversation(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    sid, ident, task_id = group["id"], member["id"], work["task_id"]
    retire = {
        "action": "retire",
        "memberIds": [ident],
        "expectedRevision": 3,
        "commandKey": "retire-research",
    }
    before = await runtime.swarms.member("alice", sid, ident)
    with pytest.raises(DomainError, match="SWARM_MEMBER_STOP_REQUIRED"):
        await runtime.swarms.change_members("alice", sid, retire)

    attempt = await finish_round(runtime, work, 1)
    await store.call(
        lambda db: db.execute("UPDATE jobs SET state='done' WHERE aggregate_id=?", (task_id,)),
        write=True,
    )
    artifact = await runtime.artifacts.put(
        "alice",
        b"verified reference",
        task_id=task_id,
        mime_type="text/plain",
        metadata={"runId": attempt["id"]},
    )
    receipt = await runtime.swarms.change_members("alice", sid, retire)
    assert receipt["revision"] == 4 and receipt["members"][0]["retiredAtMs"]
    assert await runtime.swarms.change_members("alice", sid, retire) == receipt
    snapshot = await runtime.swarms.snapshot("alice", sid)
    assert snapshot["members"] == []
    assert [member["id"] for member in snapshot["retiredMembers"]] == [ident]
    assert snapshot["work"][0]["task_id"] == task_id
    after = await runtime.swarms.member("alice", sid, ident)
    assert after["member"]["instance"] == before["member"]["instance"]
    assert after["member"]["memoryPath"] == before["member"]["memoryPath"]
    assert after["rounds"]["items"][0]["artifacts"][0]["id"] == artifact["id"]
    with pytest.raises(DomainError, match="SWARM_MEMBER_RETIRED"):
        await runtime.tasks.revisions.request(
            "alice", task_id, "Read a new reference", 1, "blocked"
        )
    with pytest.raises(DomainError, match="SWARM_MEMBER_RETIRED"):
        await runtime.swarms.send(
            "alice", sid, {"text": "@research continue", "taskRevision": 1, "commandKey": "no-send"}
        )
    with pytest.raises(DomainError, match="SWARM_MEMBER_RETIRED"):
        await register(runtime, group, key="use-original-id", revision=4)
    restore = {
        **retire,
        "action": "restore",
        "expectedRevision": 4,
        "commandKey": "restore-research",
    }
    result = await runtime.swarms.change_members("alice", sid, restore)
    assert result["members"] == [{"id": ident, "name": "research", "retiredAtMs": None}]
    operation = await runtime.tasks.revisions.request(
        "alice", task_id, "Read a new reference", 1, "continue-member"
    )
    await runtime.tasks.revisions.advance()
    applied = await runtime.tasks.revisions.get("alice", task_id, operation["operationId"])
    assert applied["state"] == "applied" and applied["revision"] == 2
    resumed = (await runtime.swarms.member("alice", sid, ident))["member"]
    assert resumed["instance"] == after["member"]["instance"] and resumed["roundCount"] == 2


async def test_member_intake_preserves_settlement_and_accepted_steering(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    sid, mid, tid = group["id"], member["id"], work["task_id"]
    await store.call(
        lambda db: db.execute("UPDATE tasks SET state='running' WHERE id=?", (tid,)), write=True
    )
    pause = {
        "action": "pause_intake",
        "memberIds": [mid],
        "expectedRevision": 3,
        "commandKey": "pause-running",
    }
    await runtime.swarms.change_members("alice", sid, pause)
    current = (await runtime.tasks.get("alice", tid))["task"]
    assert (current["state"], current["revision"]) == ("running", 1)
    direct = {
        "audience": "member",
        "recipientMemberId": mid,
        "workId": work["id"],
        "taskRevision": 1,
        "commandKey": "direct-while-paused",
        "text": "A new instruction",
    }
    with pytest.raises(DomainError, match="SWARM_MEMBER_INTAKE_PAUSED"):
        await runtime.swarms.send("alice", sid, direct)
    with pytest.raises(DomainError, match="SWARM_MEMBER_INTAKE_PAUSED"):
        await runtime.swarms.send(
            "alice",
            sid,
            {
                "text": "@research continue",
                "taskRevision": 1,
                "commandKey": "legacy-while-paused",
            },
        )
    with pytest.raises(DomainError, match="SWARM_MEMBER_INTAKE_PAUSED"):
        await runtime.tasks.revisions.request("alice", tid, "Try a new round", 1, "task-steer")
    await finish_round(runtime, work, 1)
    resumed = await runtime.swarms.change_members(
        "alice",
        sid,
        {
            **pause,
            "action": "resume_intake",
            "expectedRevision": 4,
            "commandKey": "resume-running",
        },
    )
    assert resumed["members"][0]["intakePaused"] is False
    accepted = await runtime.swarms.send("alice", sid, direct)
    await runtime.swarms.change_members(
        "alice",
        sid,
        {
            **pause,
            "expectedRevision": resumed["revision"],
            "commandKey": "pause-after-steer",
        },
    )
    assert await runtime.swarms.send("alice", sid, direct) == accepted
    await runtime.tasks.revisions.advance()
    applied = await runtime.tasks.revisions.get("alice", tid, accepted["operationId"])
    assert (applied["state"], applied["revision"]) == ("applied", 2)
    detail = await runtime.swarms.member("alice", sid, mid)
    assert detail["member"]["intakePaused"] is True
    assert detail["rounds"]["items"][0]["request_text"] == direct["text"]


async def test_retiring_undispatched_work_requires_a_new_plan_after_restore(team):
    runtime, group = team
    await assigned(runtime, group)
    sid = group["id"]
    editor = (
        await runtime.swarms.register_members(
            "alice",
            sid,
            {
                "expectedRevision": 3,
                "commandKey": "register-editor",
                "members": [{"name": "editor", "executor": "native", "duty": "Edit references"}],
            },
        )
    )["members"][0]
    item = {
        "memberId": editor["id"],
        "member": editor["name"],
        "executor": "native",
        "title": "Edit references",
        "goal": "Edit approved references",
        "acceptance": "Check the edits",
        "dependencies": [{"member": "research"}],
    }
    await runtime.swarms.plan(
        "alice", sid, {"expectedRevision": 4, "commandKey": "waiting-plan", "items": [item]}
    )

    async def work():
        snapshot = await runtime.swarms.snapshot("alice", sid)
        return next(value for value in snapshot["work"] if value["member_name"] == "editor")

    async def advance():
        await runtime.swarms.advance({"id": "advance", "aggregate_id": sid})
        return await work()

    async def lifecycle(action, revision):
        return await runtime.swarms.change_members(
            "alice",
            sid,
            {
                "action": action,
                "memberIds": [editor["id"]],
                "expectedRevision": revision,
                "commandKey": action,
            },
        )

    pending = await advance()
    assert pending["dependencies"] and pending["task_id"] is None
    assert pending["dispatch_error"] is None
    assert (await lifecycle("retire", 5))["members"][0]["retiredAtMs"] is not None
    retired = await advance()
    assert retired["task_id"] is None and retired["dispatch_error"] == "SWARM_MEMBER_RETIRED"
    await lifecycle("restore", 6)
    with pytest.raises(DomainError, match="SWARM_MEMBER_REASSIGN_REQUIRED"):
        await runtime.swarms.dependencies(
            "alice",
            sid,
            {"expectedRevision": 7, "commandKey": "clear-old-dependency", "workId": pending["id"]},
        )
    assert (await advance())["dispatch_error"] == "SWARM_MEMBER_RETIRED"
    await runtime.swarms.plan(
        "alice",
        sid,
        {
            "expectedRevision": 7,
            "commandKey": "replacement-plan",
            "items": [{**item, "goal": "Edit the newly selected references", "dependencies": []}],
        },
    )

    await lifecycle("pause_intake", 8)
    assert (await advance())["task_id"] is None
    await lifecycle("resume_intake", 9)
    replacement = await advance()
    assert replacement["id"] == pending["id"] and replacement["task_id"]
    assert replacement["goal"] == "Edit the newly selected references"
    assert replacement["dispatch_error"] is None and replacement["dependencies"] == []


@pytest.mark.parametrize(
    ("state", "started", "finished", "outcome", "retirable"),
    [
        ("failed", 1, 2, {"executionStarted": False}, True),
        ("cancelled", None, 2, {}, True),
        ("failed", 1, 2, {"executionStarted": True}, False),
        ("cancelled", 1, 2, {}, False),
        ("failed", None, 2, {}, False),
        ("failed", 1, None, {"executionStarted": False}, False),
        ("failed", 1, 2, {"executionStarted": False, "inputStopped": False}, False),
        ("cancelled", None, 2, {"outcomeKnown": False}, False),
    ],
)
async def test_retirement_requires_terminal_stop_or_proof_of_no_execution(
    team, store, state, started, finished, outcome, retirable
):
    runtime, group = team
    member, work = await assigned(runtime, group)
    tid = work["task_id"]

    def settle(db):
        db.execute("UPDATE tasks SET state=? WHERE id=?", (state, tid))
        db.execute("UPDATE jobs SET state='done' WHERE aggregate_id=?", (tid,))
        db.execute(
            "UPDATE task_attempts SET state=?,started_ms=?,finished_ms=?,result_json=? WHERE task_id=?",
            (state, started, finished, json.dumps(outcome), tid),
        )

    await store.call(settle, write=True)
    spec = {
        "action": "retire",
        "memberIds": [member["id"]],
        "expectedRevision": 3,
        "commandKey": "retire-settled-member",
    }
    if retirable:
        receipt = await runtime.swarms.change_members("alice", group["id"], spec)
        assert receipt["members"][0]["retiredAtMs"] is not None
    else:
        with pytest.raises(DomainError, match="SWARM_MEMBER_STOP_UNCONFIRMED"):
            await runtime.swarms.change_members("alice", group["id"], spec)


async def test_retirement_is_atomic_and_rejects_unknown_execution(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    other = (
        await runtime.swarms.register_members(
            "alice",
            group["id"],
            {
                "expectedRevision": 3,
                "commandKey": "another-role",
                "members": [{"name": "editor", "executor": "codex", "duty": "Edit references"}],
            },
        )
    )["members"][0]

    def unknown(db):
        db.execute("UPDATE tasks SET state='failed' WHERE id=?", (work["task_id"],))
        db.execute("UPDATE jobs SET state='done' WHERE aggregate_id=?", (work["task_id"],))
        db.execute(
            "UPDATE task_attempts SET state='unknown',result_json=? WHERE task_id=?",
            ('{"outcomeKnown":false,"inputStopped":false}', work["task_id"]),
        )

    await store.call(unknown, write=True)
    spec = {
        "action": "retire",
        "memberIds": [other["id"], member["id"]],
        "expectedRevision": 4,
        "commandKey": "atomic-retire",
    }
    with pytest.raises(DomainError, match="SWARM_MEMBER_STOP_UNCONFIRMED"):
        await runtime.swarms.change_members("alice", group["id"], spec)
    snapshot = await runtime.swarms.snapshot("alice", group["id"])
    assert snapshot["retiredMembers"] == [] and snapshot["revision"] == 4
    assert len(snapshot["members"]) == 2
    for owner, change, error in [
        ("alice", {"expectedRevision": 3}, "SWARM_PLAN_CHANGED"),
        ("alice", {"memberIds": [other["id"], "foreign"]}, "SWARM_MEMBER_NOT_FOUND"),
        ("bob", {"memberIds": [other["id"]]}, "SWARM_NOT_FOUND"),
    ]:
        with pytest.raises(DomainError, match=error):
            await runtime.swarms.change_members(owner, group["id"], {**spec, **change})
    assert (await runtime.swarms.snapshot("alice", group["id"]))["retiredMembers"] == []


async def test_retired_failed_work_does_not_block_new_integration(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    sid = group["id"]

    def stopped_failure(db):
        db.execute("UPDATE tasks SET state='failed' WHERE id=?", (work["task_id"],))
        db.execute("UPDATE jobs SET state='done' WHERE aggregate_id=?", (work["task_id"],))
        db.execute(
            "UPDATE task_attempts SET state='failed',result_json=? WHERE task_id=?",
            ('{"state":"failed","outcomeKnown":true,"inputStopped":true}', work["task_id"]),
        )

    await store.call(stopped_failure, write=True)
    before = await runtime.swarms.snapshot("alice", sid)
    assert before["state"] == "blocked"
    await runtime.swarms.change_members(
        "alice",
        sid,
        {
            "action": "retire",
            "memberIds": [member["id"]],
            "expectedRevision": 3,
            "commandKey": "retire-failed-research",
        },
    )
    after = await runtime.swarms.snapshot("alice", sid)
    assert after["state"] == "planning" and after["work"][0]["state"] == "failed"
    registered = await runtime.swarms.register_members(
        "alice",
        sid,
        {
            "expectedRevision": 4,
            "commandKey": "register-integration",
            "members": [{"name": "integration", "executor": "native", "duty": "Integrate"}],
        },
    )
    await runtime.swarms.plan(
        "alice",
        sid,
        {
            "expectedRevision": 5,
            "commandKey": "new-integration",
            "items": [
                {
                    "memberId": registered["members"][0]["id"],
                    "member": "integration",
                    "executor": "native",
                    "title": "Integrate",
                    "goal": "Verify remaining work",
                    "acceptance": "Check result",
                    "integration": True,
                }
            ],
        },
    )
    await runtime.swarms.advance({"id": "new-advance", "aggregate_id": sid})
    active = await runtime.swarms.snapshot("alice", sid)
    assert active["state"] == "running"
    assert active["work"][1]["dependencies"] == [] and active["work"][1]["task_id"]


async def test_member_read_rebuilds_missing_applied_round_under_concurrent_requests(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    await finish_round(runtime, work, 1)
    await runtime.tasks.revisions.request(
        "alice", work["task_id"], "Request for round two", 1, "second"
    )
    await runtime.tasks.revisions.advance()
    await store.call(
        lambda db: db.execute("DELETE FROM swarm_member_rounds WHERE revision=2"),
        write=True,
    )
    replies = await asyncio.gather(
        *(runtime.swarms.member("alice", group["id"], member["id"]) for _ in range(8))
    )
    assert all(reply["member"]["roundCount"] == 2 for reply in replies)
    assert all(
        reply["rounds"]["items"][0]["request_text"] == "Request for round two" for reply in replies
    )
    assert len({reply["rounds"]["items"][0]["id"] for reply in replies}) == 1


async def test_unassigned_member_receives_private_and_group_mention_messages(team):
    runtime, group = team
    sid = group["id"]
    registered = await runtime.swarms.register_members(
        "alice",
        sid,
        {
            "expectedRevision": 1,
            "commandKey": "reg-unassigned",
            "members": [
                {"name": "Content", "executor": "native", "duty": "Write core articles"},
                {"name": "Content Ops", "executor": "native", "duty": "Write daily content"},
                {"name": "x-content-r2", "executor": "native", "duty": "Maintain X channel"},
            ],
        },
    )
    content, ops, x_member = registered["members"]

    # Private message to unassigned member creates work item, records private message, and dispatches.
    priv = await runtime.swarms.send(
        "alice",
        sid,
        {
            "audience": "member",
            "recipientMemberId": ops["id"],
            "text": "Draft today's launch thread",
            "commandKey": "priv-unassigned-1",
        },
    )
    assert priv["kind"] == "assigned" and priv["memberId"] == ops["id"]
    assert priv["workId"] and priv["taskRevision"] == 1
    page = await runtime.swarms.member_messages("alice", sid, ops["id"])
    assert len(page["items"]) == 1
    assert page["items"][0]["text"] == "Draft today's launch thread"

    # Group @mention with explicit recipientMemberId (e.g., role display name '@X维护' -> 'x-content-r2')
    # also works cleanly for an unassigned member without requiring a pre-existing task_id.
    grp = await runtime.swarms.send(
        "alice",
        sid,
        {
            "recipientMemberId": x_member["id"],
            "text": "@X维护 整理今日推文素材",
            "commandKey": "grp-unassigned-1",
        },
    )
    assert grp["kind"] == "assigned" and grp["memberId"] == x_member["id"]

    await runtime.swarms.advance({"id": "adv-unassigned", "aggregate_id": sid})
    snap = await runtime.swarms.snapshot("alice", sid)
    by_id = {m["id"]: m for m in snap["members"]}
    assert by_id[ops["id"]]["taskId"] is not None
    assert by_id[x_member["id"]]["taskId"] is not None
    assert (await runtime.swarms.member_messages("alice", sid, ops["id"]))["items"][0][
        "taskId"
    ] == by_id[ops["id"]]["taskId"]

    # Group @mention matching a member name containing a space works without explicit recipientMemberId.
    snap = await runtime.swarms.snapshot("alice", sid)
    ops_work = next(w for w in snap["work"] if w["memberId"] == ops["id"])
    await finish_round(runtime, ops_work, 1)
    space_mention = await runtime.swarms.send(
        "alice",
        sid,
        {
            "text": "@Content Ops follow up with metrics",
            "commandKey": "grp-space-name-1",
            "taskRevision": 1,
        },
    )
    assert space_mention["taskId"] == ops_work["task_id"]
    short_mention = await runtime.swarms.send(
        "alice",
        sid,
        {
            "text": "@Content draft homepage copy",
            "commandKey": "grp-short-name-1",
        },
    )
    assert short_mention["kind"] == "assigned" and short_mention["memberId"] == content["id"]

    # Whitespace-only '@' mention must not raise IndexError.
    from roami_agent.storage.swarm_mentions import recipient as resolve_recipient

    latest_snap = await runtime.swarms.snapshot("alice", sid)
    assert resolve_recipient({"text": "@ ", "commandKey": "ws-1"}, latest_snap) == {
        "text": "@ ",
        "commandKey": "ws-1",
    }
    assert resolve_recipient({"text": "@\t", "commandKey": "ws-2"}, latest_snap) == {
        "text": "@\t",
        "commandKey": "ws-2",
    }


async def test_member_registration_model_and_patch_update_without_pausing_team(team):
    runtime, group = team
    sid = group["id"]
    reg = await runtime.swarms.register_members(
        "alice",
        sid,
        {
            "expectedRevision": 1,
            "commandKey": "reg-with-model",
            "members": [
                {
                    "name": "analyst",
                    "executor": "claude",
                    "duty": "Analyze funnel metrics",
                    "model": "model-a",
                }
            ],
        },
    )
    mid = reg["members"][0]["id"]
    snap = await runtime.swarms.snapshot("alice", sid)
    assert snap["members"][0]["model"] == "model-a"

    # Update name, multiline duty, executor, and model without pausing the team.
    patched = await runtime.swarms.update_member(
        "alice",
        sid,
        mid,
        {
            "expectedRevision": snap["revision"],
            "commandKey": "patch-member-1",
            "name": "growth analyst",
            "duty": "Line 1: track daily signups\nLine 2: report blockers",
            "executor": "native",
            "model": "model-b",
        },
    )
    assert patched["member"]["name"] == "growth analyst"
    assert patched["member"]["executor"] == "native"
    assert patched["member"]["model"] == "model-b"
    detail = await runtime.swarms.member("alice", sid, mid)
    assert detail["member"]["duty"] == "Line 1: track daily signups\nLine 2: report blockers"

    # Assign work, then verify running task rejects model change while settled task allows model change
    # and preserves task_id without pausing the team.
    await runtime.swarms.send(
        "alice",
        sid,
        {
            "audience": "member",
            "recipientMemberId": mid,
            "text": "Run report",
            "commandKey": "start-analyst",
        },
    )
    await runtime.swarms.advance({"id": "adv-analyst", "aggregate_id": sid})
    snap = await runtime.swarms.snapshot("alice", sid)
    work = next(w for w in snap["work"] if w["memberId"] == mid)
    assert work["task_id"] is not None

    with pytest.raises(DomainError, match="SWARM_MEMBER_STOP_REQUIRED"):
        await runtime.swarms.update_member(
            "alice",
            sid,
            mid,
            {
                "expectedRevision": snap["revision"],
                "commandKey": "patch-while-running",
                "model": "model-c",
            },
        )

    await finish_round(runtime, work, 1)
    await runtime.db.call(
        lambda db: db.execute(
            "UPDATE jobs SET state='done' WHERE aggregate_id=?", (work["task_id"],)
        ),
        write=True,
    )
    model_only = await runtime.swarms.update_member(
        "alice",
        sid,
        mid,
        {
            "expectedRevision": snap["revision"],
            "commandKey": "patch-model-settled",
            "model": "model-c",
        },
    )
    assert model_only["member"]["model"] == "model-c"
    snap_after = await runtime.swarms.snapshot("alice", sid)
    assert next(w for w in snap_after["work"] if w["memberId"] == mid)["task_id"] == work["task_id"]

    # Switching native -> claude -> native cleanly rebinds a fresh native instance for the new generation
    # and enqueues swarm.advance so the member automatically resumes working on the new executor.
    to_claude = await runtime.swarms.update_member(
        "alice",
        sid,
        mid,
        {
            "expectedRevision": snap_after["revision"],
            "commandKey": "patch-to-claude",
            "executor": "claude",
            "model": "model-c",
        },
    )
    queued_advance = await runtime.db.call(
        lambda db: row(
            db,
            "SELECT id FROM jobs WHERE kind='swarm.advance' AND aggregate_id=? AND state='queued'",
            (sid,),
        )
    )
    assert queued_advance is not None
    back_native = await runtime.swarms.update_member(
        "alice",
        sid,
        mid,
        {
            "expectedRevision": to_claude["revision"],
            "commandKey": "patch-back-native",
            "executor": "native",
            "model": "model-c",
        },
    )
    assert back_native["member"]["executor"] == "native"
    await runtime.swarms.advance({"id": "adv-analyst-rebound", "aggregate_id": sid})
    snap_rebound = await runtime.swarms.snapshot("alice", sid)
    rebound_work = next(w for w in snap_rebound["work"] if w["memberId"] == mid)
    assert rebound_work["task_id"] is not None and rebound_work["task_id"] != work["task_id"]

    # An idle waiting_user member can also switch executor directly without returning 409.
    await finish_round(runtime, rebound_work, 1)
    await runtime.db.call(
        lambda db: db.execute(
            "UPDATE tasks SET state='waiting_user' WHERE id=?", (rebound_work["task_id"],)
        ),
        write=True,
    )
    await runtime.db.call(
        lambda db: db.execute(
            "UPDATE jobs SET state='done' WHERE aggregate_id=?", (rebound_work["task_id"],)
        ),
        write=True,
    )
    switched_idle = await runtime.swarms.update_member(
        "alice",
        sid,
        mid,
        {
            "expectedRevision": snap_rebound["revision"],
            "commandKey": "patch-waiting-user-to-mcode",
            "executor": "mcode",
            "model": "model-c",
        },
    )
    assert switched_idle["member"]["executor"] == "mcode"


async def test_retry_member_relaunches_settled_failed_member_and_rejects_unresolved(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    sid, mid = group["id"], member["id"]
    snap = await runtime.swarms.snapshot("alice", sid)
    async with httpx.AsyncClient(
        transport=host_transport(create_app, runtime), base_url="http://roami.local"
    ) as client:
        # Running member cannot be retried.
        running_resp = await client.post(
            f"/v1/swarms/{sid}/members/{mid}/retry",
            headers={"X-Roami-Owner": "alice"},
            json={"expectedRevision": snap["revision"], "commandKey": "retry-running"},
        )
        assert running_resp.status_code == 409
        assert running_resp.json()["error"]["code"] == "SWARM_MEMBER_RETRY_UNAVAILABLE"

        # Unresolved failed member must not bypass stop confirmation.
        await store.call(
            lambda db: (
                db.execute("UPDATE tasks SET state='failed' WHERE id=?", (work["task_id"],)),
                db.execute(
                    "UPDATE task_attempts SET state='unknown',finished_ms=1,result_json=? WHERE task_id=?",
                    (
                        '{"state":"unknown","outcomeKnown":false,"inputStopped":false}',
                        work["task_id"],
                    ),
                ),
                db.execute("UPDATE jobs SET state='done' WHERE aggregate_id=?", (work["task_id"],)),
            ),
            write=True,
        )
        unknown_resp = await client.post(
            f"/v1/swarms/{sid}/members/{mid}/retry",
            headers={"X-Roami-Owner": "alice"},
            json={"expectedRevision": snap["revision"], "commandKey": "retry-unknown"},
        )
        assert unknown_resp.status_code == 409
        assert unknown_resp.json()["error"]["code"] == "SWARM_MEMBER_STOP_UNCONFIRMED"

        # Settled pre-launch failure (executionStarted=false) cleanly relaunches on a new generation.
        await store.call(
            lambda db: (
                db.execute(
                    "UPDATE task_attempts SET state='failed',finished_ms=2,result_json=? WHERE task_id=?",
                    (
                        '{"state":"failed","summary":"SESSION_INITIAL_LAUNCH_EXITED","executionStarted":false,"outcomeKnown":true,"inputStopped":true}',
                        work["task_id"],
                    ),
                ),
                db.execute(
                    "UPDATE turns SET state='failed' WHERE branch_id IN (SELECT native_branch_id FROM task_attempts WHERE task_id=?)",
                    (work["task_id"],),
                ),
            ),
            write=True,
        )
        retried = await client.post(
            f"/v1/swarms/{sid}/members/{mid}/retry",
            headers={"X-Roami-Owner": "alice"},
            json={"expectedRevision": snap["revision"], "commandKey": "retry-settled"},
        )
        assert retried.status_code == 200
        body = retried.json()["data"]
        assert body["member"]["executionGeneration"] == 2
        # Same commandKey replays idempotently without bumping generation again.
        replayed = await client.post(
            f"/v1/swarms/{sid}/members/{mid}/retry",
            headers={"X-Roami-Owner": "alice"},
            json={"expectedRevision": snap["revision"], "commandKey": "retry-settled"},
        )
        assert replayed.status_code == 200
        assert replayed.json()["data"] == body

    await runtime.swarms.advance({"id": "adv-after-retry", "aggregate_id": sid})
    after = await runtime.swarms.snapshot("alice", sid)
    rebound = next(w for w in after["work"] if w["memberId"] == mid)
    assert rebound["task_id"] is not None and rebound["task_id"] != work["task_id"]


async def test_private_message_to_prelaunch_failed_member_starts_fresh_generation(team, store):
    runtime, group = team
    member, work = await assigned(runtime, group)
    sid, mid = group["id"], member["id"]
    await store.call(
        lambda db: (
            db.execute("UPDATE tasks SET state='failed' WHERE id=?", (work["task_id"],)),
            db.execute(
                "UPDATE task_attempts SET state='failed',finished_ms=2,result_json=? WHERE task_id=?",
                (
                    '{"state":"failed","summary":"WORKSPACE_PRIOR_RESULT_MISSING","executionStarted":false,"outcomeKnown":true,"inputStopped":true}',
                    work["task_id"],
                ),
            ),
            db.execute("UPDATE jobs SET state='done' WHERE aggregate_id=?", (work["task_id"],)),
        ),
        write=True,
    )
    delivery = await runtime.swarms.send(
        "alice",
        sid,
        {
            "audience": "member",
            "recipientMemberId": mid,
            "text": "Please restart and analyze the data",
            "commandKey": "wake-prelaunch-failed",
        },
    )
    assert delivery["kind"] == "assigned"
    assert delivery["recipients"][0]["taskId"] is None
    await runtime.swarms.advance({"id": "adv-after-wake", "aggregate_id": sid})
    after = await runtime.swarms.snapshot("alice", sid)
    rebound = next(w for w in after["work"] if w["memberId"] == mid)
    assert rebound["task_id"] is not None and rebound["task_id"] != work["task_id"]
