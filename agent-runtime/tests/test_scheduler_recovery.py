"""Exercise durable recovery across the runtime's SIGTERM lifecycle."""

import asyncio
import json
import signal
import sqlite3
import sys
from pathlib import Path
from unittest.mock import AsyncMock

import pytest
from test_runtime import ConversationModel, until

from roami_agent.app import Runtime
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.models import ModelEvent
from roami_agent.server.configuration import Settings
from roami_agent.storage.database import Database, row, rows


class BlockedModel:
    model = "blocked-fixture"

    async def stream(self, messages, tools):
        await asyncio.Event().wait()
        yield ModelEvent("text", "unreachable")


class SummaryModel:
    model = "summary-fixture"

    async def stream(self, messages, tools):
        yield ModelEvent("text", "Retained summary.")


async def blocked(*args):
    await asyncio.Event().wait()


async def no_scan():
    pass


async def run_until_sigterm(root):
    database = Database(root / "runtime.db", root, managed=False)
    await database.open()
    runtime = Runtime(database, BlockedModel(), verifier=blocked, settings=Settings(workers=4))
    try:
        stop = asyncio.Event()
        asyncio.get_running_loop().add_signal_handler(signal.SIGTERM, stop.set)
        runtime.memory_jobs.scan = no_scan
        runtime.memory_jobs.daily.refresh = blocked
        context = await runtime.conversations.create("alice")
        await runtime.conversations.accept("alice", context["id"], "history", "facts " * 200)
        turn = await runtime.mailbox.claim(
            await database.call(lambda db: row(db, "SELECT * FROM jobs WHERE kind='turn.run'"))
        )
        mid = await runtime.journal.start(turn)
        await runtime.journal.finish(
            turn, mid, "details " * 200, [], None, 1, final=True, completion=None
        )
        await runtime.context.request("alice", context["id"], "compact", "Summarize history")
        work = await runtime.conversations.create("alice")
        await runtime.tasks.create(
            "alice", work["id"], "Active work", key="run", record_intent=True
        )
        verify = await runtime.tasks.create(
            "alice", work["id"], "Reported work", key="verify", record_intent=True
        )
        attempt = await database.call(
            lambda db: row(db, "SELECT id FROM task_attempts WHERE task_id=?", (verify["id"],))
        )
        await database.call(
            lambda db: db.execute(
                "UPDATE jobs SET state='done' WHERE kind='task.run' AND aggregate_id=?",
                (verify["id"],),
            ),
            write=True,
        )
        await runtime.tasks.report(
            "alice",
            verify["id"],
            attempt["id"],
            1,
            {"state": "succeeded", "summary": "Verified work"},
        )
        await database.call(
            lambda db: db.execute(
                "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                "VALUES('daily','memory.daily','alice','daily',?,'queued',?)",
                (
                    json.dumps(
                        {"owner": "alice", "dayKey": "2026-12-03", "timezone": "UTC", "eventId": 1}
                    ),
                    now_ms(),
                ),
            ),
            write=True,
        )
        await runtime.start()
        await until(
            database,
            lambda db: (
                db.execute(
                    "SELECT count(*) FROM jobs WHERE lease_until_ms>? AND lease_epoch=1 "
                    "AND ((state='running' AND kind IN ('task.run','memory.daily','context.compact')) "
                    "OR kind='task.verify')",
                    (now_ms(),),
                ).fetchone()[0]
                == 4
                and verify["id"] in runtime.dispatch.verifying
            ),
        )
        print("ready", flush=True)
        await stop.wait()
    finally:
        await runtime.close()
        await database.close()


async def test_sigterm_preserves_active_jobs_and_restart_reconciles_without_rerunning_tasks(
    tmp_path,
):
    process = await asyncio.create_subprocess_exec(
        sys.executable,
        str(Path(__file__).resolve()),
        str(tmp_path),
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.STDOUT,
    )
    try:
        async with asyncio.timeout(15):
            assert await process.stdout.readline() == b"ready\n", (
                await process.stdout.read()
            ).decode()
            process.terminate()
            output, _ = await process.communicate()
        assert process.returncode == 0, output.decode()
    finally:
        if process.returncode is None:
            process.kill()
            await process.wait()
    database = Database(tmp_path / "runtime.db", tmp_path, managed=False)
    await database.open()
    runtime = Runtime(database, SummaryModel(), verifier=AsyncMock(return_value=True))
    runtime.memory_jobs.scan = no_scan

    def jobs(db):
        return {
            job["kind"]: job
            for job in rows(db, "SELECT * FROM jobs WHERE lease_epoch>0")
            if job["kind"] in {"context.compact", "memory.daily", "task.run", "task.verify"}
        }

    try:
        before = await database.call(jobs)
        assert set(before) == {"context.compact", "memory.daily", "task.run", "task.verify"}
        assert all(
            job["state"] in {"running", "queued"} and job["lease_owner"] is None
            for job in before.values()
        )
        await runtime.start()
        await until(database, lambda db: all(job["state"] == "done" for job in jobs(db).values()))
        after = await database.call(jobs)
        assert after["task.run"]["lease_epoch"] == 1
        assert all(
            after[kind]["lease_epoch"] == 2
            for kind in ("context.compact", "memory.daily", "task.verify")
        )
        assert await database.call(
            lambda db: rows(db, "SELECT state FROM tasks ORDER BY rowid")
        ) == [{"state": "interrupted"}, {"state": "succeeded"}]
    finally:
        await runtime.close()
        await database.close()


async def test_scheduler_and_background_monitor_retry_sqlite_error(store, caplog):
    runtime = Runtime(store, ConversationModel())
    attempts = {"scheduler": 0, "monitor": 0}
    recovered = {name: asyncio.Event() for name in attempts}

    def flaky(name):
        async def tick():
            attempts[name] += 1
            if attempts[name] == 1:
                raise sqlite3.OperationalError("database is locked")
            recovered[name].set()

        return tick

    runtime.scheduler._scan = flaky("scheduler")
    runtime.browser.reconcile = flaky("monitor")
    workers = [
        asyncio.create_task(runtime.scheduler.run()),
        asyncio.create_task(runtime._monitor_browser()),
    ]
    try:
        async with asyncio.timeout(5):
            await asyncio.gather(*(event.wait() for event in recovered.values()))
        assert all(not worker.done() for worker in workers)
        assert "Agent supervisor iteration failed; retrying in 1 seconds" in caplog.text
        assert "Browser operation observation failed; retrying in 1 seconds" in caplog.text
    finally:
        for worker in workers:
            worker.cancel()
        assert all(
            isinstance(result, asyncio.CancelledError)
            for result in await asyncio.gather(*workers, return_exceptions=True)
        )
        await runtime.close()


async def test_stale_claim_cannot_release_the_renewed_job_lease(store):
    runtime = Runtime(store, ConversationModel())
    scheduler = runtime.scheduler
    started = asyncio.Event()
    complete = asyncio.Event()

    async def handler(job):
        started.set()
        await complete.wait()

    scheduler.control_jobs["test.control"] = handler
    await store.call(
        lambda db: db.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms,"
            "lease_owner,lease_until_ms,lease_epoch) "
            "VALUES('lease','test.control','fixture','lease','{}','queued',0,'old',0,4)"
        ),
        write=True,
    )

    def job(db):
        return row(db, "SELECT * FROM jobs WHERE id='lease'")

    stale = await store.call(job)
    await scheduler._scan()
    handle = runtime.active["lease"]["handle"]
    try:
        await asyncio.wait_for(started.wait(), 2)
        before = await store.call(job)
        assert before["lease_owner"] == scheduler.lease_owner and before["lease_epoch"] == 5
        await scheduler._job(stale)
        assert await store.call(job) == before
        await store.call(
            lambda db: db.execute("UPDATE jobs SET lease_until_ms=0 WHERE id='lease'"), write=True
        )
        await scheduler._renew_leases()
        assert (await store.call(job))["lease_until_ms"] > now_ms()
    finally:
        complete.set()
        await handle
        await runtime.close()
    assert (await store.call(job))["lease_owner"] is None


@pytest.mark.parametrize("cancel", [False, True])
async def test_lease_claim_writer_failure_backs_off_and_allows_cancellation(
    store, monkeypatch, cancel
):
    runtime = Runtime(store, ConversationModel())
    scheduler = runtime.scheduler
    admitted = asyncio.Event()
    failure = asyncio.Event()
    claims = 0
    deny = True

    async def handler(job):
        admitted.set()

    scheduler.control_jobs["test.control"] = handler
    await store.call(
        lambda db: db.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES('lease','test.control','fixture','lease','{}','queued',0)"
        ),
        write=True,
    )
    call = store.call

    async def flaky(operation, **kwargs):
        nonlocal claims
        if operation.__name__ == "claim":
            claims += 1
            if deny:
                failure.set()
                raise DomainError("WRITER_BUSY", 503)
        return await call(operation, **kwargs)

    monkeypatch.setattr(store, "call", flaky)
    supervisor = asyncio.create_task(scheduler.run())
    try:
        await asyncio.wait_for(failure.wait(), 2)
        await asyncio.sleep(0.25)
        assert claims == 1 and not admitted.is_set()

        if cancel:
            handle = scheduler.active["lease"]["handle"]
            handle.cancel()
            with pytest.raises(asyncio.CancelledError):
                await handle
        else:
            deny = False
            await asyncio.wait_for(admitted.wait(), 2)
            assert claims == 2
    finally:
        supervisor.cancel()
        await asyncio.gather(supervisor, return_exceptions=True)
        await runtime.close()


async def test_heartbeat_does_not_rescue_an_orphan_lease_after_release_failure(store):
    runtime = Runtime(store, ConversationModel())
    scheduler = runtime.scheduler
    live_started, release_live = asyncio.Event(), asyncio.Event()
    orphan_epochs = []

    async def live(job):
        live_started.set()
        await release_live.wait()

    async def orphan(job):
        orphan_epochs.append(job["lease_epoch"] + 1)

    scheduler.control_jobs.update({"test.live": live, "test.orphan": orphan})

    def seed(db):
        db.executemany(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES(?,?, 'fixture',?,'{}','queued',0)",
            [(key, "test." + key, key) for key in ("live", "orphan")],
        )
        db.execute(
            "CREATE TEMP TRIGGER busy_release BEFORE UPDATE OF lease_owner ON jobs "
            "WHEN OLD.id='orphan' AND NEW.lease_owner IS NULL BEGIN "
            "SELECT RAISE(ABORT, 'release unavailable'); END"
        )

    await store.call(seed, write=True)
    await scheduler._scan()
    try:
        await asyncio.wait_for(live_started.wait(), 2)
        if running := scheduler.active.get("orphan"):
            await running["handle"]
        assert orphan_epochs == [1]

        def expire(db):
            db.execute("DROP TRIGGER busy_release")
            db.execute("UPDATE jobs SET lease_until_ms=0,available_ms=0")
            return row(db, "SELECT lease_owner FROM jobs WHERE id='orphan'")

        assert (await store.call(expire, write=True))["lease_owner"] == scheduler.lease_owner
        await scheduler._renew_leases()
        leases = await store.call(
            lambda db: rows(db, "SELECT id,lease_until_ms FROM jobs ORDER BY id")
        )
        assert leases[0]["lease_until_ms"] > now_ms()
        assert leases[1]["lease_until_ms"] == 0

        await scheduler._scan()
        await scheduler.active["orphan"]["handle"]
        assert orphan_epochs == [1, 2]
    finally:
        release_live.set()
        await runtime.close()


async def test_scheduler_skips_duplicate_team_advances_across_candidate_pages(store, monkeypatch):
    runtime = Runtime(store, ConversationModel(), settings=Settings(workers=3))
    scheduler = runtime.scheduler
    monkeypatch.setattr(scheduler, "_execute_job", blocked)

    def seed(db):
        db.executemany(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES(?,'swarm.advance',?,?,'{}','queued',0)",
            [(f"advance-{index}", "first-team", f"advance-{index}") for index in range(101)]
            + [("other-team", "other-team", "other-team")],
        )
        db.execute(
            "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
            "VALUES('control','swarm.inbox.wakeup','first-team','control','{}','queued',0)"
        )

    try:
        await store.call(seed, write=True)
        await scheduler._scan()
        assert {key: job["group"] for key, job in scheduler.active.items()} == {
            "advance-0": "worker",
            "other-team": "worker",
            "control": "swarm.inbox.wakeup",
        }
    finally:
        await runtime.close()


if __name__ == "__main__":
    asyncio.run(run_until_sigterm(Path(sys.argv[1])))
