package swarm

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/ybz21/Roami/internal/storage"
)

// CatalogSchemaSQL defines the lightweight global catalog table stored in swarm-catalog.db.
const CatalogSchemaSQL = `
CREATE TABLE IF NOT EXISTS swarm_catalog (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  project_id  TEXT NOT NULL DEFAULT '',
  project_dir TEXT NOT NULL,
  paused      INTEGER NOT NULL DEFAULT 0,
  archived    INTEGER NOT NULL DEFAULT 0,
  created_ms  INTEGER NOT NULL,
  updated_ms  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_swarm_catalog_project ON swarm_catalog(project_id) WHERE archived = 0;
`

var catalogSteps = []storage.Step{
	{
		Version: 1,
		Name:    "swarm catalog",
		SQL:     CatalogSchemaSQL,
	},
}

// InstancePragmasSQL configures WAL mode, foreign-key enforcement, and lock wait timeout
// on every per-Swarm SQLite instance.
const InstancePragmasSQL = `
PRAGMA journal_mode=WAL;
PRAGMA foreign_keys=ON;
PRAGMA busy_timeout=5000;
PRAGMA synchronous=NORMAL;
`

// InstanceSchemaSQL defines the 7 minimal tables owned exclusively by a single Swarm DB.
// tasks.assignee_member_id is nullable so unassigned tasks satisfy foreign_keys=ON;
// Go maps NULL <-> "".
const InstanceSchemaSQL = `
CREATE TABLE IF NOT EXISTS members (
  id                  TEXT PRIMARY KEY,
  name                TEXT NOT NULL UNIQUE,
  role                TEXT NOT NULL DEFAULT 'member' CHECK(role IN ('main','member')),
  mission             TEXT NOT NULL DEFAULT '',
  mission_version     INTEGER NOT NULL DEFAULT 1,
  executor            TEXT NOT NULL,
  model               TEXT NOT NULL DEFAULT '',
  session_id          TEXT NOT NULL DEFAULT '',
  paused              INTEGER NOT NULL DEFAULT 0,
  retired             INTEGER NOT NULL DEFAULT 0,
  last_error          TEXT NOT NULL DEFAULT '',
  pending_executor    TEXT NOT NULL DEFAULT '',
  pending_model       TEXT NOT NULL DEFAULT '',
  pending_switch_mode TEXT NOT NULL DEFAULT '',
  created_ms          INTEGER NOT NULL,
  updated_ms          INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS tasks (
  id                 TEXT PRIMARY KEY,
  title              TEXT NOT NULL,
  description        TEXT NOT NULL DEFAULT '',
  assignee_member_id TEXT REFERENCES members(id),
  status             TEXT NOT NULL DEFAULT 'todo' CHECK(status IN ('todo','doing','done','blocked')),
  need_human         INTEGER NOT NULL DEFAULT 0,
  version            INTEGER NOT NULL DEFAULT 1,
  created_by         TEXT NOT NULL DEFAULT 'human',
  created_ms         INTEGER NOT NULL,
  updated_ms         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tasks_assignee_status ON tasks(assignee_member_id, status);

CREATE TABLE IF NOT EXISTS messages (
  id                  INTEGER PRIMARY KEY AUTOINCREMENT,
  kind                TEXT NOT NULL CHECK(kind IN ('group','direct','system','tick','cron')),
  author_kind         TEXT NOT NULL CHECK(author_kind IN ('human','member','system')),
  author_member_id    TEXT NOT NULL DEFAULT '',
  author_name         TEXT NOT NULL,
  author_executor     TEXT NOT NULL DEFAULT '',
  author_model        TEXT NOT NULL DEFAULT '',
  recipient_member_id TEXT NOT NULL DEFAULT '',
  body                TEXT NOT NULL,
  mentions_json       TEXT NOT NULL DEFAULT '[]',
  hop_count           INTEGER NOT NULL DEFAULT 0,
  created_ms          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_recipient ON messages(recipient_member_id, id);
CREATE INDEX IF NOT EXISTS idx_messages_kind ON messages(kind, id);

CREATE TABLE IF NOT EXISTS member_reads (
  member_id             TEXT PRIMARY KEY REFERENCES members(id),
  last_delivered_msg_id INTEGER NOT NULL DEFAULT 0,
  last_read_msg_id      INTEGER NOT NULL DEFAULT 0,
  updated_ms            INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS artifacts (
  id          TEXT PRIMARY KEY,
  task_id     TEXT NOT NULL DEFAULT '',
  member_id   TEXT NOT NULL DEFAULT '',
  member_name TEXT NOT NULL,
  path        TEXT NOT NULL,
  summary     TEXT NOT NULL DEFAULT '',
  sha256      TEXT NOT NULL DEFAULT '',
  bytes       INTEGER NOT NULL DEFAULT 0,
  created_ms  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifacts_task ON artifacts(task_id, created_ms DESC);

CREATE TABLE IF NOT EXISTS crons (
  id               TEXT PRIMARY KEY,
  name             TEXT NOT NULL DEFAULT '',
  target_member_id TEXT NOT NULL REFERENCES members(id),
  schedule         TEXT NOT NULL DEFAULT '',
  timezone         TEXT NOT NULL DEFAULT '',
  run_at_ms        INTEGER NOT NULL DEFAULT 0,
  prompt           TEXT NOT NULL,
  delivery_mode    TEXT NOT NULL DEFAULT 'direct',
  enabled          INTEGER NOT NULL DEFAULT 1,
  last_run_ms      INTEGER NOT NULL DEFAULT 0,
  next_run_ms      INTEGER NOT NULL DEFAULT 0,
  created_by       TEXT NOT NULL DEFAULT 'human',
  created_ms       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_crons_due ON crons(enabled, next_run_ms);

CREATE TABLE IF NOT EXISTS tick_state (
  member_id      TEXT PRIMARY KEY REFERENCES members(id),
  last_cursor    TEXT NOT NULL DEFAULT '',
  repeated_count INTEGER NOT NULL DEFAULT 0,
  last_tick_ms   INTEGER NOT NULL DEFAULT 0,
  revive_count   INTEGER NOT NULL DEFAULT 0,
  next_revive_ms INTEGER NOT NULL DEFAULT 0
);
`

const instanceSchemaMetaSQL = `
CREATE TABLE IF NOT EXISTS schema_meta (
  version    INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  applied_at TEXT NOT NULL
);
`

type instanceSchemaStep struct {
	version int
	name    string
	sql     string
	apply   func(*sql.Tx) error
}

var instanceSteps = []instanceSchemaStep{
	{
		version: 1,
		name:    "swarm instance v1",
		sql:     InstanceSchemaSQL,
	},
	{
		version: 2,
		name:    "swarm instance v2: message executor snapshots and deferred member switch",
		apply:   migrateInstanceV2Tx,
	},
	{
		version: 3,
		name:    "swarm instance v3: cron delivery mode",
		apply:   migrateInstanceV3Tx,
	},
}

func migrateInstanceV3Tx(tx *sql.Tx) error {
	return ensureColumnTx(tx, "crons", "delivery_mode", "TEXT NOT NULL DEFAULT 'direct'")
}

func migrateInstanceV2Tx(tx *sql.Tx) error {
	for _, col := range []struct {
		table string
		name  string
		def   string
	}{
		{"messages", "author_executor", "TEXT NOT NULL DEFAULT ''"},
		{"messages", "author_model", "TEXT NOT NULL DEFAULT ''"},
		{"members", "pending_executor", "TEXT NOT NULL DEFAULT ''"},
		{"members", "pending_model", "TEXT NOT NULL DEFAULT ''"},
		{"members", "pending_switch_mode", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := ensureColumnTx(tx, col.table, col.name, col.def); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_kind ON messages(kind, id)`)
	return err
}

func ensureColumnTx(tx *sql.Tx, table, column, columnDef string) error {
	rows, err := tx.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, columnDef))
	return err
}

// EnsureInstanceSchema applies required SQLite PRAGMAs and idempotently brings a
// per-Swarm database up to the latest schema version.
func EnsureInstanceSchema(db *sql.DB) error {
	if _, err := db.Exec(InstancePragmasSQL); err != nil {
		// Fall back when WAL shared memory is unavailable on network filesystems.
		if _, fbErr := db.Exec(`PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;`); fbErr != nil {
			return fmt.Errorf("swarm schema pragmas: %w", err)
		}
	}
	if _, err := db.Exec(instanceSchemaMetaSQL); err != nil {
		return fmt.Errorf("swarm schema meta: %w", err)
	}
	for _, step := range instanceSteps {
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("swarm schema begin step %d: %w", step.version, err)
		}
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM schema_meta WHERE version = ?`, step.version).Scan(&count); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("swarm schema check step %d: %w", step.version, err)
		}
		if count > 0 {
			_ = tx.Rollback()
			continue
		}
		if step.sql != "" {
			if _, err := tx.Exec(step.sql); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("swarm schema apply step %d (%s): %w", step.version, step.name, err)
			}
		}
		if step.apply != nil {
			if err := step.apply(tx); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("swarm schema apply step %d (%s): %w", step.version, step.name, err)
			}
		}
		if _, err := tx.Exec(
			`INSERT INTO schema_meta(version, name, applied_at) VALUES(?, ?, ?)`,
			step.version,
			step.name,
			time.Now().UTC().Format(time.RFC3339),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("swarm schema stamp step %d: %w", step.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("swarm schema commit step %d: %w", step.version, err)
		}
	}
	return nil
}
