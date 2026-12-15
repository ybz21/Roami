import fcntl
import json
import os
import shutil
import sqlite3
import tempfile
from contextlib import contextmanager
from pathlib import Path

import pytest
from jsonschema import Draft202012Validator

from roami_agent.executors.targets import TargetDirectory
from roami_agent.storage import migrations
from roami_agent.storage.database import Database

try:
    from roami_rsi.domain.contracts import require
    from roami_rsi.persistence.ledger import Ledger
    from roami_rsi.persistence.schema import EVALUATION_SCHEMA, PIPELINE_SCHEMA, RESEARCH_SCHEMA
except ModuleNotFoundError:
    Ledger = None  # Production wheel intentionally omits offline roami_rsi.


@pytest.fixture(scope="session", autouse=True)
def _fast_test_storage(tmp_path_factory):
    """Avoid per-test fsync and repeated SQLite migrations across all xdist workers."""
    real_fsync = os.fsync
    real_db_open = Database._open
    real_ledger_connection = Ledger.connection if Ledger is not None else None
    real_check_schema = Draft202012Validator.check_schema
    validated_schemas: set[str] = set()

    def _cached_check_schema(schema, *args, **kwargs):
        if not args and not kwargs:
            try:
                key = json.dumps(schema, sort_keys=True, separators=(",", ":"))
            except TypeError:
                key = None
            if key is not None:
                if key in validated_schemas:
                    return None
                result = real_check_schema(schema)
                validated_schemas.add(key)
                return result
        return real_check_schema(schema, *args, **kwargs)

    Draft202012Validator.check_schema = staticmethod(_cached_check_schema)

    def _noop_fsync(_fd: int) -> None:
        return None

    os.fsync = _noop_fsync

    # Build one fully migrated template runtime.db (and optional RSI ledger template) ONCE per
    # pytest session and share it across all xdist workers via a file lock.
    shared_root = (
        tmp_path_factory.getbasetemp().parent
        if os.environ.get("PYTEST_XDIST_WORKER")
        else tmp_path_factory.getbasetemp()
    )
    template_version = migrations.SCHEMA_VERSION
    template_db_path = shared_root / f"roami-template-runtime-v{template_version}.db"
    template_lock_path = shared_root / f"roami-template-runtime-v{template_version}.lock"
    with template_lock_path.open("a+") as lock_file:
        fcntl.flock(lock_file.fileno(), fcntl.LOCK_EX)
        if not template_db_path.exists():
            build_root = Path(tempfile.mkdtemp(prefix="roami-pytest-db-template-", dir=shared_root))
            try:
                built_path = build_root / "runtime.db"
                template_db = Database(built_path, build_root, managed=False)
                real_db_open(template_db)
                template_db.connection.execute("PRAGMA synchronous=OFF;")
                template_db.connection.execute("PRAGMA wal_checkpoint(TRUNCATE);")
                template_db.connection.close()
                for lock in reversed(template_db.locks):
                    os.close(lock)
                template_db.locks.clear()
                os.replace(built_path, template_db_path)
            finally:
                shutil.rmtree(build_root, ignore_errors=True)

    rsi_template_db_path = None
    if Ledger is not None:
        rsi_template_db_path = shared_root / "roami-template-rsi-v3.db"
        rsi_lock_path = shared_root / "roami-template-rsi-v3.lock"
        with rsi_lock_path.open("a+") as lock_file:
            fcntl.flock(lock_file.fileno(), fcntl.LOCK_EX)
            if not rsi_template_db_path.exists():
                tmp_rsi = shared_root / f"roami-template-rsi-v3.{os.getpid()}.tmp"
                db = sqlite3.connect(tmp_rsi, timeout=10, isolation_level=None)
                try:
                    db.executescript(
                        "PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL; PRAGMA synchronous=OFF;"
                    )
                    db.executescript(EVALUATION_SCHEMA)
                    db.executescript(RESEARCH_SCHEMA)
                    db.executescript(PIPELINE_SCHEMA)
                    db.execute("INSERT OR IGNORE INTO rsi_schema VALUES (3)")
                    db.execute("PRAGMA wal_checkpoint(TRUNCATE);")
                finally:
                    db.close()
                os.chmod(tmp_rsi, 0o600)
                os.replace(tmp_rsi, rsi_template_db_path)
                for suffix in ("-wal", "-shm"):
                    Path(f"{tmp_rsi}{suffix}").unlink(missing_ok=True)

    def _can_seed_template(db_obj: Database) -> bool:
        if db_obj.path.exists() or migrations.SCHEMA_VERSION != template_version:
            return False
        if not db_obj.managed:
            return True
        try:
            layout = json.loads((db_obj.data_root / "storage-layout.json").read_text())
            if (db_obj.data_root / "storage-migration.json").exists():
                return False
            db_root = Path(layout["paths"]["databaseRoot"])
            catalog = json.loads((db_root / "catalog.json").read_text())
            if catalog["instanceId"] != layout["instanceId"]:
                return False
            entry = next((d for d in catalog["databases"] if d["id"] == "agent-runtime"), None)
            return bool(
                entry
                and entry["kind"] == "agent"
                and entry["owner"] == "python-agent"
                and (db_root / entry["path"]).resolve() == db_obj.path.resolve()
                and entry["state"] != "ready"
            )
        except (OSError, ValueError, KeyError, TypeError):
            return False

    def _fast_db_open(self: Database):
        seeded = False
        if _can_seed_template(self):
            self.path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
            shutil.copyfile(template_db_path, self.path)
            seeded = True
        try:
            real_db_open(self)
        except BaseException:
            if seeded and self.path.exists():
                self.path.unlink(missing_ok=True)
            raise
        if self.connection is not None:
            self.connection.execute("PRAGMA synchronous=OFF;")

    @contextmanager
    def _fast_ledger_connection(self: Ledger):
        self.path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        require(not self.path.is_symlink(), "RSI_PRIVATE_LEDGER_REQUIRED")
        lock = os.open(str(self.path) + ".lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
        db = None
        try:
            fcntl.flock(lock, fcntl.LOCK_EX)
            if (
                rsi_template_db_path is not None
                and not self.path.exists()
                and not self.path.is_symlink()
            ):
                shutil.copyfile(rsi_template_db_path, self.path)
                os.chmod(self.path, 0o600)
            else:
                fd = os.open(self.path, os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
                os.fchmod(fd, 0o600)
                os.close(fd)
            db = sqlite3.connect(self.path, timeout=10, isolation_level=None)
            db.row_factory = sqlite3.Row
            exists = db.execute("SELECT 1 FROM sqlite_master WHERE name='rsi_schema'").fetchone()
            if exists:
                require(
                    [r[0] for r in db.execute("SELECT version FROM rsi_schema")] in ([1], [2], [3]),
                    "RSI_LEDGER_VERSION",
                )
            db.executescript(
                "PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL; PRAGMA synchronous=OFF;"
            )
            if not exists or [r[0] for r in db.execute("SELECT version FROM rsi_schema")] != [3]:
                db.executescript(EVALUATION_SCHEMA)
                db.executescript(RESEARCH_SCHEMA)
                db.executescript(PIPELINE_SCHEMA)
                db.execute("DELETE FROM rsi_schema WHERE version IN (1,2)")
                db.execute("INSERT OR IGNORE INTO rsi_schema VALUES (3)")
            yield db
            if db.in_transaction:
                db.commit()
        finally:
            if db is not None:
                db.close()
            os.close(lock)

    Database._open = _fast_db_open
    if Ledger is not None:
        Ledger.connection = _fast_ledger_connection
    try:
        yield
    finally:
        Draft202012Validator.check_schema = staticmethod(real_check_schema)
        Database._open = real_db_open
        if Ledger is not None and real_ledger_connection is not None:
            Ledger.connection = real_ledger_connection
        os.fsync = real_fsync


@pytest.fixture
def delegated_project_id():
    return "project-a"


@pytest.fixture
async def store(tmp_path):
    database = Database(tmp_path / "database/agents/runtime.db", tmp_path, managed=False)
    await database.open()
    yield database
    await database.close()


@pytest.fixture
def mock_executor_catalog(monkeypatch):
    async def executors(self, commands=None):
        return {
            "version": 1,
            "candidates": [
                {
                    "kind": kind,
                    "installed": True,
                    "tracked": True,
                    "interactive": True,
                    "persistent": True,
                    "residentTui": True,
                }
                for kind in ("codex", "claude", "antigravity", "opencode", "pi")
            ],
        }

    # Mock launches must not discover executors through the developer's installed CLI.
    monkeypatch.setattr(TargetDirectory, "executors", executors)
