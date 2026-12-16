package session

import (
	"slices"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/store"
)

// NativeRoster projects host state and stored lineage into the public session list.
func NativeRoster(rows []sessionbackend.SessionSummary, meta *sessmeta.Store, liveOnly, hostRows bool) []Session {
	sessions := make([]Session, 0, len(rows))
	for _, row := range rows {
		label := row.Label
		if label == "" {
			label = row.ID
		}
		state := string(row.Status)
		if row.Status == sessionbackend.StatusAlive {
			state = "live"
		}
		sessions = append(sessions, Session{
			Name: row.ID, ID: row.ID, Label: label, Backend: string(row.Backend), HostInstanceID: row.HostInstanceID,
			Windows: row.Windows, Attached: row.Attached, Dir: row.Dir, State: state, Agent: row.AgentKind,
			Created: strconv.FormatInt(row.CreatedAt.Unix(), 10), LastActivity: strconv.FormatInt(row.LastActivityAt.Unix(), 10),
		})
	}
	if !hostRows {
		if !liveOnly {
			sessions = appendDormant(sessions, meta, nil)
		}
		sessions = slices.DeleteFunc(sessions, func(row Session) bool {
			return strings.HasPrefix(row.Name, "_ttmux-")
		})
	}
	if liveOnly {
		return sessions
	}
	return attachLineage(sessions, meta)
}
