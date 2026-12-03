"""Storage, scheduling, and streaming regressions for long-running teams."""

import asyncio
import json
import shlex
import sqlite3
import threading
from contextlib import AsyncExitStack
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from roami_agent.conversation.transcript import Conversations
from roami_agent.dispatch.swarm_plans import SwarmPlans
from roami_agent.dispatch.tasks import Tasks
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.memory.jobs import MemoryJobs
from roami_agent.server.configuration import Settings
from roami_agent.server.swarm_stream import SwarmStreams
from roami_agent.storage.conversation_events import ConversationEvents
from roami_agent.storage.database import event, row
from roami_agent.storage.runtime_retention import BATCH_SIZE, RETENTION_MS, collect_runtime_history

INDEX_QUERIES = {
    "events_task": "SELECT kind,payload_json FROM events WHERE task_id=? AND kind IN ('task.succeeded','task.failed') ORDER BY id DESC LIMIT 1",
    "events_turn": "SELECT payload_json FROM events WHERE turn_id=? ORDER BY id DESC LIMIT 1",
    "events_kind": "SELECT id FROM events WHERE kind=? ORDER BY id DESC LIMIT 1",
    "jobs_kind_aggregate": "SELECT * FROM jobs WHERE kind=? AND aggregate_id=? AND state='queued'",
    "turns_conversation": "SELECT id,state FROM turns WHERE conversation_id=? ORDER BY created_ms DESC",
    "tasks_state": "SELECT id,target_json FROM tasks WHERE state IN (?,'preparing','cancelling')",
    "tasks_parent": "SELECT id FROM tasks WHERE parent_task_id=?",
    "tool_calls_turn": "SELECT * FROM tool_calls WHERE turn_id=?",
    "swarm_coordination_batches_delegation": "SELECT turn_id FROM swarm_coordination_batches WHERE delegation_id=?",
}


async def test_longevity_indexes_cover_hot_queries(store):
    def explain(db):
        for index, query in INDEX_QUERIES.items():
            plans = db.execute(
                "EXPLAIN QUERY PLAN " + query, ("fixture",) * query.count("?")
            ).fetchall()
            assert any("SEARCH " in p["detail"] and index in p["detail"] for p in plans), plans
            assert all("SCAN " not in p["detail"] for p in plans), plans

    await store.call(explain)


async def test_reader_keeps_consistent_snapshot_across_concurrent_commit(store):
    reading, changed = threading.Event(), threading.Event()

    def read(db):
        assert db.execute("PRAGMA query_only").fetchone()[0] == 1
        first = db.execute("SELECT count(*) FROM jobs").fetchone()[0]
        reading.set()
        assert changed.wait(3)
        return first, db.execute("SELECT count(*) FROM jobs").fetchone()[0]

    def write(db):
        db.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,state,payload_json,available_ms) "
            "VALUES('id','test','aggregate','key','queued','{}',0)"
        )

    task = asyncio.create_task(store.call(read))
    try:
        assert await asyncio.to_thread(reading.wait, 3)
        await asyncio.wait_for(store.call(write, write=True), 2)
    finally:
        changed.set()
    assert await task == (0, 0)
    assert (await store.call(lambda db: row(db, "SELECT id FROM jobs"))) == {"id": "id"}
    with pytest.raises(sqlite3.OperationalError, match="readonly"):
        await store.call(write)


async def test_idle_memory_and_repeated_observation_do_not_enter_writer(store, tmp_path):
    conversations = Conversations(store)
    tasks = Tasks(store, conversations)
    conversation = await conversations.create("alice")
    task = await tasks.create(
        "alice", conversation["id"], "Work", key="run", executor="claude", record_intent=True
    )
    run = await store.call(
        lambda db: row(db, "SELECT * FROM task_attempts WHERE task_id=?", (task["id"],))
    )
    executor = CodingExecutor(store, Settings())
    memory = MemoryJobs(store, SimpleNamespace(model=""), None, SimpleNamespace(timezone="UTC"))
    await memory.scan()
    receipt = {
        "state": "running",
        "session": "session",
        "sessionBinding": {"id": "session", "providerConversationId": "provider"},
        "workspace": {"directory": str(tmp_path)},
    }
    await executor.record(task, run, receipt)
    statements = []
    await store.call(lambda db: db.set_trace_callback(statements.append), write=True)
    statements.clear()
    for _ in range(20):
        await memory.scan()
        await executor.record(task, run, receipt)
    assert statements == []

    receipt["progress"] = {
        "source": "provider_transcript",
        "summary": "New progress while execution stays running",
        "providerConversationId": "provider",
        "promptId": "prompt",
        "directory": str(tmp_path),
        "sourceDigest": "a" * 64,
        "observedMs": 1,
    }
    await executor.record(task, run, receipt)
    assert sum(query == "BEGIN IMMEDIATE" for query in statements) == 1
    statements.clear()
    await executor.record(task, run, receipt)
    assert statements == []


async def test_poll_rotates_past_first_100_and_backs_off_interrupted(store, monkeypatch):
    conversations = Conversations(store)
    tasks = Tasks(store, conversations)
    conversation = await conversations.create("alice")
    task = await tasks.create(
        "alice", conversation["id"], "Work", key="run", executor="claude", record_intent=True
    )

    def seed(db):
        task_row = dict(db.execute("SELECT * FROM tasks WHERE id=?", (task["id"],)).fetchone())
        run = dict(
            db.execute("SELECT * FROM task_attempts WHERE task_id=?", (task["id"],)).fetchone()
        )
        for index in range(108):
            stopped = index >= 105
            updated = {
                **task_row,
                "id": f"task-{index}",
                "state": "interrupted" if stopped else "running",
            }
            db.execute(
                f"INSERT INTO tasks({','.join(updated)}) VALUES({','.join('?' for _ in updated)})",
                tuple(updated.values()),
            )
            attempt = {
                **run,
                "id": f"run-{index}",
                "task_id": updated["id"],
                "launch_id": f"launch-{index}",
                "state": "unknown" if stopped else "running",
                "result_json": '{"outcomeKnown":false}' if stopped else None,
            }
            db.execute(
                f"INSERT INTO task_attempts({','.join(attempt)}) VALUES({','.join('?' for _ in attempt)})",
                tuple(attempt.values()),
            )

    await store.call(seed, write=True)
    executor = CodingExecutor(store, Settings())
    seen = []
    running = peak = 0
    monkeypatch.setattr("roami_agent.executors.roami_cli.monotonic", lambda: 100)

    async def observe(_, run):
        nonlocal running, peak
        running += 1
        peak = max(peak, running)
        await asyncio.sleep(0)
        seen.append(run["id"])
        running -= 1

    executor._poll_run = observe
    for _ in range(4):
        await executor.poll(tasks)
    assert {f"run-{i}" for i in range(108)} <= set(seen)
    assert all(seen.count(f"run-{i}") == 1 for i in range(105, 108))
    assert 1 < peak <= 10


async def test_launch_timeout_kills_cli_process_group(tmp_path):
    pid_file = tmp_path / "child.pid"
    executable = tmp_path / "blocking-roami"
    executable.write_text(
        f"#!/bin/sh\nsleep 90 &\nprintf '%s' \"$!\" > {shlex.quote(str(pid_file))}\nwait\n"
    )
    executable.chmod(0o700)
    executor = CodingExecutor(None, Settings(cli_bin=str(executable), launch_timeout_seconds=1))
    with pytest.raises(TimeoutError):
        await executor.command("launch")
    pid = int(pid_file.read_text())
    for _ in range(100):
        status = Path(f"/proc/{pid}/stat")
        try:
            if status.read_text().split(") ", 1)[1].startswith("Z"):
                break
        except (FileNotFoundError, ProcessLookupError):
            break
        await asyncio.sleep(0.01)
    else:
        pytest.fail("launch grandchild is still running")


async def test_team_stream_shares_pages_and_catches_writes_during_snapshot():
    events = ConversationEvents()
    entered, release = asyncio.Event(), asyncio.Event()
    state = {"id": "sw", "sequence": 1, "work": [{"id": "task", "summary": "初" * 100_000}]}

    async def snapshot(owner, ident, *, include_roster):
        assert ident == "sw" and include_roster
        value = state | {"owner": owner}
        if value["sequence"] == 1:
            entered.set()
            await release.wait()
        return value

    build = AsyncMock(side_effect=snapshot)
    runtime = SimpleNamespace(
        db=SimpleNamespace(conversation_events=events), swarms=SimpleNamespace(snapshot=build)
    )
    streams = SwarmStreams(runtime)
    async with AsyncExitStack() as stack:
        subscriptions = [
            await stack.enter_async_context(streams.subscribe("alice", "sw", "main"))
            for _ in range(20)
        ]
        shared, wake = subscriptions[0]
        await asyncio.wait_for(entered.wait(), 1)
        state = {**state, "sequence": 2, "name": "Updated during initial read"}
        events.publish(["main"])
        release.set()
        await asyncio.wait_for(wake.wait(), 1)
        seq, pages = shared.update(0, incremental=True, has_base=False)
        assert seq == 1 and len(pages) > 1
        assert all(
            stream.update(0, incremental=True, has_base=False)[1] is pages
            for stream, _ in subscriptions
        )
        wake.clear()
        await asyncio.wait_for(wake.wait(), 1)
        seq, delta = shared.update(1, incremental=True, has_base=True)
        assert seq == 2 and len(delta) == 1 and "swarm.delta" in delta[0]
        assert build.await_count == 2

        wake.clear()
        state = {**state, "sequence": 3, "work": [{"id": "task", "summary": "done"}]}
        events.publish(["main"])
        await asyncio.wait_for(wake.wait(), 1)
        _, delta = shared.update(2, incremental=True, has_base=True)
        assert (
            json.loads(delta[0].split("data: ", 1)[1])["payload"]["patch"]["items"]["work"]["0"][
                "summary"
            ]
            == "done"
        )
        seq, reset = shared.update(1, incremental=True, has_base=True)
        assert seq == 3 and "swarm.snapshot" in reset[0]
        other, other_wake = await stack.enter_async_context(streams.subscribe("bob", "sw", "main"))
        await asyncio.wait_for(other_wake.wait(), 1)
        assert other is not shared
        assert other.value["owner"] == "bob"
    assert not streams.active and not events.listeners


async def test_lock_waiters_share_identity_and_release_it(store):
    plans = SwarmPlans(store, None, None, None)
    entered, release = asyncio.Event(), asyncio.Event()

    async def waiter():
        entered.set()
        async with plans.lock("team"):
            await release.wait()

    async with plans.lock("team"):
        task = asyncio.create_task(waiter())
        await entered.wait()
        assert plans.lock("team") is plans.locks["team"]
    assert "team" in plans.locks
    release.set()
    await task
    assert "team" not in plans.locks


async def test_retention_batches_and_keeps_receipts_active_jobs_and_latest_posts(store):
    conversations = Conversations(store)
    conversation = await conversations.create("alice")
    accepted = await conversations.accept("alice", conversation["id"], "request", "Hello")

    def seed(db):
        db.execute("UPDATE turns SET state='completed' WHERE id=?", (accepted["turnId"],))
        delta = event(
            db, conversation["id"], "message.delta", {"text": "old"}, turn_id=accepted["turnId"]
        )
        event(db, conversation["id"], "message.completed", {}, turn_id=accepted["turnId"])
        db.execute("UPDATE events SET created_ms=1")
        db.executemany(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES(?,'swarm.advance','team',?,'{}',?,1)",
            [(str(i), str(i), "done") for i in range(BATCH_SIZE + 1)]
            + [("live", "live", "queued")],
        )
        db.execute(
            "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,created_ms,updated_ms) "
            "VALUES('team','alice','Name',?,'Goal','{}',1,1)",
            (conversation["id"],),
        )
        db.executemany(
            "INSERT INTO swarm_posts(id,swarm_id,author,text,created_ms) VALUES(?,'team','main','Old',1)",
            [(i,) for i in range(1, 103)],
        )
        db.execute(
            "INSERT INTO swarm_commands(owner_id,command_key,digest,receipt_json) VALUES"
            "('alice','old','digest','{\"id\":1,\"swarmId\":\"team\"}')"
        )
        return delta

    delta = await store.call(seed, write=True)
    stamp = RETENTION_MS + 10
    assert await collect_runtime_history(store, stamp=stamp) == BATCH_SIZE + 2
    assert await collect_runtime_history(store, stamp=stamp) == 1
    assert await collect_runtime_history(store, stamp=stamp) == 0
    assert await store.call(
        lambda db: row(db, "SELECT source_id FROM runtime_history WHERE source='events'")
    ) == {"source_id": str(delta)}
    assert await store.call(
        lambda db: row(db, "SELECT id FROM swarm_posts ORDER BY id LIMIT 1")
    ) == {"id": 1}
    assert await store.call(
        lambda db: row(db, "SELECT id FROM jobs WHERE kind='swarm.advance'")
    ) == {"id": "live"}
    assert await store.call(lambda db: db.execute("PRAGMA foreign_key_check").fetchall()) == []
