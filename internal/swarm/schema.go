package swarm

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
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
	{
		Version: 2,
		Name:    "swarm catalog v2: slug and active uniqueness indexes",
		Fn:      migrateCatalogV2Tx,
	},
}

func migrateCatalogV2Tx(tx *sql.Tx, _ storage.Options) error {
	if err := ensureColumnTx(tx, "swarm_catalog", "slug", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}

	type catalogRow struct {
		id         string
		name       string
		projectID  string
		projectDir string
		archived   int
		slug       string
	}
	rows, err := tx.Query(`SELECT id, name, project_id, project_dir, archived, slug FROM swarm_catalog ORDER BY archived ASC, created_ms ASC, id ASC`)
	if err != nil {
		return err
	}
	var all []catalogRow
	for rows.Next() {
		var r catalogRow
		if err := rows.Scan(&r.id, &r.name, &r.projectID, &r.projectDir, &r.archived, &r.slug); err != nil {
			_ = rows.Close()
			return err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	usedByDir := make(map[string]map[string]bool)
	usedByProj := make(map[string]map[string]bool)
	markUsed := func(dir, pid, slug string) {
		if usedByDir[dir] == nil {
			usedByDir[dir] = make(map[string]bool)
		}
		usedByDir[dir][slug] = true
		if pid != "" {
			if usedByProj[pid] == nil {
				usedByProj[pid] = make(map[string]bool)
			}
			usedByProj[pid][slug] = true
		}
	}

	// Pass 1: register already-valid active slugs so backfill respects them.
	for i := range all {
		r := &all[i]
		orig := r.slug
		r.slug = strings.TrimSpace(r.slug)
		if r.archived == 0 && r.slug != "" && ValidateSlug(r.slug) == nil {
			dirConflict := usedByDir[r.projectDir] != nil && usedByDir[r.projectDir][r.slug]
			projConflict := r.projectID != "" && usedByProj[r.projectID] != nil && usedByProj[r.projectID][r.slug]
			if !dirConflict && !projConflict {
				if r.slug != orig {
					if _, err := tx.Exec(`UPDATE swarm_catalog SET slug = ? WHERE id = ?`, r.slug, r.id); err != nil {
						return err
					}
				}
				markUsed(r.projectDir, r.projectID, r.slug)
				continue
			}
			// Existing duplicate active slug must be disambiguated.
			r.slug = ""
		} else if r.archived != 0 && r.slug != "" && ValidateSlug(r.slug) == nil && r.slug != orig {
			if _, err := tx.Exec(`UPDATE swarm_catalog SET slug = ? WHERE id = ?`, r.slug, r.id); err != nil {
				return err
			}
		}
	}

	// Pass 2: backfill empty/invalid slugs deterministically.
	// Archived rows also avoid colliding with active slugs so unarchiving won't immediately conflict.
	for _, r := range all {
		if r.slug != "" && ValidateSlug(r.slug) == nil {
			continue
		}
		used := make(map[string]bool)
		for k := range usedByDir[r.projectDir] {
			used[k] = true
		}
		if r.projectID != "" {
			for k := range usedByProj[r.projectID] {
				used[k] = true
			}
		}
		slug := GenerateUniqueSlug(r.name, "team", used)
		if _, err := tx.Exec(`UPDATE swarm_catalog SET slug = ? WHERE id = ?`, slug, r.id); err != nil {
			return err
		}
		if r.archived == 0 {
			markUsed(r.projectDir, r.projectID, slug)
		}
	}

	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_swarm_catalog_active_dir_slug ON swarm_catalog(project_dir, slug) WHERE archived = 0`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_swarm_catalog_active_proj_slug ON swarm_catalog(project_id, slug) WHERE archived = 0 AND project_id != ''`); err != nil {
		return err
	}
	return nil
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
	version            int
	name               string
	sql                string
	apply              func(*sql.Tx) error
	disableForeignKeys bool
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
	{
		version:            4,
		name:               "swarm instance v4: member slug, artifact governance, and memory digests",
		apply:              migrateInstanceV4Tx,
		disableForeignKeys: true,
	},
}

func migrateInstanceV4Tx(tx *sql.Tx) error {
	// 1. Rebuild members table: drop table-level UNIQUE(name), add slug column,
	// backfill deterministic slugs, and create active partial unique indexes.
	hasSlugCol, err := hasColumnTx(tx, "members", "slug")
	if err != nil {
		return err
	}

	type memberRow struct {
		id                string
		name              string
		slug              string
		role              string
		mission           string
		missionVersion    int
		executor          string
		model             string
		sessionID         string
		paused            int
		retired           int
		lastError         string
		pendingExecutor   string
		pendingModel      string
		pendingSwitchMode string
		createdMS         int64
		updatedMS         int64
	}

	selectSQL := `SELECT id, name, '', role, mission, mission_version, executor, model,
		session_id, paused, retired, last_error, pending_executor, pending_model, pending_switch_mode,
		created_ms, updated_ms
		FROM members
		ORDER BY retired ASC, CASE WHEN role = 'main' THEN 0 ELSE 1 END, created_ms ASC, id ASC`
	if hasSlugCol {
		selectSQL = `SELECT id, name, slug, role, mission, mission_version, executor, model,
			session_id, paused, retired, last_error, pending_executor, pending_model, pending_switch_mode,
			created_ms, updated_ms
			FROM members
			ORDER BY retired ASC, CASE WHEN role = 'main' THEN 0 ELSE 1 END, created_ms ASC, id ASC`
	}

	rows, err := tx.Query(selectSQL)
	if err != nil {
		return err
	}
	var allMembers []memberRow
	for rows.Next() {
		var m memberRow
		if err := rows.Scan(
			&m.id, &m.name, &m.slug, &m.role, &m.mission, &m.missionVersion, &m.executor, &m.model,
			&m.sessionID, &m.paused, &m.retired, &m.lastError,
			&m.pendingExecutor, &m.pendingModel, &m.pendingSwitchMode,
			&m.createdMS, &m.updatedMS,
		); err != nil {
			_ = rows.Close()
			return err
		}
		allMembers = append(allMembers, m)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	// Disambiguate active case-insensitive duplicate names before creating LOWER(name) unique index.
	// Keep the earliest-created active member's name unchanged; suffix subsequent duplicates with -2, -3...
	activeOrder := make([]int, 0, len(allMembers))
	for i := range allMembers {
		if allMembers[i].retired == 0 {
			activeOrder = append(activeOrder, i)
		}
	}
	// Sort activeOrder by created_ms ASC, id ASC so the earliest member keeps its original name.
	for i := 1; i < len(activeOrder); i++ {
		for j := i; j > 0; j-- {
			a := allMembers[activeOrder[j-1]]
			b := allMembers[activeOrder[j]]
			if b.createdMS < a.createdMS || (b.createdMS == a.createdMS && b.id < a.id) {
				activeOrder[j-1], activeOrder[j] = activeOrder[j], activeOrder[j-1]
			} else {
				break
			}
		}
	}
	usedActiveLowerNames := make(map[string]bool, len(activeOrder))
	for _, idx := range activeOrder {
		m := &allMembers[idx]
		baseName := strings.TrimSpace(m.name)
		lower := strings.ToLower(baseName)
		if !usedActiveLowerNames[lower] {
			m.name = baseName
			usedActiveLowerNames[lower] = true
			continue
		}
		for n := 2; ; n++ {
			cand := fmt.Sprintf("%s-%d", baseName, n)
			candLower := strings.ToLower(cand)
			if !usedActiveLowerNames[candLower] {
				m.name = cand
				usedActiveLowerNames[candLower] = true
				break
			}
		}
	}

	usedActive := make(map[string]bool)
	usedRetired := make(map[string]bool)
	for i := range allMembers {
		m := &allMembers[i]
		m.slug = strings.TrimSpace(m.slug)
		if m.retired == 0 && m.slug != "" && ValidateSlug(m.slug) == nil && !usedActive[m.slug] {
			usedActive[m.slug] = true
		} else if m.retired == 0 {
			m.slug = ""
		}
	}
	for i := range allMembers {
		m := &allMembers[i]
		if m.retired == 0 {
			if m.slug != "" {
				continue
			}
			if m.role == string(RoleMain) && !usedActive["main"] {
				m.slug = "main"
			} else {
				m.slug = GenerateUniqueSlug(m.name, "role", usedActive)
			}
			usedActive[m.slug] = true
		} else {
			if m.slug != "" && ValidateSlug(m.slug) == nil {
				usedRetired[m.slug] = true
				continue
			}
			if m.role == string(RoleMain) && !usedRetired["main"] {
				m.slug = "main"
			} else {
				m.slug = GenerateUniqueSlug(m.name, "role", usedRetired)
			}
			usedRetired[m.slug] = true
		}
	}

	if _, err := tx.Exec(`
CREATE TABLE members_new (
  id                  TEXT PRIMARY KEY,
  name                TEXT NOT NULL,
  slug                TEXT NOT NULL DEFAULT '',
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
);`); err != nil {
		return err
	}

	for _, m := range allMembers {
		if _, err := tx.Exec(
			`INSERT INTO members_new(
				id, name, slug, role, mission, mission_version, executor, model,
				session_id, paused, retired, last_error,
				pending_executor, pending_model, pending_switch_mode,
				created_ms, updated_ms
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.id, m.name, m.slug, m.role, m.mission, m.missionVersion, m.executor, m.model,
			m.sessionID, m.paused, m.retired, m.lastError,
			m.pendingExecutor, m.pendingModel, m.pendingSwitchMode,
			m.createdMS, m.updatedMS,
		); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`DROP TABLE members`); err != nil {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE members_new RENAME TO members`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_members_active_slug ON members(slug) WHERE retired = 0`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_members_active_name ON members(LOWER(name)) WHERE retired = 0`); err != nil {
		return err
	}

	// 2. Upgrade artifacts table with kind, revision, archived, updated_ms, updated_by_*.
	for _, col := range []struct {
		name string
		def  string
	}{
		{"kind", "TEXT NOT NULL DEFAULT 'deliverable'"},
		{"revision", "INTEGER NOT NULL DEFAULT 1"},
		{"archived", "INTEGER NOT NULL DEFAULT 0"},
		{"updated_ms", "INTEGER NOT NULL DEFAULT 0"},
		{"updated_by_member_id", "TEXT NOT NULL DEFAULT ''"},
		{"updated_by_member_name", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := ensureColumnTx(tx, "artifacts", col.name, col.def); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE artifacts SET updated_ms = created_ms WHERE updated_ms = 0`); err != nil {
		return err
	}
	if _, err := tx.Exec(`
UPDATE artifacts
SET archived = 1
WHERE archived = 0
  AND id NOT IN (
    SELECT id FROM (
      SELECT id, ROW_NUMBER() OVER (PARTITION BY task_id, path ORDER BY created_ms DESC, id DESC) AS rn
      FROM artifacts
      WHERE archived = 0
    ) WHERE rn = 1
  )`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_artifacts_active_task_path ON artifacts(task_id, path) WHERE archived = 0`); err != nil {
		return err
	}

	// 3. Create memory_digests table for host-managed memory drift detection.
	if _, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS memory_digests (
  scope_key  TEXT PRIMARY KEY,
  path       TEXT NOT NULL,
  sha256     TEXT NOT NULL,
  bytes      INTEGER NOT NULL DEFAULT 0,
  lines      INTEGER NOT NULL DEFAULT 0,
  updated_ms INTEGER NOT NULL
);`); err != nil {
		return err
	}

	return nil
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

func hasColumnTx(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return false, err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, err
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	return found, nil
}

func ensureColumnTx(tx *sql.Tx, table, column, columnDef string) error {
	found, err := hasColumnTx(tx, table, column)
	if err != nil || found {
		return err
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
	ctx := context.Background()
	for _, step := range instanceSteps {
		conn, err := db.Conn(ctx)
		if err != nil {
			return fmt.Errorf("swarm schema conn step %d: %w", step.version, err)
		}
		if step.disableForeignKeys {
			if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
				_ = conn.Close()
				return fmt.Errorf("swarm schema disable fk step %d: %w", step.version, err)
			}
		}
		err = applyInstanceStepConn(ctx, conn, step)
		if step.disableForeignKeys {
			_, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys=ON`)
			if err == nil {
				if fkErr := checkForeignKeysConn(ctx, conn); fkErr != nil {
					_ = conn.Close()
					return fmt.Errorf("swarm schema fk check step %d: %w", step.version, fkErr)
				}
			}
		}
		_ = conn.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func checkForeignKeysConn(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var violations []string
	for rows.Next() {
		var tbl, parent string
		var rowid sql.NullInt64
		var fkid int
		if err := rows.Scan(&tbl, &rowid, &parent, &fkid); err != nil {
			return err
		}
		violations = append(violations, fmt.Sprintf("%s(rowid=%d)->%s(fk=%d)", tbl, rowid.Int64, parent, fkid))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(violations) > 0 {
		return fmt.Errorf("foreign key violations after migration: %s", strings.Join(violations, ", "))
	}
	return nil
}

func applyInstanceStepConn(ctx context.Context, conn *sql.Conn, step instanceSchemaStep) error {
	tx, err := conn.BeginTx(ctx, nil)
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
		return nil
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
	return nil
}
