package sessions

import (
	"encoding/json"
	"strings"

	"github.com/ybz21/Roami/internal/application"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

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

// PersistSessionProject backfills project_id onto an existing session ledger row without creating stub rows on read paths.
func (a *Handler) PersistSessionProject(session, projectID string) {
	if a.Ledger == nil {
		return
	}
	a.Ledger.PersistSessionProject(session, projectID)
}

// recordSessionProject persists project_id on explicit session creation, creating the row if needed.
func (a *Handler) recordSessionProject(session, projectID string) {
	if a.Ledger == nil {
		return
	}
	a.Ledger.RecordSessionProject(session, projectID)
}

func (a *Handler) loadSessionLedger(names []string) map[string]application.SessionLedgerRow {
	if a.Ledger == nil {
		return nil
	}
	return a.Ledger.LoadSessionLedger(names)
}

// enrichSessionLedgerJSON attaches persisted lineage (parent/created_by) and canonical
// project_id across dormant and native session rows without running git.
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
			if curAgent, _ := item["agent"].(string); curAgent == "" && row.AgentKind != "" {
				item["agent"] = row.AgentKind
				changed = true
			}
			if row.Backend == string(sessionbackend.BackendAgentAPI) {
				if curBackend, _ := item["backend"].(string); curBackend != row.Backend {
					item["backend"] = row.Backend
					changed = true
				}
				if curNative, _ := item["nativeSessionId"].(string); curNative == "" && row.AgentUUID != "" {
					item["nativeSessionId"] = row.AgentUUID
					changed = true
				}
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
