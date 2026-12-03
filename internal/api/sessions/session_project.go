package sessions

import (
	"encoding/json"
	"strings"
	"time"
)

type sessionLedgerRow struct {
	Parent    string
	CreatedBy string
	Home      string
	RepoRoot  string
	ProjectID string
}

func (a *Handler) resolveSessionProjectID(explicitID, dir, repoRoot string) string {
	if a.Projects == nil {
		return ""
	}
	if id := strings.TrimSpace(explicitID); id != "" {
		if entry, ok := a.Projects.Entry(id); ok {
			return entry.ID
		}
	}
	if id, ok := a.Projects.MatchDir(dir, repoRoot); ok {
		return id
	}
	return ""
}

// persistSessionProject backfills project_id onto an existing session ledger row without creating stub rows on read paths.
func (a *Handler) PersistSessionProject(session, projectID string) {
	if session == "" || projectID == "" || a.Meta == nil || !a.Meta.OK() {
		return
	}
	_, _ = a.Meta.Exec(`UPDATE sessions SET project_id=? WHERE id=? AND IFNULL(project_id,'')<>?`,
		projectID, session, projectID)
}

// recordSessionProject persists project_id on explicit session creation, creating the row if needed.
func (a *Handler) recordSessionProject(session, projectID string) {
	if session == "" || projectID == "" || a.Meta == nil || !a.Meta.OK() {
		return
	}
	_, _ = a.Meta.Exec(`INSERT INTO sessions(id,created_by,created_at,project_id)
		VALUES(?,'adopt',?,?)
		ON CONFLICT(id) DO UPDATE SET project_id=excluded.project_id
		WHERE IFNULL(sessions.project_id,'')<>excluded.project_id`,
		session, time.Now().Format(time.RFC3339), projectID)
}

func (a *Handler) loadSessionLedger(names []string) map[string]sessionLedgerRow {
	if len(names) == 0 || a.Meta == nil || !a.Meta.OK() {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(names)), ",")
	args := make([]any, len(names))
	for i, n := range names {
		args[i] = n
	}
	rows, err := a.Meta.Query(`SELECT id, IFNULL(parent_id,''), IFNULL(created_by,''),
		COALESCE(NULLIF(home_dir,''), initial_cwd, ''), IFNULL(repo_root,''), IFNULL(project_id,'')
		FROM sessions WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := make(map[string]sessionLedgerRow, len(names))
	for rows.Next() {
		var id string
		var r sessionLedgerRow
		if rows.Scan(&id, &r.Parent, &r.CreatedBy, &r.Home, &r.RepoRoot, &r.ProjectID) == nil && id != "" {
			out[id] = r
		}
	}
	return out
}

// enrichSessionLedgerJSON attaches persisted lineage (parent/created_by) and canonical
// project_id across merged tmux, dormant, and native session rows without running git.
func (a *Handler) enrichSessionLedgerJSON(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return raw
	}
	present := make(map[string]bool, len(items))
	var names []string
	var collect func([]map[string]any)
	collect = func(list []map[string]any) {
		for _, item := range list {
			if name, _ := item["name"].(string); name != "" && !present[name] {
				present[name] = true
				names = append(names, name)
			}
			if rawChildren, ok := item["children"].([]any); ok && len(rawChildren) > 0 {
				children := make([]map[string]any, 0, len(rawChildren))
				for _, ch := range rawChildren {
					if m, ok := ch.(map[string]any); ok {
						children = append(children, m)
					}
				}
				collect(children)
			}
		}
	}
	collect(items)
	ledger := a.loadSessionLedger(names)

	changed := false
	var walk func([]map[string]any)
	walk = func(list []map[string]any) {
		for _, item := range list {
			name, _ := item["name"].(string)
			row := ledger[name]
			if curParent, _ := item["parent"].(string); curParent == "" && row.Parent != "" && row.Parent != name && present[row.Parent] {
				item["parent"] = row.Parent
				changed = true
			}
			if curBy, _ := item["created_by"].(string); curBy == "" && row.CreatedBy != "" {
				item["created_by"] = row.CreatedBy
				changed = true
			}
			dir, _ := item["dir"].(string)
			if dir == "" && row.Home != "" {
				dir = row.Home
				item["dir"] = dir
				changed = true
			}
			if dir == "" && name != "" && a.WT != nil {
				if home := a.WT.SessionHome(name); home != "" {
					dir = home
					item["dir"] = home
					changed = true
				}
			}
			repo, _ := item["repo"].(string)
			if repo == "" && row.RepoRoot != "" {
				repo = row.RepoRoot
				item["repo"] = repo
				changed = true
			}
			if a.Projects != nil {
				curID, _ := item["project_id"].(string)
				candidate := curID
				if candidate == "" {
					candidate = row.ProjectID
				}
				resolved := a.resolveSessionProjectID(candidate, dir, repo)
				if resolved != curID {
					if resolved != "" {
						item["project_id"] = resolved
					} else {
						delete(item, "project_id")
					}
					changed = true
				}
			}
			if rawChildren, ok := item["children"].([]any); ok && len(rawChildren) > 0 {
				children := make([]map[string]any, 0, len(rawChildren))
				for _, ch := range rawChildren {
					if m, ok := ch.(map[string]any); ok {
						children = append(children, m)
					}
				}
				walk(children)
			}
		}
	}
	walk(items)
	if !changed {
		return raw
	}
	out, err := json.Marshal(items)
	if err != nil {
		return raw
	}
	return out
}
