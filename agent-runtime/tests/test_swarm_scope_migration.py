"""Upgrade real old collaboration facts without replaying work or changing identity."""

import asyncio
import hashlib
import json
import sqlite3

import pytest

from roami_agent.conversation.project_identity import home_exclusions
from roami_agent.conversation.transcript import Conversations
from roami_agent.coordinator.main import open_main, swarm_leader
from roami_agent.dispatch.swarm_plans import SwarmPlans
from roami_agent.dispatch.tasks import Tasks
from roami_agent.protocol.serialization import encoded
from roami_agent.storage import database as database_module
from roami_agent.storage import migrations
from roami_agent.storage.database import Database, row, rows


def command(db, owner, key, payload, receipt):
    db.execute(
        "INSERT INTO swarm_commands VALUES(?,?,?,?)",
        (owner, key, hashlib.sha256(encoded(payload).encode()).hexdigest(), encoded(receipt)),
    )


async def legacy_database(tmp_path, monkeypatch):
    root = tmp_path / "legacy"
    path = root / "database/agents/runtime.db"
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", 22)
        old.setattr(database_module, "SCHEMA_VERSION", 22)
        database = database_module.Database(path, root, managed=False)
        await database.open()
    conversations = Conversations(database)

    def seed(db):
        result = []
        for suffix, pid in [("a", "project-a"), ("b", "project-b")]:
            main = Conversations._new(db, "alice", "Original " + suffix)
            db.execute(
                "INSERT INTO project_okr_conversations VALUES(?,?,?)", (main["id"], "alice", pid)
            )
            if suffix == "a":
                db.execute(
                    "INSERT INTO project_okr_mains VALUES(?,?,?)", ("alice", pid, main["id"])
                )
            sid = "sw-" + suffix * 32
            target = {"kind": "project", "projectId": pid}
            db.execute(
                "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,created_ms,updated_ms) VALUES(?,'alice',?,?,?, ?,1,1)",
                (sid, "Original " + suffix, main["id"], "Original goal", encoded(target)),
            )
            spec = {
                "name": "Original " + suffix,
                "goal": "Original goal",
                "target": target,
                "mainConversationId": main["id"],
                "commandKey": "create-" + suffix,
            }
            receipt = {"id": sid, "mainConversationId": main["id"], "revision": 1}
            command(db, "alice", spec["commandKey"], spec, receipt)
            result.append({"id": sid, "main": main, "spec": spec, "receipt": receipt})
        return result

    groups = await database.call(seed, write=True)
    sent = await conversations.accept(
        "alice", groups[0]["main"]["id"], "swarm.message:message", "Review old A"
    )
    task = await Tasks(database, conversations).create(
        "alice",
        groups[0]["main"]["id"],
        "Original task",
        key="original-task",
        executor="codex",
        origin_message_id=sent["messageId"],
    )

    def history(db):
        sid = groups[0]["id"]
        db.execute(
            "UPDATE swarm_groups SET origin_message_id=? WHERE id=?", (sent["messageId"], sid)
        )
        db.execute(
            "INSERT INTO swarm_work_items(id,swarm_id,member_name,executor,title,goal,acceptance,task_id) VALUES('original-work',?,'analysis','codex','Analyze','Read original','Verify',?)",
            (sid, task["id"]),
        )
        db.execute(
            "INSERT INTO swarm_members(id,swarm_id,name,executor,duty,current_work_id,created_ms) VALUES('original-member',?,'analysis','codex','Original role','original-work',1)",
            (sid,),
        )
        db.execute("INSERT INTO swarm_member_work VALUES('original-member','original-work')")
        db.execute(
            "INSERT INTO swarm_member_rounds(member_id,task_id,revision,source_message_id,request_text,created_ms) VALUES('original-member',?,1,?,'Original assignment',1)",
            (task["id"], sent["messageId"]),
        )
        post = db.execute(
            "INSERT INTO swarm_posts(swarm_id,author,text,created_ms) VALUES(?,'human','Review old A',1)",
            (sid,),
        ).lastrowid
        command(
            db,
            "alice",
            "message",
            {"swarmId": sid, "commandKey": "message", "text": "Review old A", "binding": None},
            {"id": post, "swarmId": sid},
        )
        db.execute(
            "INSERT INTO swarm_memories VALUES(?,?,?,?,?)",
            (sid, "Original team knowledge", "original-hash", 1, "alice"),
        )

    await database.call(history, write=True)

    def legacy_schema(db):
        db.execute(
            "CREATE VIEW legacy_team_messages AS SELECT g.id,p.text FROM swarm_groups g JOIN swarm_posts p ON p.swarm_id=g.id"
        )
        db.execute("CREATE INDEX legacy_team_goal ON swarm_groups(goal)")

    await database.call(legacy_schema, write=True)
    await database.close()
    return root, path, groups, {"kind": "message", **sent, "reused": True}


def facts(db):
    result = {}
    for (table,) in db.execute(
        "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'"
    ):
        if table in {"schema_meta", "swarm_groups", "swarm_commands", "swarm_posts"}:
            continue
        result[table] = sorted(
            [tuple(row) for row in db.execute('SELECT * FROM "' + table + '"')], key=repr
        )
    return result


async def test_schema22_upgrade_keeps_all_facts_and_old_unknown_message_receipt(
    tmp_path, monkeypatch
):
    current_schema = migrations.SCHEMA_VERSION
    monkeypatch.setattr(migrations, "SCHEMA_VERSION", 28)
    monkeypatch.setattr(database_module, "SCHEMA_VERSION", 28)
    root, path, groups, sent = await legacy_database(tmp_path, monkeypatch)
    with sqlite3.connect(path) as before:
        original = facts(before)
        commands = before.execute(
            "SELECT owner_id,command_key,digest,receipt_json FROM swarm_commands ORDER BY command_key"
        ).fetchall()
        triggers = before.execute(
            "SELECT name,sql FROM sqlite_master WHERE type='trigger'"
        ).fetchall()
        views = before.execute("SELECT name,sql FROM sqlite_master WHERE type='view'").fetchall()
    upgraded = database_module.Database(path, root, managed=False)
    await upgraded.open()
    try:
        current = await upgraded.call(facts)
        assert current.pop("swarm_post_routes") == []
        assert current.pop("swarm_inbox") == []
        assert current.pop("swarm_goal_delegations") == []
        assert current.pop("swarm_coordination_batches") == []
        assert current.pop("swarm_coordination_inputs") == []
        assert current.pop("swarm_coordination_results") == []
        assert current.pop("swarm_result_observations") == []
        for table in (
            "swarm_publication_items",
            "swarm_publication_versions",
            "swarm_publication_reviews",
            "swarm_publication_source_files",
        ):
            assert current.pop(table) == []
        assert current == original
        assert (
            await upgraded.call(
                lambda db: [
                    tuple(row)
                    for row in db.execute(
                        "SELECT owner_id,command_key,digest,receipt_json FROM swarm_commands ORDER BY command_key"
                    )
                ]
            )
            == commands
        )
        assert await upgraded.call(lambda db: db.execute("PRAGMA foreign_keys").fetchone()[0]) == 1
        assert (
            await upgraded.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall()) == []
        )
        for name, sql in triggers:
            assert (
                await upgraded.call(
                    lambda db, name=name: db.execute(
                        "SELECT sql FROM sqlite_master WHERE type='trigger' AND name=?", (name,)
                    ).fetchone()[0]
                )
                == sql
            )
        for name, sql in views:
            assert (
                await upgraded.call(
                    lambda db, name=name: db.execute(
                        "SELECT sql FROM sqlite_master WHERE type='view' AND name=?", (name,)
                    ).fetchone()[0]
                )
                == sql
            )
        assert (
            await upgraded.call(
                lambda db: db.execute(
                    "SELECT name FROM sqlite_master WHERE type='index' AND name='legacy_team_goal'"
                ).fetchone()[0]
            )
            == "legacy_team_goal"
        )
        # Historical facts are checked at v28; current services require the latest schema.
        await upgraded.close()
        monkeypatch.setattr(migrations, "SCHEMA_VERSION", current_schema)
        monkeypatch.setattr(database_module, "SCHEMA_VERSION", current_schema)
        upgraded = database_module.Database(path, root, managed=False)
        await upgraded.open()
        conv = Conversations(upgraded, home_exclusions=home_exclusions)
        swarms = SwarmPlans(
            upgraded, Tasks(upgraded, conv), conv, asyncio.Event(), open_leader=swarm_leader(conv)
        )
        assert await swarms.create("alice", groups[0]["spec"]) == groups[0]["receipt"]
        restored = await open_main(conv, "alice", "project-b", swarm_id=groups[1]["id"])
        assert restored["id"] == groups[1]["main"]["id"]
        assert await swarms.create("alice", groups[1]["spec"]) == groups[1]["receipt"]

        class Intake:
            async def submit(self, owner, cid, key, text, *, commit_message):
                def check(db, write):
                    def accept(db, delivery_key):
                        assert delivery_key == "swarm.message:message"
                        return write(db, delivery_key)

                    return commit_message(db, accept)

                return {
                    "kind": "message",
                    **await conv.accept(owner, cid, key, text, commit_message=check),
                }

        swarms.chat = Intake()
        before_messages = await upgraded.call(
            lambda db: db.execute("SELECT count(*) FROM messages").fetchone()[0]
        )
        assert (
            await swarms.send(
                "alice", groups[0]["id"], {"commandKey": "message", "text": "Review old A"}
            )
            == sent
        )
        assert (
            await swarms.send(
                "alice", groups[0]["id"], {"commandKey": "message", "text": "Review old A"}
            )
            == sent
        )
        assert (
            await upgraded.call(
                lambda db: db.execute("SELECT count(*) FROM messages").fetchone()[0]
            )
            == before_messages
        )
        assert await upgraded.call(
            lambda db: row(db, "SELECT scope_id FROM swarm_groups WHERE id=?", (groups[1]["id"],))
        ) == {"scope_id": "project-b"}
    finally:
        await upgraded.close()


@pytest.mark.parametrize("failure", ["sql", "foreign_key"])
async def test_scope_rebuild_rolls_back_every_object_and_restores_foreign_keys(
    tmp_path, monkeypatch, failure
):
    _, path, _, _ = await legacy_database(tmp_path, monkeypatch)
    db = sqlite3.connect(path, isolation_level=None)
    db.execute("PRAGMA foreign_keys=ON")
    schema = db.execute(
        "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name"
    ).fetchall()
    original = facts(db)
    source = migrations.schema_file
    invalid = (
        "SELECT missing;"
        if failure == "sql"
        else "INSERT INTO swarm_posts(swarm_id,author,text,created_ms) VALUES('missing','human','must rollback',1);"
    )
    with monkeypatch.context() as changed:
        changed.setattr(
            migrations,
            "schema_file",
            lambda name: (
                source(name) + invalid if name == migrations.UPGRADES[23] else source(name)
            ),
        )
        with pytest.raises((sqlite3.OperationalError, RuntimeError)):
            migrations.upgrade_schema(db, 22)
    assert db.execute("PRAGMA foreign_keys").fetchone()[0] == 1
    assert not db.in_transaction
    assert db.execute("SELECT max(version) FROM schema_meta").fetchone()[0] == 22
    assert (
        db.execute(
            "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name"
        ).fetchall()
        == schema
    )
    assert facts(db) == original
    migrations.upgrade_schema(db, 22)
    assert (
        db.execute("SELECT max(version) FROM schema_meta").fetchone()[0]
        == migrations.SCHEMA_VERSION
    )
    assert db.execute("PRAGMA foreign_key_check").fetchall() == []
    db.close()


async def test_unmapped_old_create_key_cannot_create_a_replacement_team(tmp_path, monkeypatch):
    root, path, groups, _ = await legacy_database(tmp_path, monkeypatch)
    store = database_module.Database(path, root, managed=False)
    await store.open()
    try:

        def replacement(db):
            main = Conversations._new(db, "alice", "Separate canonical Main")
            db.execute(
                "INSERT INTO project_conversations VALUES(?,?,?)",
                (main["id"], "alice", "project-b"),
            )
            db.execute(
                "INSERT INTO project_mains VALUES(?,?,?)", ("alice", "project-b", main["id"])
            )

        await store.call(replacement, write=True)
        conv = Conversations(store, home_exclusions=home_exclusions)
        swarms = SwarmPlans(
            store, Tasks(store, conv), conv, asyncio.Event(), open_leader=swarm_leader(conv)
        )
        from roami_agent.protocol.errors import DomainError

        with pytest.raises(DomainError, match="REQUEST_KEY_CONFLICT"):
            await swarms.create(
                "alice",
                {
                    key: value
                    for key, value in groups[1]["spec"].items()
                    if key != "mainConversationId"
                },
            )
        assert (
            await store.call(
                lambda db: db.execute("SELECT count(*) FROM swarm_groups").fetchone()[0]
            )
            == 2
        )
        assert await store.call(
            lambda db: row(db, "SELECT scope_id FROM swarm_groups WHERE id=?", (groups[1]["id"],))
        ) == {"scope_id": None}
    finally:
        await store.close()


@pytest.mark.parametrize("old_version", [36, 37, 38, 39])
async def test_upgrade_preserves_project_main_provider_and_review_bindings(
    tmp_path, monkeypatch, old_version
):
    path = tmp_path / "runtime.db"
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", old_version)
        old.setattr(database_module, "SCHEMA_VERSION", old_version)
        database = database_module.Database(path, tmp_path, managed=False)
        await database.open()

    def seed(db):
        cid = Conversations._new(db, "alice", "Original project Main")["id"]
        prefix = "project" if old_version >= 38 else "project_okr"
        db.execute(f"INSERT INTO {prefix}_conversations VALUES(?,'alice','project')", (cid,))
        db.execute(f"INSERT INTO {prefix}_mains VALUES('alice','project',?)", (cid,))
        db.execute(
            f"INSERT INTO {prefix}_main_providers VALUES('alice','project',?,"
            "1,'codex','saved-model','launch','session','provider','{}',10)",
            (cid,),
        )
        db.execute(
            f"INSERT INTO {prefix}_main_review_models VALUES('alice','project',?,'review',1,3)",
            (cid,),
        )
        db.execute(
            "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,"
            "created_ms,updated_ms,scope_project_id) VALUES('sw-original','alice','Original',?,"
            "'Goal',?,1,1,'project')",
            (cid, encoded({"kind": "project", "projectId": "project"})),
        )
        if old_version >= 39:
            db.execute(
                "INSERT INTO background_health(owner_id,kind,scope_id,failures) "
                "VALUES('alice','goal','sw-original',3)"
            )
        return cid

    try:
        cid = await database.call(seed, write=True)
    finally:
        await database.close()

    upgraded = database_module.Database(path, tmp_path, managed=False)
    await upgraded.open()
    try:
        assert await upgraded.call(
            lambda db: rows(
                db,
                "SELECT version FROM schema_meta WHERE version BETWEEN 37 AND 40 ORDER BY version",
            )
        ) == [{"version": 37}, {"version": 38}, {"version": 39}, {"version": 40}]
        assert await upgraded.call(
            lambda db: row(
                db,
                "SELECT name FROM pragma_table_info('swarm_work_items') "
                "WHERE name='dispatch_error_since_ms'",
            )
        ) == {"name": "dispatch_error_since_ms"}
        assert await upgraded.call(
            lambda db: row(
                db,
                "SELECT name FROM pragma_table_info('conversation_reads') "
                "WHERE name='system_event_cursor'",
            )
        ) == {"name": "system_event_cursor"}
        assert await upgraded.call(
            lambda db: rows(db, "SELECT failures FROM background_health WHERE owner_id='alice'")
        ) == ([{"failures": 3}] if old_version >= 39 else [])
        assert await upgraded.call(
            lambda db: row(
                db, "SELECT name FROM sqlite_schema WHERE type='index' AND name='events_task'"
            )
        ) == {"name": "events_task"}
        assert await upgraded.call(
            lambda db: row(
                db,
                "SELECT conversation_id,scope_kind,scope_id FROM swarm_groups WHERE id='sw-original'",
            )
        ) == {"conversation_id": cid, "scope_kind": "project", "scope_id": "project"}
        assert await upgraded.call(
            lambda db: row(db, "SELECT conversation_id,session_id,model FROM coordinator_providers")
        ) == {"conversation_id": cid, "session_id": "session", "model": "saved-model"}
        assert await upgraded.call(
            lambda db: row(
                db, "SELECT conversation_id,model,revision FROM coordinator_review_models"
            )
        ) == {"conversation_id": cid, "model": "review", "revision": 3}
        assert not await upgraded.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall())
        assert not await upgraded.call(
            lambda db: db.execute(
                "SELECT name FROM sqlite_schema WHERE instr(lower(sql), 'project_okr') > 0"
            ).fetchall()
        )
        with pytest.raises(sqlite3.IntegrityError, match="SWARM_SCOPE_CONFLICT"):
            await upgraded.call(
                lambda db: db.execute(
                    "UPDATE swarm_groups SET scope_kind=NULL,scope_id=NULL WHERE id='sw-original'"
                ),
                write=True,
            )
    finally:
        await upgraded.close()


async def test_schema25_failure_and_retry_preserve_old_data_without_legacy_grants(
    tmp_path, monkeypatch
):
    monkeypatch.setattr(migrations, "SCHEMA_VERSION", 28)
    _, path, _, _ = await legacy_database(tmp_path, monkeypatch)
    db = sqlite3.connect(path, isolation_level=None)
    db.execute("PRAGMA foreign_keys=ON")
    try:
        with monkeypatch.context() as previous:
            previous.setattr(migrations, "SCHEMA_VERSION", 24)
            migrations.upgrade_schema(db, 22)
        original = facts(db)
        objects = db.execute(
            "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name"
        ).fetchall()
        source = migrations.schema_file
        with monkeypatch.context() as failure:
            failure.setattr(
                migrations,
                "schema_file",
                lambda name: (
                    source(name) + "\nSELECT missing_delegation_source;"
                    if name == migrations.UPGRADES[25]
                    else source(name)
                ),
            )
            with pytest.raises(sqlite3.OperationalError, match="missing_delegation_source"):
                migrations.upgrade_schema(db, 24)
        assert db.execute("SELECT max(version) FROM schema_meta").fetchone()[0] == 24
        assert not db.in_transaction
        assert (
            db.execute(
                "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name"
            ).fetchall()
            == objects
        )
        assert facts(db) == original
        migrations.upgrade_schema(db, 24)
        current = facts(db)
        assert current.pop("swarm_goal_delegations") == []
        assert current.pop("swarm_coordination_batches") == []
        assert current.pop("swarm_coordination_inputs") == []
        assert current.pop("swarm_coordination_results") == []
        assert current.pop("swarm_result_observations") == []
        for table in (
            "swarm_publication_items",
            "swarm_publication_versions",
            "swarm_publication_reviews",
            "swarm_publication_source_files",
        ):
            assert current.pop(table) == []
        assert current == original
        assert db.execute("PRAGMA foreign_key_check").fetchall() == []
    finally:
        db.close()


async def test_schema23_inbox_upgrade_preserves_every_existing_fact(tmp_path, monkeypatch):
    monkeypatch.setattr(migrations, "SCHEMA_VERSION", 28)
    _, path, _, _ = await legacy_database(tmp_path, monkeypatch)
    db = sqlite3.connect(path, isolation_level=None)
    db.execute("PRAGMA foreign_keys=ON")
    try:
        with monkeypatch.context() as previous:
            previous.setattr(migrations, "SCHEMA_VERSION", 23)
            migrations.upgrade_schema(db, 22)
        original = facts(db)
        original_schema = db.execute(
            "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name"
        ).fetchall()
        source = migrations.schema_file
        with monkeypatch.context() as failure:
            failure.setattr(
                migrations,
                "schema_file",
                lambda name: (
                    source(name) + "\nSELECT injected_missing;"
                    if name == migrations.UPGRADES[24]
                    else source(name)
                ),
            )
            with pytest.raises(sqlite3.OperationalError, match="injected_missing"):
                migrations.upgrade_schema(db, 23)
        assert db.execute("SELECT max(version) FROM schema_meta").fetchone()[0] == 23
        assert not db.in_transaction
        assert db.execute("PRAGMA foreign_keys").fetchone()[0] == 1
        assert (
            db.execute(
                "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name"
            ).fetchall()
            == original_schema
        )
        assert facts(db) == original
        migrations.upgrade_schema(db, 23)
        current = facts(db)
        assert current.pop("swarm_post_routes") == []
        assert current.pop("swarm_inbox") == []
        assert current.pop("swarm_goal_delegations") == []
        assert current.pop("swarm_coordination_batches") == []
        assert current.pop("swarm_coordination_inputs") == []
        assert current.pop("swarm_coordination_results") == []
        assert current.pop("swarm_result_observations") == []
        for table in (
            "swarm_publication_items",
            "swarm_publication_versions",
            "swarm_publication_reviews",
            "swarm_publication_source_files",
        ):
            assert current.pop(table) == []
        assert current == original
        assert (
            db.execute("SELECT max(version) FROM schema_meta").fetchone()[0]
            == migrations.SCHEMA_VERSION
        )
        assert db.execute("PRAGMA foreign_key_check").fetchall() == []
    finally:
        db.close()


async def test_schema30_provider_upgrade_preserves_existing_generation(tmp_path, monkeypatch):
    path = tmp_path / "runtime.db"
    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", 30)
        old.setattr(database_module, "SCHEMA_VERSION", 30)
        database = Database(path, tmp_path, managed=False)
        await database.open()

        def seed(db):
            cid = Conversations._new(db, "alice", "Original project")["id"]
            db.execute(
                "INSERT INTO project_okr_conversations VALUES(?,'alice','project-a')", (cid,)
            )
            db.execute("INSERT INTO project_okr_mains VALUES('alice','project-a',?)", (cid,))
            db.execute(
                "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,scope_project_id,created_ms,updated_ms) VALUES('swarm','alice','Team',?,'Read',?,'project-a',1,1)",
                (cid, json.dumps({"kind": "project", "projectId": "project-a"})),
            )
            for ident, generation in [("current", 2), ("history", 4)]:
                db.execute(
                    "INSERT INTO swarm_work_items(id,swarm_id,member_name,executor,title,goal,acceptance,model,execution_generation) VALUES(?,'swarm',?,'claude','Read','Read','Verify','free',?)",
                    (ident, ident, generation),
                )
            db.execute(
                "INSERT INTO swarm_members(id,swarm_id,name,executor,duty,created_ms,model) VALUES('member','swarm','Research','claude','Retain references',1,'free')"
            )
            db.execute("INSERT INTO swarm_member_work VALUES('member','current')")
            db.execute("INSERT INTO swarm_member_work VALUES('member','history')")
            db.execute("UPDATE swarm_members SET current_work_id='current' WHERE id='member'")
            return row(db, "SELECT * FROM swarm_members WHERE id='member'")

        before = await database.call(seed, write=True)
        await database.close()
    upgraded = Database(path, tmp_path, managed=False)
    await upgraded.open()
    try:
        current = await upgraded.call(
            lambda db: row(db, "SELECT * FROM swarm_members WHERE id='member'")
        )
        assert current.pop("execution_generation") == 4
        assert current.pop("retired_ms") is None
        assert current.pop("intake_paused") == 0
        assert current == before
        assert (
            await upgraded.call(
                lambda db: db.execute(
                    "SELECT execution_generation FROM swarm_work_items WHERE id='current'"
                ).fetchone()[0]
            )
            == 2
        )
        assert (
            await upgraded.call(
                lambda db: db.execute(
                    "SELECT count(*) FROM swarm_member_provider_generations"
                ).fetchone()[0]
            )
            == 0
        )
        assert (
            await upgraded.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall()) == []
        )
    finally:
        await upgraded.close()


async def test_schema26_rolls_back_and_preserves_all_old_facts_on_retry(tmp_path, monkeypatch):
    monkeypatch.setattr(migrations, "SCHEMA_VERSION", 28)
    _, path, _, _ = await legacy_database(tmp_path, monkeypatch)
    db = sqlite3.connect(path, isolation_level=None)
    db.execute("PRAGMA foreign_keys=ON")
    try:
        with monkeypatch.context() as old:
            old.setattr(migrations, "SCHEMA_VERSION", 25)
            migrations.upgrade_schema(db, 22)
        original = facts(db)
        objects = db.execute(
            "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name"
        ).fetchall()
        source = migrations.schema_file
        with monkeypatch.context() as failure:
            failure.setattr(
                migrations,
                "schema_file",
                lambda name: (
                    source(name)
                    + (
                        "\nSELECT missing_observation_fixture;"
                        if name == migrations.UPGRADES[26]
                        else ""
                    )
                ),
            )
            with pytest.raises(sqlite3.OperationalError, match="missing_observation_fixture"):
                migrations.upgrade_schema(db, 25)
        assert db.execute("SELECT max(version) FROM schema_meta").fetchone()[0] == 25
        assert facts(db) == original
        assert (
            db.execute(
                "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name"
            ).fetchall()
            == objects
        )
        migrations.upgrade_schema(db, 25)
        current = facts(db)
        assert current.pop("swarm_coordination_results") == []
        assert current.pop("swarm_result_observations") == []
        for table in (
            "swarm_publication_items",
            "swarm_publication_versions",
            "swarm_publication_reviews",
            "swarm_publication_source_files",
        ):
            assert current.pop(table) == []
        assert current == original and db.execute("PRAGMA foreign_key_check").fetchall() == []
    finally:
        db.close()
