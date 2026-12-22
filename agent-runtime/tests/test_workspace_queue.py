"""Real scheduler admission across native/CLI jobs sharing a physical directory."""

import asyncio
import json
import sqlite3
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from roami_agent.coordinator.native_workspace_queue import native_turn_binding, running_native_mains
from roami_agent.dispatch.scheduler import Scheduler
from roami_agent.dispatch.workspace_queue import directory_key
from roami_agent.protocol.identity import now_ms
from roami_agent.storage.migrations import schema_file


class QueueDatabase:
    def __init__(self):
        self.connection = sqlite3.connect(":memory:")
        self.connection.row_factory = sqlite3.Row
        self.connection.executescript(
            "CREATE TABLE jobs(id,kind,aggregate_id,payload_json,state,available_ms,"
            "attempts INTEGER NOT NULL DEFAULT 0,lease_owner,lease_until_ms,"
            "lease_epoch INTEGER NOT NULL DEFAULT 0);"
            "CREATE TABLE turns(id,branch_id,trigger_kind,owner_id,conversation_id,state);"
            "CREATE TABLE branches(id);"
            "CREATE TABLE conversations(id,owner_id,deleted_ms);"
            "INSERT INTO conversations(id,owner_id) VALUES('task-origin','alice');"
            "CREATE TABLE tasks(id,revision,state,target_json,intent_json,origin_conversation_id,updated_ms,owner_id);"
            "CREATE TABLE task_attempts(id,task_id,task_revision,executor_kind,native_branch_id,state);"
            "CREATE TABLE events(event_key);"
            "CREATE TABLE project_mains(owner_id,project_id,conversation_id);"
            "CREATE TABLE coordinator_providers(owner_id,conversation_id,generation,binding_json);"
            "CREATE TABLE swarm_members(id,current_work_id,execution_generation);"
            "CREATE TABLE swarm_member_work(member_id,work_id);"
            "CREATE TABLE swarm_work_items(id,task_id,execution_generation,executor,model);"
            "CREATE TABLE swarm_member_provider_generations(member_id,generation,executor,model,binding_json);"
        )
        self.connection.executescript(schema_file("0047_preflight_gate_and_reservations.sql"))

    def main(self, name, directory, *, state="queued", native=True, trigger="user", deferred=False):
        cid, branch = name + "-conversation", name + "-branch"
        self.connection.execute("INSERT INTO branches VALUES(?)", (branch,))
        self.connection.execute("INSERT INTO conversations(id,owner_id) VALUES(?,'alice')", (cid,))
        self.connection.execute(
            "INSERT INTO turns VALUES(?,?,?,'alice',?,?)", (name, branch, trigger, cid, state)
        )
        if native:
            self.connection.execute("INSERT INTO project_mains VALUES('alice',?,?)", (name, cid))
            self.connection.execute(
                "INSERT INTO coordinator_providers VALUES('alice',?,1,?)",
                (cid, json.dumps({"directory": str(directory)})),
            )
        if state == "queued":
            self.connection.execute(
                "INSERT INTO jobs(id,kind,aggregate_id,payload_json,state,available_ms) VALUES(?,'turn.run',?,?,'queued',?)",
                (name, name, json.dumps({"deferred": True} if deferred else {}), now_ms()),
            )

    def pin(self, task, directory):
        member, work = task + "-member", task + "-work"
        self.connection.execute("INSERT INTO swarm_members VALUES(?,?,2)", (member, work))
        self.connection.execute("INSERT INTO swarm_member_work VALUES(?,?)", (member, work))
        self.connection.execute(
            "INSERT INTO swarm_work_items VALUES(?,?,2,'claude','free')", (work, task)
        )
        self.connection.execute(
            "INSERT INTO swarm_member_provider_generations VALUES(?,2,'claude','free',?)",
            (member, json.dumps({"directory": str(directory)})),
        )

    async def call(self, operation, **kwargs):
        return operation(self.connection)

    def add(self, name, directory, *, executor="native", state="queued", workspace="one"):
        target = (
            {
                "nodeId": "local",
                "workspace": {"directory": str(directory), "workspaceId": workspace},
            }
            if directory
            else None
        )
        self.connection.execute(
            "INSERT INTO tasks VALUES(?,1,?,?,?,'task-origin',?,'alice')",
            (name, state, json.dumps(target), "{}", now_ms()),
        )
        self.connection.execute(
            "INSERT INTO task_attempts VALUES(?,?,1,?,NULL,?)",
            (name, name, executor, "accepted" if state == "queued" else "running"),
        )
        if state == "queued":
            self.connection.execute(
                "INSERT INTO jobs(id,kind,aggregate_id,payload_json,state,available_ms) VALUES(?,'task.run',?,?,'queued',?)",
                (name, name, json.dumps({"runId": name}), now_ms()),
            )


class Admission:
    def __init__(self):
        self.db = QueueDatabase()
        self.release = asyncio.Event()
        self.started = []
        self.active = {}
        self.scheduler = Scheduler(
            self.db,
            SimpleNamespace(workers=8, main_concurrency=2),
            None,
            SimpleNamespace(tasks=SimpleNamespace(revisions=SimpleNamespace(advance=AsyncMock()))),
            None,
            None,
            asyncio.Event(),
            self.active,
            None,
            native_turn_binding=native_turn_binding,
            running_native_turns=running_native_mains,
        )
        self.scheduler._execute_job = self.run

    async def run(self, job):
        self.started.append(job["id"])
        await self.release.wait()

    async def scan(self):
        await self.scheduler._scan()
        for _ in range(4):
            await asyncio.sleep(0)

    async def close(self):
        handles = [item["handle"] for item in self.active.values()]
        self.release.set()
        await asyncio.gather(*handles)
        await asyncio.sleep(0)
        self.db.connection.close()


@pytest.mark.asyncio
async def test_original_jobs_wait_for_native_and_detached_cli(tmp_path):
    queue = Admission()
    try:
        queue.db.add("data", tmp_path, state="running")
        queue.db.add("x", tmp_path, executor="cli", workspace="different-id")
        queue.db.add("bili", tmp_path, executor="cli")
        await queue.scan()
        assert queue.started == []
        queue.db.connection.execute("UPDATE tasks SET state='succeeded' WHERE id='data'")
        await queue.scan()
        assert queue.started == ["x"]
        queue.db.connection.execute("UPDATE tasks SET state='running' WHERE id='x'")
        queue.db.connection.execute("UPDATE jobs SET state='done' WHERE id='x'")
        queue.release.set()
        await asyncio.gather(*(item["handle"] for item in queue.active.values()))
        await asyncio.sleep(0)
        await queue.scan()
        assert queue.started == ["x"]
        assert tuple(
            queue.db.connection.execute("SELECT id,state FROM jobs WHERE id='bili'").fetchone()
        ) == ("bili", "queued")
        queue.db.connection.execute("UPDATE tasks SET state='succeeded' WHERE id='x'")
        await queue.scan()
        assert queue.started == ["x", "bili"]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_symlink_serializes_but_other_directories_run(tmp_path):
    alias = tmp_path / "alias"
    actual = tmp_path / "actual"
    actual.mkdir()
    alias.symlink_to(actual, target_is_directory=True)
    queue = Admission()
    try:
        queue.db.add("first", actual)
        queue.db.add("alias", alias, executor="cli")
        queue.db.add("other", tmp_path / "other")
        await queue.scan()
        assert queue.started == ["first", "other"]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_live_unresolved_preparation_waits_but_legacy_unknown_does_not(tmp_path):
    queue = Admission()
    try:
        queue.db.add("legacy", None, state="running")
        queue.db.add("resolving", None)
        queue.db.add("next", tmp_path / "next")
        await queue.scan()
        assert queue.started == ["resolving"]
        queue.db.connection.execute(
            "UPDATE tasks SET state='preparing',target_json=? WHERE id='resolving'",
            (json.dumps({"nodeId": "local", "workdir": str(tmp_path / "resolved")}),),
        )
        await queue.scan()
        assert queue.started == ["resolving", "next"]
        assert (
            queue.db.connection.execute("SELECT state FROM tasks WHERE id='legacy'").fetchone()[0]
            == "running"
        )
    finally:
        await queue.close()


def test_directory_scope_and_invalid_targets(tmp_path):
    def key(value):
        return directory_key({"target_json": json.dumps(value)})

    assert key({"nodeId": "remote", "workdir": str(tmp_path)}) != key({"workdir": str(tmp_path)})
    assert key({"workdir": "relative"}) is None
    assert directory_key({"target_json": "{"}) is None
    assert directory_key({"intent_json": json.dumps({"target": {"directory": str(tmp_path)}})}) == (
        "local",
        str(tmp_path),
    )


@pytest.mark.asyncio
async def test_native_main_reserves_directory_before_member_target_preparation(tmp_path):
    queue = Admission()
    try:
        queue.db.main("main", tmp_path)
        queue.db.add("x", None, executor="cli")
        queue.db.pin("x", tmp_path)
        queue.db.add("bili", None, executor="cli")
        queue.db.pin("bili", tmp_path)
        queue.db.add("other", tmp_path / "elsewhere", executor="cli")
        await queue.scan()
        assert queue.started == ["main", "other"]
        assert (
            queue.db.connection.execute("SELECT state FROM tasks WHERE id='x'").fetchone()[0]
            == "queued"
        )
        assert (
            queue.db.connection.execute("SELECT state FROM jobs WHERE id='bili'").fetchone()[0]
            == "queued"
        )
        queue.db.connection.execute("UPDATE jobs SET state='done' WHERE id IN ('main','other')")
        queue.db.connection.execute("UPDATE turns SET state='completed' WHERE id='main'")
        queue.release.set()
        await asyncio.gather(*(item["handle"] for item in queue.active.values()))
        await asyncio.sleep(0)
        await queue.scan()
        assert queue.started == ["main", "other", "x"]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_native_main_waits_for_worker_but_home_main_stays_available(tmp_path):
    queue = Admission()
    try:
        queue.db.add("active", tmp_path, state="running", executor="cli")
        queue.db.main("project-main", tmp_path)
        queue.db.main("home-main", None, native=False)
        queue.db.add("other", tmp_path / "elsewhere")
        await queue.scan()
        assert queue.started == ["home-main", "other"]
        queue.db.connection.execute("UPDATE tasks SET state='succeeded' WHERE id='active'")
        await queue.scan()
        assert queue.started == ["home-main", "other", "project-main"]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_running_native_main_is_occupied_without_an_in_memory_handle(tmp_path):
    queue = Admission()
    try:
        queue.db.main("detached-main", tmp_path, state="running")
        queue.db.add("data", None, executor="cli")
        queue.db.pin("data", tmp_path)
        await queue.scan()
        assert queue.started == []
        queue.db.connection.execute("UPDATE turns SET state='completed' WHERE id='detached-main'")
        await queue.scan()
        assert queue.started == ["data"]
    finally:
        await queue.close()


@pytest.mark.parametrize(
    ("trigger", "deferred", "first"),
    [
        ("continuation", False, "older-member"),
        ("user", True, "older-member"),
        ("user", False, "later-main"),
    ],
)
async def test_released_workspace_admits_ready_work_in_order(tmp_path, trigger, deferred, first):
    queue = Admission()
    try:
        queue.db.main("running-main", tmp_path, state="running")
        queue.db.add("older-member", None, executor="cli")
        queue.db.pin("older-member", tmp_path)
        queue.db.main("later-main", tmp_path, trigger=trigger, deferred=deferred)
        queue.db.add("independent", tmp_path / "other")
        await queue.scan()
        assert queue.started == ["independent"]

        queue.db.connection.execute("UPDATE turns SET state='completed' WHERE id='running-main'")
        await queue.scan()
        assert queue.started == ["independent", first]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_native_main_and_pinned_member_resolve_the_same_physical_directory(tmp_path):
    actual, alias = tmp_path / "actual", tmp_path / "alias"
    actual.mkdir()
    alias.symlink_to(actual, target_is_directory=True)
    queue = Admission()
    try:
        queue.db.main("main", actual)
        queue.db.add("ops", None, executor="cli")
        queue.db.pin("ops", alias)
        await queue.scan()
        assert queue.started == ["main"]
    finally:
        await queue.close()


async def test_waiting_workspace_prefix_cannot_starve_a_different_directory(tmp_path):
    queue = Admission()
    try:
        occupied = tmp_path / "occupied"
        queue.db.add("active", occupied, state="running")
        for index in range(405):
            queue.db.add(f"blocked-{index}", occupied)
        queue.db.add("eligible", tmp_path / "free")
        await queue.scan()
        assert queue.started == []
        await queue.scan()
        assert queue.started == ["eligible"]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_isolated_new_session_task_is_not_blocked_by_unrelated_occupied_workspace(tmp_path):
    queue = Admission()
    try:
        occupied = tmp_path / "other-project"
        queue.db.add("zombie", occupied, executor="cli", state="running")
        queue.db.connection.execute(
            "INSERT INTO tasks VALUES('home-report',1,'queued',NULL,?,'task-origin',?,'alice')",
            (json.dumps({"target": {"kind": "new_session"}, "executor": "claude"}), now_ms()),
        )
        queue.db.connection.execute(
            "INSERT INTO task_attempts VALUES('home-report','home-report',1,'cli',NULL,'accepted')"
        )
        queue.db.connection.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,payload_json,state,available_ms) "
            "VALUES('home-report','task.run','home-report',?,'queued',?)",
            (json.dumps({"runId": "home-report"}), now_ms()),
        )
        queue.db.connection.execute(
            "INSERT INTO tasks VALUES('unresolved-project',1,'queued',NULL,?,'task-origin',?,'alice')",
            (json.dumps({"target": {"kind": "new_session", "projectId": "p1"}}), now_ms()),
        )
        queue.db.connection.execute(
            "INSERT INTO task_attempts VALUES('unresolved-project','unresolved-project',1,'cli',NULL,'accepted')"
        )
        queue.db.connection.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,payload_json,state,available_ms) "
            "VALUES('unresolved-project','task.run','unresolved-project',?,'queued',?)",
            (json.dumps({"runId": "unresolved-project"}), now_ms()),
        )
        await queue.scan()
        assert queue.started == ["home-report"]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_unknown_zombie_cli_task_does_not_consume_global_worker_slot(tmp_path):
    queue = Admission()
    queue.scheduler.settings.workers = 1
    try:
        occupied = tmp_path / "zombie-project"
        queue.db.add("zombie", occupied, executor="cli", state="running")
        queue.db.connection.execute(
            "UPDATE task_attempts SET state='unknown' WHERE task_id='zombie'"
        )
        queue.db.add("other-cli", tmp_path / "fresh-project", executor="cli", state="queued")
        await queue.scan()
        assert queue.started == ["other-cli"]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_memory_jobs_serialize_per_conversation_not_globally():
    queue = Admission()
    try:
        for cid in ("conv-a", "conv-b"):
            queue.db.connection.execute(
                "INSERT INTO conversations(id,owner_id) VALUES(?,'alice')", (cid,)
            )
        queue.db.connection.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,payload_json,state,available_ms) "
            "VALUES('m-a1','memory.extract','conv-a',?,'queued',?)",
            (json.dumps({"conversationId": "conv-a"}), now_ms()),
        )
        queue.db.connection.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,payload_json,state,available_ms) "
            "VALUES('m-a2','memory.extract','conv-a',?,'queued',?)",
            (json.dumps({"conversationId": "conv-a"}), now_ms()),
        )
        queue.db.connection.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,payload_json,state,available_ms) "
            "VALUES('m-b1','memory.extract','conv-b',?,'queued',?)",
            (json.dumps({"conversationId": "conv-b"}), now_ms()),
        )
        # Ensure conversation_id is populated for memory jobs via aggregate_id fallback
        queue.db.connection.execute(
            "UPDATE jobs SET aggregate_id='conv-a' WHERE id IN ('m-a1','m-a2')"
        )
        await queue.scan()
        assert sorted(queue.started) == ["m-a1", "m-b1"]
    finally:
        await queue.close()


@pytest.mark.asyncio
async def test_resource_leases_recover_releases_terminal_owner_and_quarantines_active(store):
    from roami_agent.dispatch.resource_leases import ResourceLeases

    leases_mgr = ResourceLeases(store)

    def seed(db):
        stamp = now_ms()
        db.execute(
            "INSERT INTO conversations(id,owner_id,title,created_ms,updated_ms) "
            "VALUES('c1','alice','Home',?,?)",
            (stamp, stamp),
        )
        db.execute(
            "INSERT INTO branches(id,conversation_id,created_ms) VALUES('b1','c1',?)",
            (stamp,),
        )
        db.execute(
            "INSERT INTO messages(id,conversation_id,branch_id,seq,role,content_json,status,created_ms) "
            "VALUES('m1','c1','b1',1,'user','{}','completed',?)",
            (stamp,),
        )
        db.execute(
            "INSERT INTO tasks(id,owner_id,origin_conversation_id,origin_branch_id,origin_message_id,"
            "revision,intent_json,state,budget_json,created_ms,updated_ms) "
            "VALUES('t-done','alice','c1','b1','m1',1,'{}','succeeded','{}',?,?),"
            "('t-live','alice','c1','b1','m1',1,'{}','running','{}',?,?)",
            (stamp, stamp, stamp, stamp),
        )
        db.execute(
            "INSERT INTO resources(id,node_id,kind,resource_key,owner_id,owner_task_id,state,lease_epoch,lease_until_ms,created_by_task) "
            "VALUES('r-done','local','browser','r-done','alice','t-done','held',1,?,1),"
            "('r-live','local','browser','r-live','alice','t-live','held',1,?,1)",
            (stamp + 60_000, stamp + 60_000),
        )

    await store.call(seed, write=True)
    await leases_mgr.recover()
    done_row = await store.call(
        lambda db: db.execute(
            "SELECT state,owner_task_id,lease_until_ms FROM resources WHERE id='r-done'"
        ).fetchone()
    )
    live_row = await store.call(
        lambda db: db.execute(
            "SELECT state,owner_task_id,lease_until_ms FROM resources WHERE id='r-live'"
        ).fetchone()
    )
    assert (done_row["state"], done_row["owner_task_id"], done_row["lease_until_ms"]) == (
        "idle",
        None,
        None,
    )
    assert (live_row["state"], live_row["owner_task_id"], live_row["lease_until_ms"]) == (
        "quarantined",
        "t-live",
        None,
    )
