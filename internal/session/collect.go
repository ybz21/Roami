package session

import (
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/session/store"
)

// Collect projects the dormant ledger for callers that merge host observations separately.
func Collect(meta *sessmeta.Store, exclude map[string]bool) []sessionInfo {
	return attachLineage(appendDormant([]sessionInfo{}, meta, exclude), meta)
}

// appendDormant 把「机器重启带走、但点开就能回来」的会话并进列表。
//
// 台账提供历史记录，终端宿主提供活会话。
// 少了这一步，前端 App.tsx 的 dropDeadTokens 会按这份 id 表把上次开着的终端标签
// 全部丢掉——用户连点击的机会都没有，更谈不上懒恢复。
func appendDormant(sessions []sessionInfo, meta *sessmeta.Store, exclude map[string]bool) []sessionInfo {
	if meta == nil {
		return sessions
	}
	live := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		live[s.Name] = true
	}
	for _, r := range meta.Dormant() {
		if live[r.Session] || exclude[r.Session] {
			continue
		}
		sessions = append(sessions, sessionInfo{
			Name:           r.Session,
			Label:          r.DisplayLabel(),
			ID:             r.Session,
			Backend:        r.Backend,
			HostInstanceID: r.HostInstanceID,
			Created:        r.CreatedAt,
			LastActivity:   r.DiedAt,
			State:          "dormant",
			Agent:          r.AgentKind,
			// 能不能接回对话，由那一型自己说了算——别在这里硬判 kind。
			Resumable: agent.ResumeCommandFor(r.AgentKind, r.AgentUUID) != "",
			Dir:       r.RecoveryPath,
			Repo:      r.RepoRoot,
			ProjectID: r.ProjectID,
			CreatedBy: r.CreatedBy,
			Parent:    r.Parent,
		})
	}
	return sessions
}

// Keep parent links inside the current roster.
func attachLineage(sessions []sessionInfo, meta *sessmeta.Store) []sessionInfo {
	if meta == nil {
		return sessions
	}
	rows := meta.Lineage()
	present := make(map[string]bool, len(sessions))
	for _, session := range sessions {
		present[session.Name] = true
	}
	for i := range sessions {
		session := &sessions[i]
		if row, ok := rows[session.Name]; ok {
			session.Parent = row.Parent
			session.CreatedBy = row.CreatedBy
			if session.ProjectID == "" {
				session.ProjectID = row.ProjectID
			}
			if session.Dir == "" {
				session.Dir = row.Dir()
			}
			if session.Repo == "" {
				session.Repo = row.RepoRoot
			}
		}
		if session.Parent == session.Name || !present[session.Parent] {
			session.Parent = ""
		}
	}
	return sessions
}
