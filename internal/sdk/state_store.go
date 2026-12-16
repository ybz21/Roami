package sdk

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrSessionNotFound = errors.New("SESSION_NOT_FOUND")
	ErrSkillNotFound   = errors.New("SKILL_NOT_FOUND")
	ErrMCPNotFound     = errors.New("MCP_NOT_FOUND")
)

// PersistedSession represents a durable logical SDK session decoupled from its runtime PTY process.
type PersistedSession struct {
	ID                string           `json:"sessionId"`
	Owner             Principal        `json:"owner"`
	ScopeKey          string           `json:"scopeKey,omitempty"`
	Title             string           `json:"title"`
	Agent             string           `json:"agent"`
	Model             string           `json:"model,omitempty"`
	WorkspaceID       string           `json:"workspaceId"`
	Workdir           string           `json:"workdir"`
	Branch            string           `json:"branch,omitempty"`
	Folders           []FolderMount    `json:"folders"`
	Skills            []SkillInput     `json:"skills"`
	MCPs              []MCPServerInput `json:"mcps"`
	ContextEnvelope   map[string]any   `json:"contextEnvelope,omitempty"`
	Generation        int              `json:"generation"`
	ProviderSessionID string           `json:"providerSessionId"`
	RuntimePaneID     string           `json:"runtimePaneId,omitempty"`
	TranscriptRoot    string           `json:"transcriptRoot,omitempty"`
	State             string           `json:"state"` // created | running | hibernated | archived | deleted
	LastActiveAt      time.Time        `json:"lastActiveAt"`
	CreatedAt         time.Time        `json:"createdAt"`
	UpdatedAt         time.Time        `json:"updatedAt"`
}

// UserSkillRecord represents a persisted per-user uploaded skill package.
type UserSkillRecord struct {
	ID             string    `json:"id"`
	Owner          Principal `json:"-"`
	Name           string    `json:"name"`
	Description    string    `json:"description,omitempty"`
	Source         string    `json:"source"` // upload_archive | upload_dir | inline
	StorageDir     string    `json:"-"`
	FileCount      int       `json:"fileCount"`
	TotalBytes     int64     `json:"totalBytes"`
	EnabledDefault bool      `json:"enabledDefault"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// UserMCPRecord represents a persisted per-user imported/configured MCP server.
type UserMCPRecord struct {
	ID               string            `json:"id"`
	Owner            Principal         `json:"-"`
	Name             string            `json:"name"`
	Transport        string            `json:"transport"` // streamable_http | sse | stdio_template
	URL              string            `json:"url,omitempty"`
	TemplateID       string            `json:"templateId,omitempty"`
	Headers          map[string]string `json:"-"`
	HeaderKeys       []string          `json:"headerKeys,omitempty"`
	HeaderSecretRefs map[string]string `json:"headerSecretRefs,omitempty"`
	EnabledDefault   bool              `json:"enabledDefault"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
}

// StateStore persists SDK workspaces, sessions, and per-user skill/MCP libraries in SQLite.
type StateStore struct {
	db *sql.DB
}

// OpenStateStore initializes (or opens) <dataDir>/sdk-state.db with WAL mode and schema migrations.
func OpenStateStore(dataDir string) (*StateStore, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("dataDir is required for SDK state store")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "sdk-state.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateSDKStateDB(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &StateStore{db: db}, nil
}

func (s *StateStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func migrateSDKStateDB(db *sql.DB) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS sdk_workspaces (
	id           TEXT PRIMARY KEY,
	app_id       TEXT NOT NULL,
	tenant_id    TEXT NOT NULL,
	user_id      TEXT NOT NULL,
	mode         TEXT NOT NULL,
	workdir      TEXT NOT NULL,
	branch       TEXT NOT NULL DEFAULT '',
	ephemeral    INTEGER NOT NULL DEFAULT 0,
	read_only    INTEGER NOT NULL DEFAULT 0,
	folders_json TEXT NOT NULL DEFAULT '[]',
	total_bytes  INTEGER NOT NULL DEFAULT 0,
	created_at   TEXT NOT NULL,
	updated_at   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sdk_ws_owner ON sdk_workspaces(app_id, tenant_id, user_id);

CREATE TABLE IF NOT EXISTS sdk_sessions (
	id                  TEXT PRIMARY KEY,
	app_id              TEXT NOT NULL,
	tenant_id           TEXT NOT NULL,
	user_id             TEXT NOT NULL,
	scope_key           TEXT NOT NULL DEFAULT '',
	title               TEXT NOT NULL DEFAULT '',
	agent               TEXT NOT NULL,
	model               TEXT NOT NULL DEFAULT '',
	workspace_id        TEXT NOT NULL,
	workdir             TEXT NOT NULL,
	branch              TEXT NOT NULL DEFAULT '',
	folders_json        TEXT NOT NULL DEFAULT '[]',
	skills_json         TEXT NOT NULL DEFAULT '[]',
	mcps_json           TEXT NOT NULL DEFAULT '[]',
	context_json        TEXT NOT NULL DEFAULT '{}',
	generation          INTEGER NOT NULL DEFAULT 1,
	provider_session_id TEXT NOT NULL DEFAULT '',
	runtime_pane_id     TEXT NOT NULL DEFAULT '',
	transcript_root     TEXT NOT NULL DEFAULT '',
	state               TEXT NOT NULL,
	last_active_at      TEXT NOT NULL,
	created_at          TEXT NOT NULL,
	updated_at          TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sdk_sess_owner ON sdk_sessions(app_id, tenant_id, user_id, state, last_active_at DESC);

CREATE TABLE IF NOT EXISTS sdk_user_skills (
	id              TEXT PRIMARY KEY,
	app_id          TEXT NOT NULL,
	tenant_id       TEXT NOT NULL,
	user_id         TEXT NOT NULL,
	name            TEXT NOT NULL,
	description     TEXT NOT NULL DEFAULT '',
	source          TEXT NOT NULL,
	storage_dir     TEXT NOT NULL,
	file_count      INTEGER NOT NULL DEFAULT 0,
	total_bytes     INTEGER NOT NULL DEFAULT 0,
	enabled_default INTEGER NOT NULL DEFAULT 1,
	created_at      TEXT NOT NULL,
	updated_at      TEXT NOT NULL,
	UNIQUE(app_id, tenant_id, user_id, name)
);
CREATE INDEX IF NOT EXISTS idx_sdk_skills_owner ON sdk_user_skills(app_id, tenant_id, user_id);

CREATE TABLE IF NOT EXISTS sdk_user_mcps (
	id                TEXT PRIMARY KEY,
	app_id            TEXT NOT NULL,
	tenant_id         TEXT NOT NULL,
	user_id           TEXT NOT NULL,
	name              TEXT NOT NULL,
	transport         TEXT NOT NULL,
	url               TEXT NOT NULL DEFAULT '',
	template_id       TEXT NOT NULL DEFAULT '',
	headers_json      TEXT NOT NULL DEFAULT '{}',
	secret_refs_json  TEXT NOT NULL DEFAULT '{}',
	enabled_default   INTEGER NOT NULL DEFAULT 1,
	created_at        TEXT NOT NULL,
	updated_at        TEXT NOT NULL,
	UNIQUE(app_id, tenant_id, user_id, name)
);
CREATE INDEX IF NOT EXISTS idx_sdk_mcps_owner ON sdk_user_mcps(app_id, tenant_id, user_id);
`
	_, err := db.Exec(ddl)
	return err
}

func formatTS(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTS(raw string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return time.Now().UTC()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SaveWorkspace inserts or updates a workspace owned by owner.
func (s *StateStore) SaveWorkspace(owner Principal, rec *WorkspaceRecord) error {
	if s == nil || rec == nil {
		return nil
	}
	o := owner.Normalize()
	foldersRaw, err := json.Marshal(rec.Folders)
	if err != nil {
		return fmt.Errorf("marshal workspace %s folders: %w", rec.ID, err)
	}
	now := formatTS(time.Now().UTC())
	created := formatTS(rec.CreatedAt)
	_, err = s.db.Exec(`
INSERT INTO sdk_workspaces (
	id, app_id, tenant_id, user_id, mode, workdir, branch, ephemeral, read_only, folders_json, total_bytes, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	workdir = excluded.workdir,
	branch = excluded.branch,
	read_only = excluded.read_only,
	folders_json = excluded.folders_json,
	total_bytes = excluded.total_bytes,
	updated_at = excluded.updated_at
WHERE app_id = excluded.app_id AND tenant_id = excluded.tenant_id AND user_id = excluded.user_id
`,
		rec.ID, o.AppID, o.TenantID, o.UserID,
		rec.Mode, rec.Workdir, rec.Branch, boolToInt(rec.Ephemeral), boolToInt(rec.ReadOnly),
		string(foldersRaw), rec.TotalBytes, created, now,
	)
	return err
}

// GetWorkspace fetches a workspace strictly scoped to owner.
func (s *StateStore) GetWorkspace(owner Principal, id string) (*WorkspaceRecord, error) {
	if s == nil {
		return nil, ErrWorkspaceNotFound
	}
	o := owner.Normalize()
	var rec WorkspaceRecord
	var eph, ro int
	var foldersRaw, createdRaw string
	err := s.db.QueryRow(`
SELECT id, mode, workdir, branch, ephemeral, read_only, folders_json, total_bytes, created_at
FROM sdk_workspaces
WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ?
`, id, o.AppID, o.TenantID, o.UserID).Scan(
		&rec.ID, &rec.Mode, &rec.Workdir, &rec.Branch, &eph, &ro, &foldersRaw, &rec.TotalBytes, &createdRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrWorkspaceNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.Owner = o
	rec.Ephemeral = eph != 0
	rec.ReadOnly = ro != 0
	if strings.TrimSpace(foldersRaw) != "" {
		if err := json.Unmarshal([]byte(foldersRaw), &rec.Folders); err != nil {
			return nil, fmt.Errorf("decode workspace %s folders: %w", rec.ID, err)
		}
	}
	rec.CreatedAt = parseTS(createdRaw)
	return &rec, nil
}

// SaveSession inserts or updates a persisted logical session.
func (s *StateStore) SaveSession(rec *PersistedSession) error {
	if s == nil || rec == nil {
		return nil
	}
	o := rec.Owner.Normalize()
	rec.Owner = o
	now := time.Now().UTC()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.LastActiveAt.IsZero() {
		rec.LastActiveAt = now
	}
	rec.UpdatedAt = now
	if rec.Generation <= 0 {
		rec.Generation = 1
	}

	foldersRaw, err := json.Marshal(rec.Folders)
	if err != nil {
		return fmt.Errorf("marshal session %s folders: %w", rec.ID, err)
	}
	skillsRaw, err := json.Marshal(rec.Skills)
	if err != nil {
		return fmt.Errorf("marshal session %s skills: %w", rec.ID, err)
	}
	mcpsRaw, err := json.Marshal(rec.MCPs)
	if err != nil {
		return fmt.Errorf("marshal session %s mcps: %w", rec.ID, err)
	}
	ctxRaw, err := json.Marshal(rec.ContextEnvelope)
	if err != nil {
		return fmt.Errorf("marshal session %s context: %w", rec.ID, err)
	}
	if len(ctxRaw) == 0 || string(ctxRaw) == "null" {
		ctxRaw = []byte("{}")
	}

	_, err = s.db.Exec(`
INSERT INTO sdk_sessions (
	id, app_id, tenant_id, user_id, scope_key, title, agent, model, workspace_id, workdir, branch,
	folders_json, skills_json, mcps_json, context_json, generation, provider_session_id,
	runtime_pane_id, transcript_root, state, last_active_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	scope_key = excluded.scope_key,
	title = excluded.title,
	agent = excluded.agent,
	model = excluded.model,
	workspace_id = excluded.workspace_id,
	workdir = excluded.workdir,
	branch = excluded.branch,
	folders_json = excluded.folders_json,
	skills_json = excluded.skills_json,
	mcps_json = excluded.mcps_json,
	context_json = excluded.context_json,
	generation = excluded.generation,
	provider_session_id = excluded.provider_session_id,
	runtime_pane_id = excluded.runtime_pane_id,
	transcript_root = excluded.transcript_root,
	state = excluded.state,
	last_active_at = excluded.last_active_at,
	updated_at = excluded.updated_at
WHERE app_id = excluded.app_id AND tenant_id = excluded.tenant_id AND user_id = excluded.user_id
`,
		rec.ID, o.AppID, o.TenantID, o.UserID, rec.ScopeKey, rec.Title, rec.Agent, rec.Model,
		rec.WorkspaceID, rec.Workdir, rec.Branch,
		string(foldersRaw), string(skillsRaw), string(mcpsRaw), string(ctxRaw),
		rec.Generation, rec.ProviderSessionID, rec.RuntimePaneID, rec.TranscriptRoot,
		rec.State, formatTS(rec.LastActiveAt), formatTS(rec.CreatedAt), formatTS(rec.UpdatedAt),
	)
	return err
}

func scanPersistedSession(scan func(dest ...any) error) (*PersistedSession, error) {
	var rec PersistedSession
	var foldersRaw, skillsRaw, mcpsRaw, ctxRaw, lastRaw, createdRaw, updatedRaw string
	err := scan(
		&rec.ID, &rec.Owner.AppID, &rec.Owner.TenantID, &rec.Owner.UserID,
		&rec.ScopeKey, &rec.Title, &rec.Agent, &rec.Model, &rec.WorkspaceID, &rec.Workdir, &rec.Branch,
		&foldersRaw, &skillsRaw, &mcpsRaw, &ctxRaw,
		&rec.Generation, &rec.ProviderSessionID, &rec.RuntimePaneID, &rec.TranscriptRoot,
		&rec.State, &lastRaw, &createdRaw, &updatedRaw,
	)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(foldersRaw) != "" {
		if err := json.Unmarshal([]byte(foldersRaw), &rec.Folders); err != nil {
			return nil, fmt.Errorf("decode session %s folders: %w", rec.ID, err)
		}
	}
	if strings.TrimSpace(skillsRaw) != "" {
		if err := json.Unmarshal([]byte(skillsRaw), &rec.Skills); err != nil {
			return nil, fmt.Errorf("decode session %s skills: %w", rec.ID, err)
		}
	}
	if strings.TrimSpace(mcpsRaw) != "" {
		if err := json.Unmarshal([]byte(mcpsRaw), &rec.MCPs); err != nil {
			return nil, fmt.Errorf("decode session %s mcps: %w", rec.ID, err)
		}
	}
	if strings.TrimSpace(ctxRaw) != "" {
		if err := json.Unmarshal([]byte(ctxRaw), &rec.ContextEnvelope); err != nil {
			return nil, fmt.Errorf("decode session %s context: %w", rec.ID, err)
		}
	}
	if rec.Folders == nil {
		rec.Folders = []FolderMount{}
	}
	if rec.Skills == nil {
		rec.Skills = []SkillInput{}
	}
	if rec.MCPs == nil {
		rec.MCPs = []MCPServerInput{}
	}
	rec.LastActiveAt = parseTS(lastRaw)
	rec.CreatedAt = parseTS(createdRaw)
	rec.UpdatedAt = parseTS(updatedRaw)
	return &rec, nil
}

const sessionColumns = `
id, app_id, tenant_id, user_id, scope_key, title, agent, model, workspace_id, workdir, branch,
folders_json, skills_json, mcps_json, context_json, generation, provider_session_id,
runtime_pane_id, transcript_root, state, last_active_at, created_at, updated_at`

// GetSession returns a session strictly owned by owner (returns ErrSessionNotFound on mismatch).
func (s *StateStore) GetSession(owner Principal, id string) (*PersistedSession, error) {
	if s == nil {
		return nil, ErrSessionNotFound
	}
	o := owner.Normalize()
	row := s.db.QueryRow(`SELECT `+sessionColumns+` FROM sdk_sessions WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ? AND state != 'deleted'`,
		id, o.AppID, o.TenantID, o.UserID)
	rec, err := scanPersistedSession(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSessionNotFound
	}
	return rec, err
}

// FindActiveByScope returns the most recent non-archived/non-deleted session for (owner, scopeKey).
func (s *StateStore) FindActiveByScope(owner Principal, scopeKey string) (*PersistedSession, error) {
	if s == nil {
		return nil, ErrSessionNotFound
	}
	o := owner.Normalize()
	var row *sql.Row
	if strings.TrimSpace(scopeKey) != "" {
		row = s.db.QueryRow(`SELECT `+sessionColumns+` FROM sdk_sessions
WHERE app_id = ? AND tenant_id = ? AND user_id = ? AND scope_key = ? AND state IN ('created','running','hibernated')
ORDER BY last_active_at DESC LIMIT 1`, o.AppID, o.TenantID, o.UserID, strings.TrimSpace(scopeKey))
	} else {
		row = s.db.QueryRow(`SELECT `+sessionColumns+` FROM sdk_sessions
WHERE app_id = ? AND tenant_id = ? AND user_id = ? AND state IN ('created','running','hibernated')
ORDER BY last_active_at DESC LIMIT 1`, o.AppID, o.TenantID, o.UserID)
	}
	rec, err := scanPersistedSession(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSessionNotFound
	}
	return rec, err
}

// ListSessions lists sessions belonging exclusively to owner sorted by last_active_at DESC.
func (s *StateStore) ListSessions(owner Principal, scopeKey string, includeArchived bool) ([]*PersistedSession, error) {
	if s == nil {
		return nil, nil
	}
	o := owner.Normalize()
	query := `SELECT ` + sessionColumns + ` FROM sdk_sessions WHERE app_id = ? AND tenant_id = ? AND user_id = ?`
	args := []any{o.AppID, o.TenantID, o.UserID}
	if strings.TrimSpace(scopeKey) != "" {
		query += ` AND scope_key = ?`
		args = append(args, strings.TrimSpace(scopeKey))
	}
	if includeArchived {
		query += ` AND state != 'deleted'`
	} else {
		query += ` AND state IN ('created','running','hibernated')`
	}
	query += ` ORDER BY last_active_at DESC LIMIT 200`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PersistedSession, 0)
	for rows.Next() {
		rec, err := scanPersistedSession(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListRunningByOwner returns all currently running sessions for owner ordered oldest-active first (for LRU hibernation).
func (s *StateStore) ListRunningByOwner(owner Principal) ([]*PersistedSession, error) {
	if s == nil {
		return nil, nil
	}
	o := owner.Normalize()
	rows, err := s.db.Query(`SELECT `+sessionColumns+` FROM sdk_sessions
WHERE app_id = ? AND tenant_id = ? AND user_id = ? AND state = 'running'
ORDER BY last_active_at ASC`, o.AppID, o.TenantID, o.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PersistedSession, 0)
	for rows.Next() {
		rec, err := scanPersistedSession(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListIdleRunning returns sessions across all users whose state is 'running' and last_active_at < cutoff.
func (s *StateStore) ListIdleRunning(cutoff time.Time) ([]*PersistedSession, error) {
	if s == nil {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT `+sessionColumns+` FROM sdk_sessions WHERE state = 'running' AND last_active_at < ?`, formatTS(cutoff))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PersistedSession, 0)
	for rows.Next() {
		rec, err := scanPersistedSession(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteSession soft-deletes a session strictly owned by owner.
func (s *StateStore) DeleteSession(owner Principal, id string) error {
	if s == nil {
		return ErrSessionNotFound
	}
	o := owner.Normalize()
	res, err := s.db.Exec(`UPDATE sdk_sessions SET state = 'deleted', updated_at = ? WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ?`,
		formatTS(time.Now().UTC()), id, o.AppID, o.TenantID, o.UserID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrSessionNotFound
	}
	return nil
}

// UpsertUserSkill inserts or replaces a user's uploaded skill by (owner, name).
func (s *StateStore) UpsertUserSkill(rec *UserSkillRecord) error {
	if s == nil || rec == nil {
		return nil
	}
	o := rec.Owner.Normalize()
	rec.Owner = o
	now := time.Now().UTC()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	_, err := s.db.Exec(`
INSERT INTO sdk_user_skills (
	id, app_id, tenant_id, user_id, name, description, source, storage_dir, file_count, total_bytes, enabled_default, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(app_id, tenant_id, user_id, name) DO UPDATE SET
	description = excluded.description,
	source = excluded.source,
	storage_dir = excluded.storage_dir,
	file_count = excluded.file_count,
	total_bytes = excluded.total_bytes,
	enabled_default = excluded.enabled_default,
	updated_at = excluded.updated_at
`,
		rec.ID, o.AppID, o.TenantID, o.UserID, rec.Name, rec.Description, rec.Source,
		rec.StorageDir, rec.FileCount, rec.TotalBytes, boolToInt(rec.EnabledDefault),
		formatTS(rec.CreatedAt), formatTS(rec.UpdatedAt),
	)
	if err != nil {
		return err
	}
	// Reload canonical ID in case of name upsert.
	if err := s.db.QueryRow(`SELECT id FROM sdk_user_skills WHERE app_id = ? AND tenant_id = ? AND user_id = ? AND name = ?`,
		o.AppID, o.TenantID, o.UserID, rec.Name).Scan(&rec.ID); err != nil {
		return err
	}
	return nil
}

// ListUserSkills returns all uploaded skills belonging to owner.
func (s *StateStore) ListUserSkills(owner Principal) ([]*UserSkillRecord, error) {
	if s == nil {
		return nil, nil
	}
	o := owner.Normalize()
	rows, err := s.db.Query(`
SELECT id, name, description, source, storage_dir, file_count, total_bytes, enabled_default, created_at, updated_at
FROM sdk_user_skills
WHERE app_id = ? AND tenant_id = ? AND user_id = ?
ORDER BY updated_at DESC`, o.AppID, o.TenantID, o.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*UserSkillRecord, 0)
	for rows.Next() {
		var rec UserSkillRecord
		var en int
		var createdRaw, updatedRaw string
		if err := rows.Scan(&rec.ID, &rec.Name, &rec.Description, &rec.Source, &rec.StorageDir, &rec.FileCount, &rec.TotalBytes, &en, &createdRaw, &updatedRaw); err != nil {
			return nil, err
		}
		rec.Owner = o
		rec.EnabledDefault = en != 0
		rec.CreatedAt = parseTS(createdRaw)
		rec.UpdatedAt = parseTS(updatedRaw)
		out = append(out, &rec)
	}
	return out, rows.Err()
}

// GetUserSkill fetches a single uploaded skill owned by owner.
func (s *StateStore) GetUserSkill(owner Principal, id string) (*UserSkillRecord, error) {
	if s == nil {
		return nil, ErrSkillNotFound
	}
	o := owner.Normalize()
	var rec UserSkillRecord
	var en int
	var createdRaw, updatedRaw string
	err := s.db.QueryRow(`
SELECT id, name, description, source, storage_dir, file_count, total_bytes, enabled_default, created_at, updated_at
FROM sdk_user_skills
WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ?`, id, o.AppID, o.TenantID, o.UserID).Scan(
		&rec.ID, &rec.Name, &rec.Description, &rec.Source, &rec.StorageDir, &rec.FileCount, &rec.TotalBytes, &en, &createdRaw, &updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSkillNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.Owner = o
	rec.EnabledDefault = en != 0
	rec.CreatedAt = parseTS(createdRaw)
	rec.UpdatedAt = parseTS(updatedRaw)
	return &rec, nil
}

// SetUserSkillEnabled toggles enabled_default on a user's skill.
func (s *StateStore) SetUserSkillEnabled(owner Principal, id string, enabled bool) (*UserSkillRecord, error) {
	if s == nil {
		return nil, ErrSkillNotFound
	}
	o := owner.Normalize()
	res, err := s.db.Exec(`UPDATE sdk_user_skills SET enabled_default = ?, updated_at = ? WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ?`,
		boolToInt(enabled), formatTS(time.Now().UTC()), id, o.AppID, o.TenantID, o.UserID)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrSkillNotFound
	}
	return s.GetUserSkill(owner, id)
}

// DeleteUserSkill removes a user's uploaded skill record and returns its storageDir for cleanup.
func (s *StateStore) DeleteUserSkill(owner Principal, id string) (string, error) {
	rec, err := s.GetUserSkill(owner, id)
	if err != nil {
		return "", err
	}
	o := owner.Normalize()
	_, err = s.db.Exec(`DELETE FROM sdk_user_skills WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ?`,
		id, o.AppID, o.TenantID, o.UserID)
	return rec.StorageDir, err
}

// UpsertUserMCP inserts or replaces a user's MCP config by (owner, name).
func (s *StateStore) UpsertUserMCP(rec *UserMCPRecord) error {
	if s == nil || rec == nil {
		return nil
	}
	o := rec.Owner.Normalize()
	rec.Owner = o
	now := time.Now().UTC()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	headersRaw, err := json.Marshal(rec.Headers)
	if err != nil {
		return fmt.Errorf("marshal mcp %s headers: %w", rec.Name, err)
	}
	if len(headersRaw) == 0 || string(headersRaw) == "null" {
		headersRaw = []byte("{}")
	}
	refsRaw, err := json.Marshal(rec.HeaderSecretRefs)
	if err != nil {
		return fmt.Errorf("marshal mcp %s secret_refs: %w", rec.Name, err)
	}
	if len(refsRaw) == 0 || string(refsRaw) == "null" {
		refsRaw = []byte("{}")
	}
	_, err = s.db.Exec(`
INSERT INTO sdk_user_mcps (
	id, app_id, tenant_id, user_id, name, transport, url, template_id, headers_json, secret_refs_json, enabled_default, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(app_id, tenant_id, user_id, name) DO UPDATE SET
	transport = excluded.transport,
	url = excluded.url,
	template_id = excluded.template_id,
	headers_json = excluded.headers_json,
	secret_refs_json = excluded.secret_refs_json,
	enabled_default = excluded.enabled_default,
	updated_at = excluded.updated_at
`,
		rec.ID, o.AppID, o.TenantID, o.UserID, rec.Name, rec.Transport, rec.URL, rec.TemplateID,
		string(headersRaw), string(refsRaw), boolToInt(rec.EnabledDefault),
		formatTS(rec.CreatedAt), formatTS(rec.UpdatedAt),
	)
	if err != nil {
		return err
	}
	if err := s.db.QueryRow(`SELECT id FROM sdk_user_mcps WHERE app_id = ? AND tenant_id = ? AND user_id = ? AND name = ?`,
		o.AppID, o.TenantID, o.UserID, rec.Name).Scan(&rec.ID); err != nil {
		return err
	}
	rec.HeaderKeys = mapKeysSorted(rec.Headers)
	return nil
}

func mapKeysSorted(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// ListUserMCPs returns all persisted MCP servers belonging to owner.
func (s *StateStore) ListUserMCPs(owner Principal) ([]*UserMCPRecord, error) {
	if s == nil {
		return nil, nil
	}
	o := owner.Normalize()
	rows, err := s.db.Query(`
SELECT id, name, transport, url, template_id, headers_json, secret_refs_json, enabled_default, created_at, updated_at
FROM sdk_user_mcps
WHERE app_id = ? AND tenant_id = ? AND user_id = ?
ORDER BY updated_at DESC`, o.AppID, o.TenantID, o.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*UserMCPRecord, 0)
	for rows.Next() {
		var rec UserMCPRecord
		var en int
		var headersRaw, refsRaw, createdRaw, updatedRaw string
		if err := rows.Scan(&rec.ID, &rec.Name, &rec.Transport, &rec.URL, &rec.TemplateID, &headersRaw, &refsRaw, &en, &createdRaw, &updatedRaw); err != nil {
			return nil, err
		}
		rec.Owner = o
		if strings.TrimSpace(headersRaw) != "" {
			if err := json.Unmarshal([]byte(headersRaw), &rec.Headers); err != nil {
				return nil, fmt.Errorf("decode mcp %s headers: %w", rec.ID, err)
			}
		}
		if strings.TrimSpace(refsRaw) != "" {
			if err := json.Unmarshal([]byte(refsRaw), &rec.HeaderSecretRefs); err != nil {
				return nil, fmt.Errorf("decode mcp %s secret_refs: %w", rec.ID, err)
			}
		}
		rec.HeaderKeys = mapKeysSorted(rec.Headers)
		rec.EnabledDefault = en != 0
		rec.CreatedAt = parseTS(createdRaw)
		rec.UpdatedAt = parseTS(updatedRaw)
		out = append(out, &rec)
	}
	return out, rows.Err()
}

// GetUserMCP fetches a single MCP server owned by owner.
func (s *StateStore) GetUserMCP(owner Principal, id string) (*UserMCPRecord, error) {
	if s == nil {
		return nil, ErrMCPNotFound
	}
	o := owner.Normalize()
	var rec UserMCPRecord
	var en int
	var headersRaw, refsRaw, createdRaw, updatedRaw string
	err := s.db.QueryRow(`
SELECT id, name, transport, url, template_id, headers_json, secret_refs_json, enabled_default, created_at, updated_at
FROM sdk_user_mcps
WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ?`, id, o.AppID, o.TenantID, o.UserID).Scan(
		&rec.ID, &rec.Name, &rec.Transport, &rec.URL, &rec.TemplateID, &headersRaw, &refsRaw, &en, &createdRaw, &updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMCPNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.Owner = o
	if strings.TrimSpace(headersRaw) != "" {
		if err := json.Unmarshal([]byte(headersRaw), &rec.Headers); err != nil {
			return nil, fmt.Errorf("decode mcp %s headers: %w", rec.ID, err)
		}
	}
	if strings.TrimSpace(refsRaw) != "" {
		if err := json.Unmarshal([]byte(refsRaw), &rec.HeaderSecretRefs); err != nil {
			return nil, fmt.Errorf("decode mcp %s secret_refs: %w", rec.ID, err)
		}
	}
	rec.HeaderKeys = mapKeysSorted(rec.Headers)
	rec.EnabledDefault = en != 0
	rec.CreatedAt = parseTS(createdRaw)
	rec.UpdatedAt = parseTS(updatedRaw)
	return &rec, nil
}

// SetUserMCPEnabled toggles enabled_default on a user's MCP.
func (s *StateStore) SetUserMCPEnabled(owner Principal, id string, enabled bool) (*UserMCPRecord, error) {
	if s == nil {
		return nil, ErrMCPNotFound
	}
	o := owner.Normalize()
	res, err := s.db.Exec(`UPDATE sdk_user_mcps SET enabled_default = ?, updated_at = ? WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ?`,
		boolToInt(enabled), formatTS(time.Now().UTC()), id, o.AppID, o.TenantID, o.UserID)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrMCPNotFound
	}
	return s.GetUserMCP(owner, id)
}

// DeleteUserMCP deletes a user's MCP record.
func (s *StateStore) DeleteUserMCP(owner Principal, id string) error {
	if s == nil {
		return ErrMCPNotFound
	}
	o := owner.Normalize()
	res, err := s.db.Exec(`DELETE FROM sdk_user_mcps WHERE id = ? AND app_id = ? AND tenant_id = ? AND user_id = ?`,
		id, o.AppID, o.TenantID, o.UserID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrMCPNotFound
	}
	return nil
}
