"""Verify all six resident CLI executors are eligible for Main, team members, revival, and reconciliation."""

import copy
import json
from importlib.util import find_spec
from types import SimpleNamespace

import httpx
import pytest
from swarm_socket_fixtures import host_transport
from test_native_main import fixture_binding, stopped
from test_swarm_provider_generations import prepared

from roami_agent.app import create_app as create_agent_app
from roami_agent.executors import roami_cli
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.protocol.errors import DomainError
from roami_agent.providers.native_revival import (
    REBUILD_SESSION_TITLE,
    RESTORE_SESSION_TITLE,
    prepare_rebuild,
    prepare_revival,
)

has_product = find_spec("roami_okr") is not None
pytest_plugins = ["test_project_main_wakeup", "test_swarm_delegations"] if has_product else []
requires_product = pytest.mark.skipif(not has_product, reason="requires the product wheel")

ALL_CLI_EXECUTORS = ("claude", "codex", "antigravity", "pi", "opencode", "mcode")


@requires_product
@pytest.mark.parametrize("executor", ALL_CLI_EXECUTORS)
async def test_project_main_http_accepts_all_six_cli_executors(wake_runtime, monkeypatch, executor):
    from test_project_main_execution import setup_main

    from roami_okr.runtime import create_app as create_okr_app

    runtime, main, spec, proof, _ = await setup_main(wake_runtime, monkeypatch)
    proof["executor"] = executor
    if executor == "mcode":
        proof["sessionBinding"]["providerConversationId"] = "mvs_" + "a" * 32
    spec["executor"] = executor
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_okr_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        url = f"/v1/conversations/{main['id']}/execution"
        response = await client.put(url, json=spec)
        assert response.status_code == 200, response.text
        assert response.json()["data"]["executor"] == executor


@requires_product
@pytest.mark.parametrize("invalid", ["shell", "terminal", "roami", "native", "auto", "INVALID", ""])
async def test_project_main_http_rejects_invalid_executors(wake_runtime, monkeypatch, invalid):
    from test_project_main_execution import setup_main

    from roami_okr.runtime import create_app as create_okr_app

    runtime, main, spec, _, _ = await setup_main(wake_runtime, monkeypatch)
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_okr_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        url = f"/v1/conversations/{main['id']}/execution"
        response = await client.put(url, json={**spec, "executor": invalid})
        assert response.status_code == 422, response.text


@requires_product
@pytest.mark.parametrize("executor", (*ALL_CLI_EXECUTORS, "native"))
async def test_team_member_registration_accepts_all_six_cli_and_native(delegated_team, executor):
    runtime, _, team, _, _, _, _ = delegated_team
    snapshot = await runtime.swarms.snapshot("alice", team["id"], include_memory=False)
    async with httpx.AsyncClient(
        transport=host_transport(create_agent_app, runtime),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        response = await client.post(
            f"/v1/swarms/{team['id']}/members",
            json={
                "commandKey": f"add-{executor}",
                "expectedRevision": snapshot["revision"],
                "members": [{"name": f"role-{executor}", "executor": executor, "duty": "Ship"}],
            },
        )
        assert response.status_code == 200, response.text
        added = [m for m in response.json()["data"]["members"] if m["name"] == f"role-{executor}"]
        assert len(added) == 1 and added[0]["executor"] == executor


@requires_product
@pytest.mark.parametrize("invalid", ["shell", "terminal", "roami", "auto", "INVALID"])
async def test_team_member_registration_rejects_invalid_executors(delegated_team, invalid):
    runtime, _, team, _, _, _, _ = delegated_team
    snapshot = await runtime.swarms.snapshot("alice", team["id"], include_memory=False)
    async with httpx.AsyncClient(
        transport=host_transport(create_agent_app, runtime),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        response = await client.post(
            f"/v1/swarms/{team['id']}/members",
            json={
                "commandKey": f"bad-{invalid}",
                "expectedRevision": snapshot["revision"],
                "members": [{"name": "bad-role", "executor": invalid, "duty": "Ship"}],
            },
        )
        assert response.status_code in {400, 422}, response.text


@pytest.mark.parametrize("executor", ("antigravity", "pi", "opencode", "mcode"))
async def test_native_revival_and_rebuild_support_new_cli_executors(executor):
    original = fixture_binding()
    original["executor"] = executor
    if executor == "mcode":
        original["provider_id"] = original["binding"]["providerConversationId"] = "mvs_" + "a" * 32
    original["binding"].update(
        {
            "hostProof": "host-proof-a",
            "directoryProof": "dir-proof-a",
            "providerHome": "/home/test",
            "providerHomeProof": "home-proof-a",
            "providerHomeExplicit": executor == "mcode",
        }
    )
    original["binding_json"] = json.dumps(original["binding"])
    original["generation"] = 1

    revived = prepared("native-restore-key", session="restored-session", model=original["model"])
    revived["executor"] = executor
    revived["sessionBinding"]["nativeProcessIdentity"] = "linux:22:100"
    revived["sessionBinding"]["providerConversationId"] = original["provider_id"]
    revived["sessionBinding"]["hostProof"] = original["binding"]["hostProof"]
    revived["sessionBinding"]["directory"] = original["binding"]["directory"]
    revived["sessionBinding"]["directoryProof"] = original["binding"]["directoryProof"]
    revived["sessionBinding"]["providerHome"] = original["binding"]["providerHome"]
    revived["sessionBinding"]["providerHomeProof"] = original["binding"]["providerHomeProof"]
    revived["sessionBinding"]["providerHomeExplicit"] = original["binding"]["providerHomeExplicit"]

    seen_launch = []

    async def revival_cmd(sub, *args, spec=None):
        if sub == "status":
            key = args[1]
            if key == original["launch_key"]:
                return stopped(original)
            return {
                "state": "succeeded",
                "session": "restored-session",
                "result": {"state": "succeeded", "inputStopped": True, "outcomeKnown": True},
            }
        if sub == "launch":
            seen_launch.append(spec)
            revived["launchKey"] = spec["key"]
            revived["recoveredFrom"] = original["launch_key"]
            return {
                "state": "succeeded",
                "session": "restored-session",
                "recoveryLaunchKey": spec["key"],
                "recoverySourceKey": original["launch_key"],
                "result": {"state": "succeeded", "inputStopped": True, "outcomeKnown": True},
            }
        if sub == "prepared":
            return copy.deepcopy(revived)
        raise AssertionError(sub)

    proof = await prepare_revival(revival_cmd, original)
    assert proof["executor"] == executor
    assert seen_launch[0]["executor"] == executor
    assert seen_launch[0]["timeoutSeconds"] == 120

    rebuilt = prepared("native-rebuild-key", session="rebuilt-session", model=original["model"])
    rebuilt["executor"] = executor
    rebuilt["sessionBinding"]["nativeProcessIdentity"] = "linux:23:100"
    rebuilt["sessionBinding"]["providerConversationId"] = (
        "mvs_" + "b" * 32 if executor == "mcode" else "fresh-provider-id"
    )
    rebuilt["sessionBinding"]["hostProof"] = original["binding"]["hostProof"]
    rebuilt["sessionBinding"]["directory"] = original["binding"]["directory"]
    rebuilt["sessionBinding"]["directoryProof"] = original["binding"]["directoryProof"]
    rebuilt["sessionBinding"]["providerHome"] = original["binding"]["providerHome"]
    rebuilt["sessionBinding"]["providerHomeProof"] = original["binding"]["providerHomeProof"]
    rebuilt["sessionBinding"]["providerHomeExplicit"] = original["binding"]["providerHomeExplicit"]
    rebuilt["workspace"] = {"directory": original["binding"]["directory"]}

    async def rebuild_cmd(sub, *args, spec=None):
        if sub == "status":
            key = args[1]
            if key == original["launch_key"]:
                return {
                    **stopped(original),
                    "specPermission": "auto",
                    "specAllowMetered": False,
                    "sessionClosed": True,
                }
            return {
                "state": "succeeded",
                "session": "rebuilt-session",
                "result": {"state": "succeeded", "inputStopped": True, "outcomeKnown": True},
            }
        if sub == "launch":
            assert spec["timeoutSeconds"] == 120
            rebuilt["launchKey"] = spec["key"]
            return {
                "state": "succeeded",
                "session": "rebuilt-session",
                "result": {"state": "succeeded", "inputStopped": True, "outcomeKnown": True},
            }
        if sub == "prepared":
            return copy.deepcopy(rebuilt)
        raise AssertionError(sub)

    rebuilt_proof = await prepare_rebuild(rebuild_cmd, original, fence="fence-1")
    assert rebuilt_proof["executor"] == executor


@pytest.mark.parametrize("invalid", ("native", "shell", "roami"))
async def test_native_revival_rejects_non_cli_executors(invalid):
    original = fixture_binding()
    original["executor"] = invalid
    original["binding_json"] = json.dumps(original["binding"])
    original["generation"] = 1

    async def forbidden(*_args, **_kwargs):
        raise AssertionError("should fail before invoking CLI")

    with pytest.raises(DomainError, match="SESSION_RECOVERY_BINDING_CONFLICT"):
        await prepare_revival(forbidden, original)
    with pytest.raises(DomainError, match="SESSION_RECOVERY_BINDING_CONFLICT"):
        await prepare_rebuild(forbidden, original, fence="fence-1")


@pytest.mark.parametrize("executor", ("antigravity", "pi", "opencode", "mcode"))
async def test_reconcile_observation_runs_for_all_cli_executors(store, monkeypatch, executor):
    settings = SimpleNamespace(
        cli_bin="roami", launch_timeout_seconds=30, provider_key_environments=lambda: set()
    )
    runner = CodingExecutor(store, settings)
    runner._reconciliation_budget = 1
    reconciled = []

    async def fake_call(fn, **_kwargs):
        return {"id": "run-1"}

    async def fake_command(sub, *args, **_kwargs):
        reconciled.append((sub, args))
        return {
            "state": "succeeded",
            "result": {
                "state": "succeeded",
                "summary": "done",
                "inputStopped": True,
                "outcomeKnown": True,
            },
        }

    async def fake_record(*_args, **_kwargs):
        return None

    monkeypatch.setattr(store, "call", fake_call)
    monkeypatch.setattr(runner, "command", fake_command)
    monkeypatch.setattr(runner, "record", fake_record)

    task = {"intent_json": json.dumps({"executor": executor})}
    run = {"id": "run-1", "launch_id": "launch-1"}
    checked = await runner.reconcile_observation(task, run, {"state": "unknown"})
    assert reconciled == [("reconcile-session", ("--key", "launch-1"))]
    assert checked["state"] == "succeeded"


@pytest.mark.parametrize(
    ("sub", "args", "title", "stderr", "expected"),
    [
        ("close", ("--key", "origin"), None, "SESSION_NOT_IDLE", "SESSION_NOT_IDLE"),
        (
            "launch",
            ("--file", "-"),
            REBUILD_SESSION_TITLE,
            "LAUNCH_KEY_CONFLICT",
            "LAUNCH_KEY_CONFLICT",
        ),
        (
            "launch",
            ("--file", "-"),
            RESTORE_SESSION_TITLE,
            "LAUNCH_KEY_CONFLICT",
            "LAUNCH_KEY_CONFLICT",
        ),
        (
            "launch",
            ("--file", "-"),
            "regular task",
            "LAUNCH_KEY_CONFLICT",
            "CODING_EXECUTOR_UNAVAILABLE",
        ),
    ],
)
async def test_cli_maps_recovery_stderr(monkeypatch, sub, args, title, stderr, expected):
    async def rejected(*_args, **_kwargs):
        return {"exitCode": 1, "stderr": stderr + "\n"}

    monkeypatch.setattr(roami_cli, "execute", rejected)
    settings = SimpleNamespace(
        cli_bin="roami", launch_timeout_seconds=30, provider_key_environments=lambda: set()
    )
    with pytest.raises(DomainError) as exc:
        await CodingExecutor(None, settings).command(
            sub, *args, spec={"title": title} if title else None
        )
    assert exc.value.code == expected


async def test_mcode_preserves_draft_as_admission_rejection(store, monkeypatch):
    async def reject_draft(*args, **kwargs):
        return {"exitCode": 1, "stderr": "MCODE_DRAFT_PENDING\n"}

    monkeypatch.setattr(roami_cli, "execute", reject_draft)
    settings = SimpleNamespace(
        cli_bin="roami", launch_timeout_seconds=30, provider_key_environments=lambda: set()
    )
    with pytest.raises(DomainError, match="MCODE_DRAFT_PENDING"):
        await CodingExecutor(store, settings).command(
            "launch", "--file", "-", spec={"executor": "mcode"}
        )


async def test_migration_0052_upgrades_coordinator_providers_executor_constraint(
    tmp_path, monkeypatch
):
    import sqlite3

    from roami_agent.conversation.transcript import Conversations
    from roami_agent.storage import database as database_module
    from roami_agent.storage import migrations as migrations_module
    from roami_agent.storage.database import Database, row

    db_path = tmp_path / "database/agents/v51-upgrade.db"
    with monkeypatch.context() as old:
        old.setattr(migrations_module, "SCHEMA_VERSION", 51)
        old.setattr(database_module, "SCHEMA_VERSION", 51)
        old_store = Database(db_path, tmp_path, managed=False)
        await old_store.open()
        try:
            conv = await Conversations(old_store).create("alice", title="Main")
            conv_id = conv["id"]
            await old_store.call(
                lambda db: db.execute(
                    "INSERT INTO coordinator_providers VALUES("
                    "'alice',?,1,'claude','free','lk-1','s-1','p-1','{}',1)",
                    (conv_id,),
                ),
                write=True,
            )
            with pytest.raises(sqlite3.IntegrityError):
                await old_store.call(
                    lambda db: db.execute(
                        "INSERT INTO coordinator_providers VALUES("
                        "'alice',?,2,'antigravity','free','lk-2','s-2','p-1','{}',2)",
                        (conv_id,),
                    ),
                    write=True,
                )
        finally:
            await old_store.close()

    upgraded = Database(db_path, tmp_path, managed=False)
    await upgraded.open()
    try:
        version = await upgraded.call(
            lambda db: row(db, "SELECT MAX(version) AS v FROM schema_meta")["v"]
        )
        assert version == migrations_module.SCHEMA_VERSION
        for gen, executor in enumerate(("antigravity", "pi", "opencode"), start=2):
            await upgraded.call(
                lambda db, g=gen, ex=executor: db.execute(
                    "INSERT INTO coordinator_providers VALUES("
                    "'alice',?,?,?,'free',?,?,'p-1','{}',?)",
                    (conv_id, g, ex, f"lk-{g}", f"s-{g}", g),
                ),
                write=True,
            )
        with pytest.raises(sqlite3.IntegrityError):
            await upgraded.call(
                lambda db: db.execute(
                    "INSERT INTO coordinator_providers VALUES("
                    "'alice',?,9,'native','free','lk-9','s-9','p-1','{}',9)",
                    (conv_id,),
                ),
                write=True,
            )
        rows = await upgraded.call(
            lambda db: db.execute(
                "SELECT generation,executor FROM coordinator_providers ORDER BY generation"
            ).fetchall()
        )
        assert [(r["generation"], r["executor"]) for r in rows] == [
            (1, "claude"),
            (2, "antigravity"),
            (3, "pi"),
            (4, "opencode"),
        ]
    finally:
        await upgraded.close()


async def test_mcode_provider_id_rejects_embedded_nul(store):
    import sqlite3

    from roami_agent.conversation.transcript import Conversations

    conv = await Conversations(store).create("alice", title="Main")
    valid = "mvs_" + "a" * 32
    invalid = valid + "\0tail"

    def insert(db, provider_id):
        db.execute(
            "INSERT INTO coordinator_providers VALUES("
            "'alice',?,1,'mcode','free','lk-mcode','s-mcode',?,'{}',1)",
            (conv["id"], provider_id),
        )

    with pytest.raises(sqlite3.IntegrityError, match="INVALID_MCODE_CONVERSATION_ID"):
        await store.call(lambda db: insert(db, invalid), write=True)
    await store.call(lambda db: insert(db, valid), write=True)
    with pytest.raises(sqlite3.IntegrityError, match="INVALID_MCODE_CONVERSATION_ID"):
        await store.call(
            lambda db: db.execute(
                "UPDATE coordinator_providers SET provider_id=? WHERE conversation_id=?",
                (invalid, conv["id"]),
            ),
            write=True,
        )


@requires_product
async def test_swarm_list_session_owners_separates_no_work_member_generations_from_main(
    delegated_team,
):
    runtime, _, team, _, _, _, _ = delegated_team
    snapshot = await runtime.swarms.snapshot("alice", team["id"], include_memory=False)
    member = snapshot["members"][0]
    conv_id = snapshot["mainConversationId"]

    def seed(db):
        db.execute("UPDATE swarm_members SET model='free' WHERE id=?", (member["id"],))
        for gen, sid in ((1, "main-gen-1"), (2, "main-gen-2")):
            db.execute(
                "INSERT INTO coordinator_providers VALUES("
                "'alice',?,?,'claude','free',?,?,'main-provider','{}',?)",
                (conv_id, gen, f"main-lk-{gen}", sid, gen),
            )
        for gen, sid in ((1, "member-gen-1"), (2, "member-gen-2")):
            db.execute(
                "UPDATE swarm_members SET execution_generation=? WHERE id=?",
                (gen, member["id"]),
            )
            db.execute(
                "INSERT INTO swarm_member_provider_generations("
                "swarm_id,member_id,owner_id,generation,executor,model,launch_key,session_id,"
                "provider_id,binding_json,workspace_json,created_ms"
                ") VALUES(?,?,'alice',?,?,'free',?,?,'member-provider','{}','{}',?)",
                (team["id"], member["id"], gen, member["executor"], f"mem-lk-{gen}", sid, gen),
            )

    await runtime.db.call(seed, write=True)
    listed = next(item for item in await runtime.swarms.list("alice") if item["id"] == team["id"])
    owners = listed["sessionOwners"]
    assert owners["main-gen-1"] == {"role": "main"}
    assert owners["main-gen-2"] == {"role": "main"}
    assert owners["member-gen-1"] == {
        "role": "member",
        "memberId": member["id"],
        "memberName": member["name"],
    }
    assert owners["member-gen-2"] == {
        "role": "member",
        "memberId": member["id"],
        "memberName": member["name"],
    }
    assert {"main-gen-1", "main-gen-2", "member-gen-1", "member-gen-2"} <= set(listed["sessionIds"])
