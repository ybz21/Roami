package sessions

import (
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/api/conversations"
)

type paneActivity struct {
	screen        [sha256.Size]byte
	observedAt    int64
	width, height int
}

type sessionActivity struct {
	identity  string
	at        int64
	confirmed bool
	panes     map[string]paneActivity
}

func (s sessionActivity) observe(row RosterItem, panes []conversations.Pane, now int64, capture func(string) (string, bool)) sessionActivity {
	identity := row.identity()
	if identity != s.identity {
		s = sessionActivity{identity: identity, at: row.activityBaseline()}
	}
	if identity == "" || row.Dormant() || len(panes) == 0 {
		return s
	}

	next := make(map[string]paneActivity, len(panes))
	for _, pane := range panes {
		if conversations.UsesTranscriptActivity(pane.Agent.Kind) || (pane.Agent.Kind == "antigravity" && pane.ConfirmedAt > 0) {
			s.confirm(pane.ConfirmedAt)
			continue
		}
		old, seen := s.panes[pane.ID]
		if seen {
			next[pane.ID] = old
			// tmux reports whole seconds. Recheck writes in the same second as the last capture.
			if pane.Activity < old.observedAt {
				continue
			}
		}
		text, ok := capture(pane.ID)
		if !ok {
			continue
		}
		// tmux advances window_activity on focus and on any PTY bytes, even an identical redraw.
		hash := paneActivityHash(text, pane.Agent.Kind != "")
		next[pane.ID] = paneActivity{screen: hash, observedAt: now, width: pane.Width, height: pane.Height}
		if seen && old.width == pane.Width && old.height == pane.Height && hash != old.screen {
			s.confirm(pane.Activity)
		}
	}
	s.panes = next
	return s
}

func (s *sessionActivity) confirm(at int64) {
	if at > 0 && (!s.confirmed || at > s.at) {
		s.at, s.confirmed = at, true
	}
}

func paneActivityHash(text string, agent bool) [sha256.Size]byte {
	if agent {
		lines := strings.Split(text, "\n")
		content := lines[:0]
		for _, line := range lines {
			clean := waitClean(line)
			if chromeLine.MatchString(clean) || openCodeProgress.MatchString(clean) {
				continue
			}
			content = append(content, line)
		}
		text = strings.Join(content, "\n")
	}
	return sha256.Sum256([]byte(strings.Join(strings.Fields(text), " ")))
}

func (l *LiveState) SessionActivity(row RosterItem) int64 {
	if at, ok := l.observedActivity(row); ok {
		return at
	}
	if row.TmuxID != "" {
		return row.activityBaseline()
	}
	return ParseRosterInt(row.LastActivity)
}

func (l *LiveState) observedActivity(row RosterItem) (int64, bool) {
	if identity := row.identity(); identity != "" && !row.Dormant() {
		if snap, ok := l.get(row.Name); ok && snap.Activity.identity == identity && snap.Activity.at > 0 {
			return snap.Activity.at, true
		}
	}
	return 0, false
}

// Keep the CLI response fields and their types for both the flat list and the tree.
func (l *LiveState) projectSessionActivity(body []byte) []byte {
	var rows []json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		return body
	}
	var visit func(json.RawMessage) json.RawMessage
	visit = func(raw json.RawMessage) json.RawMessage {
		var row struct {
			RosterItem
			Children []json.RawMessage `json:"children"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return raw
		}
		at := l.SessionActivity(row.RosterItem)
		changed := len(row.LastActivity) > 0 && at != ParseRosterInt(row.LastActivity)
		if !changed && len(row.Children) == 0 {
			return raw
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return raw
		}
		if changed {
			value := strconv.FormatInt(at, 10)
			if len(row.LastActivity) > 0 && row.LastActivity[0] == '"' {
				value = strconv.Quote(value)
			}
			fields["last_activity"] = json.RawMessage(value)
		}
		if len(row.Children) > 0 {
			for i, child := range row.Children {
				row.Children[i] = visit(child)
			}
			children, _ := json.Marshal(row.Children)
			fields["children"] = children
		}
		result, err := json.Marshal(fields)
		if err != nil {
			return raw
		}
		return result
	}
	for i, row := range rows {
		rows[i] = visit(row)
	}
	result, err := json.Marshal(rows)
	if err != nil {
		return body
	}
	return result
}
