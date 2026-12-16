"One SQLite writer thread, with the platform maintenance lock held for its lifetime."

import asyncio
import json
import os
import sqlite3
import threading
from collections.abc import Callable
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import TypeVar

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.local_ipc import lock_file
from roami_agent.protocol.message_content import LITERAL_CONTENT
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.conversation_events import ConversationEvents
from roami_agent.storage.migrations import SCHEMA_VERSION, initial_schema, upgrade_schema

T = TypeVar("T")


class NativeConnection(sqlite3.Connection):
    native_payloads = None
    event_conversations = None
    message_content = LITERAL_CONTENT
    check_schedule_trigger = None
    _on_trace_callback = None
    _applied_trace_callback = None

    def set_trace_callback(self, trace_callback):
        super().set_trace_callback(trace_callback)
        self._applied_trace_callback = trace_callback
        if self._on_trace_callback is not None:
            self._on_trace_callback(trace_callback)


class Database:
    def __init__(self, path: Path, data_root: Path, *, managed: bool = True):
        self.path, self.data_root, self.managed = path, data_root, managed
        self.pool = ThreadPoolExecutor(max_workers=1, thread_name_prefix="agent-db")
        self.read_pool = ThreadPoolExecutor(max_workers=4, thread_name_prefix="agent-db-read")
        self.connection = None
        self._reader_local = threading.local()
        self._readers: list[sqlite3.Connection] = []
        self._readers_lock = threading.Lock()
        self._reader_trace_callback = None
        self.locks = []
        self.closed = False
        self.pending = 0
        self.read_pending = 0
        self.cancelled_writes: set[asyncio.Future] = set()
        self.instance_paths = None
        self.conversation_events = ConversationEvents()
        self.message_content = LITERAL_CONTENT
        self.check_schedule_trigger = None

    async def open(self):
        try:
            await asyncio.get_running_loop().run_in_executor(self.pool, self._open)
        except BaseException:
            await self.close()
            raise

    def _open(self):
        self.data_root.mkdir(parents=True, exist_ok=True, mode=0o700)
        lock_root = self.data_root / "locks"
        lock_root.mkdir(exist_ok=True, mode=0o700)
        for name, exclusive in [("storage", False), ("agent-runtime", True)]:
            lock = os.open(lock_root / f"{name}.lock", os.O_RDWR | os.O_CREAT, 0o600)
            try:
                lock_file(lock, exclusive=exclusive, nonblocking=True)
            except OSError:
                os.close(lock)
                raise DomainError("STORAGE_BUSY", 503) from None
            self.locks.append(lock)
        if self.managed:
            layout = json.loads((self.data_root / "storage-layout.json").read_text())
            if (self.data_root / "storage-migration.json").exists():
                raise DomainError("STORAGE_RECOVERY_REQUIRED", 503)
            self.instance_paths = dict(layout["paths"])
            db_root = Path(layout["paths"]["databaseRoot"])
            catalog = json.loads((db_root / "catalog.json").read_text())
            if catalog["instanceId"] != layout["instanceId"]:
                raise DomainError("STORAGE_INSTANCE_CONFLICT", 503)
            entry = next((d for d in catalog["databases"] if d["id"] == "agent-runtime"), None)
            if (
                not entry
                or entry["kind"] != "agent"
                or entry["owner"] != "python-agent"
                or (db_root / entry["path"]).resolve() != self.path.resolve()
            ):
                raise DomainError("AGENT_DATABASE_NOT_REGISTERED", 503)
            if entry["state"] == "ready" and not self.path.exists():
                raise DomainError("DATABASE_MISSING", 503)
        self.path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        self.connection = sqlite3.connect(self.path, isolation_level=None, factory=NativeConnection)
        os.chmod(self.path, 0o600)
        self.connection.row_factory = sqlite3.Row
        self.connection.executescript("PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON;")
        has_schema = self.connection.execute(
            "SELECT 1 FROM sqlite_master WHERE name='schema_meta'"
        ).fetchone()
        if not has_schema:
            if self.connection.execute("SELECT 1 FROM sqlite_master WHERE type='table'").fetchone():
                raise DomainError("AGENT_SCHEMA_UNKNOWN", 503)
            schema = initial_schema()
            # executescript commits beforehand; migration contents are one explicit transaction.
            pragmas, ddl = schema.split("CREATE TABLE schema_meta", 1)
            self.connection.executescript(pragmas)
            self.connection.executescript(
                "BEGIN IMMEDIATE; CREATE TABLE schema_meta" + ddl + "COMMIT;"
            )
        version = self.connection.execute("SELECT MAX(version) FROM schema_meta").fetchone()[0]
        if not isinstance(version, int) or not 1 <= version <= SCHEMA_VERSION:
            raise DomainError("AGENT_SCHEMA_UNSUPPORTED", 503)
        self.connection.executescript("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;")
        upgrade_schema(self.connection, version)
        from roami_agent.storage.native_payloads import NativePayloads

        home = (self.instance_paths or {}).get("homeRoot") or self.data_root
        if self.connection.execute(
            "SELECT 1 FROM sqlite_master WHERE name='native_storage_config'"
        ).fetchone():
            key = self.connection.execute(
                "SELECT reference_key FROM native_storage_config WHERE id=1"
            ).fetchone()[0]
            self.connection.native_payloads = NativePayloads(
                Path(home) / "agents" / "native", bytes.fromhex(key)
            )
        self._configure(self.connection)

    @staticmethod
    def _configure(connection):
        connection.create_function(
            "native_content",
            1,
            connection.native_payloads.resolve
            if connection.native_payloads
            else lambda value: value,
        )
        from roami_agent.storage.native_public_record import public_json

        connection.create_function("native_public", 1, public_json)

    def _set_reader_trace_callback(self, callback):
        self._reader_trace_callback = callback

    def _reader(self):
        reader = getattr(self._reader_local, "connection", None)
        if reader is None:
            reader = sqlite3.connect(
                self.path.resolve().as_uri() + "?mode=ro",
                uri=True,
                isolation_level=None,
                check_same_thread=False,
                factory=NativeConnection,
            )
            try:
                reader.row_factory = sqlite3.Row
                reader.native_payloads = self.connection.native_payloads
                reader._on_trace_callback = self._set_reader_trace_callback
                reader.executescript(
                    "PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON; PRAGMA query_only=ON;"
                )
                self._configure(reader)
            except BaseException:
                reader.close()
                raise
            self._reader_local.connection = reader
            with self._readers_lock:
                self._readers.append(reader)
        return reader

    async def call(self, fn: Callable[[sqlite3.Connection], T], *, write: bool = False) -> T:
        if self.closed:
            raise DomainError("RUNTIME_CLOSED", 503)
        counter = "pending" if write else "read_pending"
        if getattr(self, counter) >= 256:
            raise DomainError("WRITER_BUSY", 503)
        setattr(self, counter, getattr(self, counter) + 1)
        loop = asyncio.get_running_loop()

        def execute():
            connection = self.connection if write else self._reader()
            try:
                if not write:
                    trace_callback = self._reader_trace_callback
                    if connection._applied_trace_callback is not trace_callback:
                        sqlite3.Connection.set_trace_callback(connection, trace_callback)
                        connection._applied_trace_callback = trace_callback
                connection.message_content = self.message_content
                connection.check_schedule_trigger = self.check_schedule_trigger
                connection.execute("BEGIN IMMEDIATE" if write else "BEGIN")
                if write:
                    connection.event_conversations = set()
                result = fn(connection)
                connection.execute("COMMIT")
                if write and connection.event_conversations:
                    loop.call_soon_threadsafe(
                        self.conversation_events.publish, connection.event_conversations
                    )
                return result
            except BaseException:
                if connection.in_transaction:
                    connection.execute("ROLLBACK")
                raise
            finally:
                if write:
                    connection.event_conversations = None

        try:
            while not write and self.cancelled_writes:
                # Reconcile writes whose callers have already observed cancellation.
                await asyncio.wait(tuple(self.cancelled_writes))
                if self.closed:
                    raise DomainError("RUNTIME_CLOSED", 503)
            future = loop.run_in_executor(self.pool if write else self.read_pool, execute)
        except BaseException:
            setattr(self, counter, getattr(self, counter) - 1)
            raise

        # A cancelled HTTP request must not release capacity while its transaction is running.
        def completed(done):
            setattr(self, counter, getattr(self, counter) - 1)
            if write:
                self.cancelled_writes.discard(done)
            if not done.cancelled():
                done.exception()

        future.add_done_callback(completed)
        try:
            return await asyncio.shield(future)
        except asyncio.CancelledError:
            if write and not future.done():
                self.cancelled_writes.add(future)
            raise

    async def close(self):
        if self.closed:
            return
        self.closed = True

        def finish():
            if self.connection:
                self.connection.close()
            for lock in reversed(self.locks):
                os.close(lock)
            self.locks.clear()

        loop = asyncio.get_running_loop()

        await loop.run_in_executor(None, self.read_pool.shutdown, True)
        with self._readers_lock:
            for reader in self._readers:
                reader.close()
            self._readers.clear()
        await loop.run_in_executor(self.pool, finish)
        self.pool.shutdown(wait=True)


def hydrated(connection, value):
    result = dict(value)
    resolver = getattr(connection, "native_payloads", None)
    if resolver:
        for key, content in result.items():
            if key.endswith("_json"):
                result[key] = resolver.resolve(content)
    return result


def row(connection, sql: str, args=()):
    value = connection.execute(sql, args).fetchone()
    return hydrated(connection, value) if value else None


def rows(connection, sql: str, args=()):
    return [hydrated(connection, r) for r in connection.execute(sql, args)]


def event(connection, conversation_id: str, kind: str, payload, *, key=None, **refs) -> int:
    fields = {
        "conversation_id": conversation_id,
        "kind": kind,
        "payload_json": encoded(payload),
        "event_key": key or identity(),
        "created_ms": now_ms(),
        **refs,
    }
    keys = ",".join(fields)
    values = ",".join("?" for _ in fields)
    cursor = connection.execute(
        f"INSERT INTO events ({keys}) VALUES ({values})", tuple(fields.values())
    ).lastrowid
    if getattr(connection, "event_conversations", None) is not None:
        connection.event_conversations.add(conversation_id)
    if refs.get("task_id") and kind in {
        "task.succeeded",
        "task.failed",
        "task.waiting_user",
        "task.cancelled",
        "task.interrupted",
        "task.steered",
    }:
        for item in connection.execute(
            "SELECT swarm_id FROM swarm_work_items WHERE task_id=?", (refs["task_id"],)
        ):
            connection.execute(
                "INSERT OR IGNORE INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) VALUES(?,'swarm.advance',?,?,?,'queued',?)",
                (identity(), item[0], "swarm.event:" + str(cursor), "{}", now_ms()),
            )
    return cursor
