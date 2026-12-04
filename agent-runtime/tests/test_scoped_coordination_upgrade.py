"""Upgrade stored bindings, approval history and unresolved effects in place."""

import hashlib
import json

import pytest

from roami_agent.protocol.serialization import encoded
from roami_agent.spi import ActionApprovalLedger
from roami_agent.storage import database as database_module
from roami_agent.storage import migrations
from roami_agent.storage.database import Database, row


@pytest.mark.parametrize("version", [22, 36, 37, 38, 39, 40])
async def test_upgrade_keeps_scope_approval_and_inflight_receipt(tmp_path, monkeypatch, version):
    path = tmp_path / "runtime.db"
    payload = {"intentId": "legacy-intent", "command": "external-effect"}
    digest = hashlib.sha256(encoded(payload).encode()).hexdigest()
    previous = {"state": "unknown", "effectId": "original-operation", "versionId": "legacy-version"}
    manifest = {"submissions": ["package-check"]}
    manifest_digest = hashlib.sha256(encoded(manifest).encode()).hexdigest()
    longevity_indexes = {
        statement.strip()
        for statement in migrations.schema_file("0040_swarm_longevity.sql").split(";")
        if statement.lstrip().startswith("CREATE INDEX ")
    }

    def seed(db):
        db.execute("INSERT INTO conversations VALUES('main','alice','Team',NULL,1,1,NULL)")
        db.execute("INSERT INTO branches(id,conversation_id,created_ms) VALUES('branch','main',1)")
        db.execute("UPDATE conversations SET active_branch_id='branch' WHERE id='main'")
        prefix = "project_okr" if version < 38 else "project"
        db.execute(f"INSERT INTO {prefix}_conversations VALUES('main','alice','scope-a')")
        db.execute(f"INSERT INTO {prefix}_mains VALUES('alice','scope-a','main')")
        target = encoded({"kind": "project", "projectId": "scope-a"})
        if version == 22:
            db.execute(
                "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,created_ms,updated_ms) "
                "VALUES('sw-team','alice','Team','main','Check releases',?,1,1)",
                (target,),
            )
            db.execute(
                "INSERT INTO swarm_commands VALUES('alice','once',?,?)",
                (digest, encoded({**previous, "swarmId": "sw-team"})),
            )
            return
        db.execute(
            "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,created_ms,updated_ms,scope_project_id) "
            "VALUES('sw-team','alice','Team','main','Check releases',?,1,1,'scope-a')",
            (target,),
        )
        db.execute(
            "INSERT INTO turns(id,conversation_id,branch_id,trigger_kind,state,lease_epoch,created_ms) "
            "VALUES('turn','main','branch','user','running',1,1)"
        )
        db.execute(
            "INSERT INTO messages(id,conversation_id,branch_id,turn_id,seq,role,content_json,status,created_ms) "
            "VALUES('request','main','branch','turn',1,'user','{\"text\":\"Check releases\"}','completed',1),"
            "('review','main','branch','turn',2,'assistant','{}','completed',1)"
        )
        db.execute(
            "INSERT INTO tasks(id,owner_id,origin_conversation_id,origin_branch_id,origin_message_id,intent_json,"
            "state,budget_json,created_ms,updated_ms) "
            "VALUES('task','alice','main','branch','request','{}','succeeded','{}',1,1)"
        )
        db.execute(
            "INSERT INTO task_attempts(id,task_id,task_revision,attempt_no,executor_kind,launch_id,state,lease_epoch) "
            "VALUES('run','task',1,1,'cli','launch','succeeded',1)"
        )
        db.execute(
            "INSERT INTO swarm_work_items(id,swarm_id,member_name,executor,title,goal,acceptance,task_id) "
            "VALUES('work','sw-team','Verifier','claude','Test','Test','Pass','task')"
        )
        db.execute(
            "INSERT INTO swarm_members(id,swarm_id,name,executor,duty,created_ms) "
            "VALUES('member','sw-team','Verifier','claude','Validate',1)"
        )
        db.execute("INSERT INTO swarm_member_work VALUES('member','work')")
        db.execute("UPDATE swarm_members SET current_work_id='work' WHERE id='member'")
        db.execute(
            "INSERT INTO swarm_goal_delegations(id,swarm_id,revision,source_message_id,source_sha256,"
            "source_quote,source_messages_json,member_ids_json,created_ms) "
            "VALUES('goal','sw-team',1,'request',?,'Check releases','[\"request\"]','[\"member\"]',1)",
            ("a" * 64,),
        )
        db.execute(
            "INSERT INTO swarm_publication_items VALUES('legacy-intent','alice','scope-a','sw-team',"
            "'goal','member','original','x','turn',1)"
        )
        db.execute(
            "INSERT INTO swarm_publication_versions VALUES('legacy-version','legacy-intent',1,'task',1,'run',NULL,?,?,?,'turn',1)",
            (encoded(manifest), manifest_digest, "b" * 64),
        )
        db.execute(
            "INSERT INTO swarm_publication_reviews VALUES('review-id','legacy-version','turn','review',"
            "1,'approved',?,'Confirmed independent evidence',1)",
            (encoded({"manifestSha256": manifest_digest}),),
        )
        db.execute(
            "INSERT INTO swarm_commands VALUES('alice','once',?,?,'scope-a')",
            (digest, encoded(previous)),
        )
        db.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES('legacy-wake','swarm.goal.daily','sw-team','swarm.goal.daily:occurrence',?,'queued',2)",
            (encoded({"dailySlot": {"delegationId": "goal", "slot": "original"}}),),
        )
        if version == 40:
            db.execute("INSERT INTO runtime_history VALUES('jobs','old-job',3,'{}')")

    with monkeypatch.context() as old:
        old.setattr(migrations, "SCHEMA_VERSION", version)
        old.setattr(database_module, "SCHEMA_VERSION", version)
        before = Database(path, tmp_path, managed=False)
        await before.open()
        try:
            await before.call(seed, write=True)
        finally:
            await before.close()

    after = Database(path, tmp_path, managed=False)
    await after.open()
    try:

        def verify(db):
            assert db.execute("PRAGMA foreign_key_check").fetchall() == []
            assert (
                db.execute("SELECT MAX(version) FROM schema_meta").fetchone()[0]
                == migrations.SCHEMA_VERSION
            )
            assert [
                record[0]
                for record in db.execute(
                    "SELECT version FROM schema_meta WHERE version BETWEEN 40 AND 41 ORDER BY version"
                )
            ] == [40, 41]
            assert longevity_indexes <= {
                record[0]
                for record in db.execute("SELECT sql FROM sqlite_master WHERE type='index'")
            }
            if version == 40:
                assert row(db, "SELECT * FROM runtime_history") == {
                    "source": "jobs",
                    "source_id": "old-job",
                    "archived_ms": 3,
                    "record_json": "{}",
                }
            assert row(db, "SELECT scope_kind,scope_id,conversation_id FROM swarm_groups") == {
                "scope_kind": "project",
                "scope_id": "scope-a",
                "conversation_id": "main",
            }
            saved = ActionApprovalLedger.record_receipt(
                db,
                "alice",
                "once",
                payload,
                lambda: pytest.fail("unresolved effect replayed"),
                scope=("project", "scope-a"),
            )
            assert saved == (previous if version >= 36 else {**previous, "swarmId": "sw-team"})
            if version == 22:
                return
            frozen = ActionApprovalLedger.version(db, "alice", "legacy-version")
            assert frozen["manifest_json"] == encoded(manifest)
            assert frozen["manifest_sha256"] == manifest_digest
            assert row(
                db,
                "SELECT id,action_kind FROM action_intents WHERE id='legacy-intent'",
            ) == {"id": "legacy-intent", "action_kind": "x"}
            assert ActionApprovalLedger.latest_decision(db, frozen["id"])["id"] == "review-id"
            assert row(
                db,
                "SELECT owner_id FROM swarm_commands WHERE scope_kind='project' AND scope_id='scope-a' AND command_key='once'",
            )
            assert (job := row(db, "SELECT kind,payload_json FROM jobs WHERE id='legacy-wake'"))[
                "kind"
            ] == "swarm.goal.wake"
            assert json.loads(job["payload_json"])["scheduleTrigger"]["delegationId"] == "goal"
            other = ActionApprovalLedger.record_intent(
                db,
                "alice",
                ("project", "scope-a"),
                "artifact-signoff",
                "pkg-check",
                swarm="sw-team",
                delegation="goal",
                member="member",
                turn="turn",
            )
            assert (
                ActionApprovalLedger.owned_intent(db, "alice", other)["action_kind"]
                == "artifact-signoff"
            )

            action_version = ActionApprovalLedger.record_version(
                db,
                other,
                author="task",
                revision=1,
                run="run",
                manifest={"buildId": "package-check"},
                content_sha256="c" * 64,
                turn="turn",
            )
            decision = ActionApprovalLedger.record_decision(
                db,
                action_version["id"],
                "turn",
                "review",
                1,
                "approved",
                {"manifestSha256": action_version["manifest_sha256"]},
                "Build checked.",
            )
            approved = ActionApprovalLedger.approved_versions(
                db, "alice", ("project", "scope-a"), "sw-team", "goal", limit=1
            )[0]
            assert approved["version_id"] == action_version["id"]
            assert approved["review_id"] == decision
            assert approved["account_identity"] is None
            assert approved["action_kind"] == "artifact-signoff"
            assert (
                ActionApprovalLedger.approved_versions(
                    db,
                    "alice",
                    ("project", "scope-a"),
                    "sw-team",
                    "goal",
                    before=(approved["created_ms"], approved["position"]),
                )[0]["version_id"]
                == "legacy-version"
            )

        await after.call(verify, write=True)
    finally:
        await after.close()


async def test_current_schema_creation_and_reopen_keep_converted_fact_tables(tmp_path):
    path = tmp_path / "runtime.db"

    def inspect(db):
        tables = {
            record[0] for record in db.execute("SELECT name FROM sqlite_master WHERE type='table'")
        }
        assert {
            "action_intents",
            "action_versions",
            "action_reviews",
            "artifact_source_files",
        } <= tables
        assert (
            not {
                "swarm_publication_items",
                "swarm_publication_versions",
                "swarm_publication_reviews",
                "swarm_publication_source_files",
            }
            & tables
        )
        return db.execute("SELECT MAX(version) FROM schema_meta").fetchone()[0]

    first = Database(path, tmp_path, managed=False)
    await first.open()
    try:
        version = await first.call(inspect)
    finally:
        await first.close()
    assert version == migrations.SCHEMA_VERSION

    reopened = Database(path, tmp_path, managed=False)
    await reopened.open()
    try:
        assert await reopened.call(inspect) == version
        assert (
            await reopened.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall()) == []
        )
    finally:
        await reopened.close()
