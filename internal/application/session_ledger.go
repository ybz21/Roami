package application

import (
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/metadb"
)

type SessionLedgerRow struct {
	Parent    string
	CreatedBy string
	Home      string
	RepoRoot  string
	ProjectID string
	AgentKind string
	AgentUUID string
	Backend   string
}

type SessionLedger interface {
	PersistSessionProject(session, projectID string)
	RecordSessionProject(session, projectID string)
	LoadSessionLedger(names []string) map[string]SessionLedgerRow
}

type metaSessionLedger struct {
	meta *metadb.DB
}

func NewSessionLedger(meta *metadb.DB) SessionLedger {
	if meta == nil {
		return nil
	}
	return metaSessionLedger{meta: meta}
}

// PersistSessionProject backfills project_id onto an existing session row without creating stub rows on read paths.
func (l metaSessionLedger) PersistSessionProject(session, projectID string) {
	if session == "" || projectID == "" || l.meta == nil || !l.meta.OK() {
		return
	}
	_, _ = l.meta.Exec(`UPDATE sessions SET project_id=? WHERE id=? AND IFNULL(project_id,'')<>?`,
		projectID, session, projectID)
}

// RecordSessionProject persists project_id on explicit session creation, creating the row if needed.
func (l metaSessionLedger) RecordSessionProject(session, projectID string) {
	if session == "" || projectID == "" || l.meta == nil || !l.meta.OK() {
		return
	}
	_, _ = l.meta.Exec(`INSERT INTO sessions(id,created_by,created_at,project_id)
		VALUES(?,'adopt',?,?)
		ON CONFLICT(id) DO UPDATE SET project_id=excluded.project_id
		WHERE IFNULL(sessions.project_id,'')<>excluded.project_id`,
		session, time.Now().Format(time.RFC3339), projectID)
}

func (l metaSessionLedger) LoadSessionLedger(names []string) map[string]SessionLedgerRow {
	if len(names) == 0 || l.meta == nil || !l.meta.OK() {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(names)), ",")
	args := make([]any, len(names))
	for i, n := range names {
		args[i] = n
	}
	rows, err := l.meta.Query(`SELECT id, IFNULL(parent_id,''), IFNULL(created_by,''),
		COALESCE(NULLIF(home_dir,''), initial_cwd, ''), IFNULL(repo_root,''), IFNULL(project_id,''),
		IFNULL(agent_kind,''), IFNULL(agent_session_uuid,''), IFNULL(NULLIF(backend,''),'native')
		FROM sessions WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := make(map[string]SessionLedgerRow, len(names))
	for rows.Next() {
		var id string
		var r SessionLedgerRow
		if rows.Scan(&id, &r.Parent, &r.CreatedBy, &r.Home, &r.RepoRoot, &r.ProjectID, &r.AgentKind, &r.AgentUUID, &r.Backend) == nil && id != "" {
			out[id] = r
		}
	}
	return out
}
