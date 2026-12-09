package conversations

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/mcode"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type activityTranscriptKey struct {
	session, identity, pane string
	proc                    AgentProcess
}

type activityTranscript struct {
	file      string
	unique    bool
	recheckAt time.Time
	info      os.FileInfo
	at        int64
	offset    int64
}

func UsesTranscriptActivity(kind string) bool {
	return kind == "codex" || kind == "claude" || kind == "pi" || kind == "mcode"
}

func (previous activityTranscripts) sample(panes []Pane, now time.Time, binding func(string, string) (string, bool)) activityTranscripts {
	next := make(activityTranscripts)
	codexByDir := make(map[string]map[int]bool)
	for _, pane := range panes {
		if p := pane.Agent; p.Kind == "codex" {
			if codexByDir[p.Dir] == nil {
				codexByDir[p.Dir] = make(map[int]bool)
			}
			codexByDir[p.Dir][p.Pid] = true
		}
	}
	for i := range panes {
		pane := &panes[i]
		if !UsesTranscriptActivity(pane.Agent.Kind) || pane.Agent.Kind == "mcode" {
			continue
		}
		key := activityTranscriptKey{pane.Session, pane.Identity, pane.ID, pane.Agent}
		record := previous[key]
		unique := len(codexByDir[pane.Agent.Dir]) == 1
		if unique != record.unique || !now.Before(record.recheckAt) {
			file := activityTranscriptFile(pane.Session, pane.Agent, unique, binding)
			if record.file != file {
				record = activityTranscript{file: file}
			}
			record.unique, record.recheckAt = unique, now.Add(time.Minute)
		}
		record.read(pane.Agent.Kind)
		pane.ConfirmedAt = record.at
		next[key] = record
	}
	return next
}

// ActivityTranscripts caches per-pane transcript message timestamps across event-loop ticks.
type ActivityTranscripts = activityTranscripts

// Sample refreshes confirmed transcript activity timestamps for Claude, Codex, and bound Antigravity panes.
func (previous ActivityTranscripts) Sample(
	panes []Pane,
	now time.Time,
	binding func(string, string) (string, bool),
	antigravityLockDir string,
	observe func(string) (sessionbackend.SessionState, bool),
) ActivityTranscripts {
	next := previous.sample(panes, now, binding)
	if observe == nil {
		return next
	}
	for i := range panes {
		pane := &panes[i]
		if pane.Agent.Kind == "mcode" && pane.Agent.Pid > 0 {
			key := activityTranscriptKey{pane.Session, pane.Identity, pane.ID, pane.Agent}
			entry := previous[key]
			if !now.Before(entry.recheckAt) {
				entry.recheckAt = now.Add(5 * time.Second)
				entry.at = 0
				if observed, ok := observe(pane.Session); ok && IsNativeIdentity(pane.Identity) &&
					observed.PID == pane.PID && NativeIdentity(observed.HostInstanceID, observed.SessionID) == pane.Identity {
					if binding, ok := mcodeConversation(observed, pane.Agent.Pid); ok {
						at := mcode.LastActivity(binding.Home, binding.Session.ID)
						if latest, alive := observe(pane.Session); alive && at > 0 && at <= now.UnixMilli() &&
							recheckMCodeConversation(binding, observed, latest, pane.Agent.Pid) {
							entry.at = at / 1000
						}
					}
				}
			}
			pane.ConfirmedAt = entry.at
			next[key] = entry
			continue
		}
		if pane.Agent.Kind != "antigravity" || pane.PID <= 0 || !IsNativeIdentity(pane.Identity) {
			continue
		}
		observed, hasObserved := observe(pane.Session)
		if !hasObserved ||
			observed.Status != sessionbackend.StatusAlive ||
			observed.HostInstanceID == "" ||
			observed.ActivePaneID == "" ||
			observed.PID != pane.PID ||
			NativeIdentity(observed.HostInstanceID, observed.SessionID) != pane.Identity {
			continue
		}
		conv, ok := ResolvePaneAntigravityConversation(antigravityLockDir, pane.PID, observed, true)
		if !ok || !agent.ValidAntigravityConversationID(conv.ID) {
			continue
		}
		if at := antigravityTranscriptActivity(conv, now); at > 0 {
			pane.ConfirmedAt = at
		}
	}
	return next
}

func antigravityTranscriptActivity(conv agentstartup.AntigravityConversation, now time.Time) int64 {
	tf, err := agentstartup.OpenAntigravityTranscript(conv)
	if err != nil {
		return 0
	}
	defer tf.Close()
	info, err := tf.Stat()
	if err != nil || info.Size() <= 0 {
		return 0
	}
	const pageLines = 64
	end := info.Size()
	for end > 0 {
		lines, _, _, err := readTailBefore(tf.File, pageLines, end)
		if err != nil || len(lines) == 0 {
			break
		}
		for i := len(lines) - 1; i >= 0; i-- {
			var step struct {
				Type    string `json:"type"`
				Created string `json:"created_at"`
			}
			if json.Unmarshal(lines[i].Text, &step) != nil {
				continue
			}
			if step.Type != "USER_INPUT" && step.Type != "PLANNER_RESPONSE" {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, step.Created)
			if err != nil || at.IsZero() || at.After(now) {
				continue
			}
			return at.Unix()
		}
		end = lines[0].At
	}
	return 0
}

type activityTranscripts map[activityTranscriptKey]activityTranscript

func (record *activityTranscript) read(kind string) {
	if record.file == "" {
		return
	}
	info, err := os.Stat(record.file)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	old := record.info
	sameFile := old != nil && os.SameFile(old, info)
	if sameFile && info.Size() == old.Size() && info.ModTime().Equal(old.ModTime()) {
		return
	}
	file, err := os.Open(record.file)
	if err != nil {
		return
	}
	defer file.Close()
	at, offset := record.at, record.offset
	if !sameFile || info.Size() <= old.Size() {
		at, offset = 0, 0
	}
	// Continue before the first complete row on each page, including on cold start.
	const pageLines = 128
	now := time.Now()
	end := info.Size()
	nextOffset := offset
	for end > offset {
		lines, _, _, err := readTailBefore(file, pageLines, end)
		if err != nil {
			return
		}
		if len(lines) == 0 {
			break
		}
		nextOffset = max(nextOffset, lastComplete(lines, offset))
		for _, line := range lines {
			if line.At >= offset {
				at = max(at, transcriptMessageTime(kind, string(line.Text), now))
			}
		}
		if offset == 0 && at > 0 {
			break
		}
		end = lines[0].At
	}
	record.info, record.at, record.offset = info, at, nextOffset
}

func transcriptMessageTime(kind, text string, now time.Time) int64 {
	var message *cMsg
	switch kind {
	case "codex":
		message = parseCodexLine(text)
	case "claude":
		message = parseLine(text)
	case "pi":
		message = parsePiActivityLine(text)
	}
	if message == nil || (message.Role != "user" && message.Role != "assistant") {
		return 0
	}
	at, err := time.Parse(time.RFC3339Nano, message.Ts)
	if err != nil || at.IsZero() || at.After(now) {
		return 0
	}
	for _, block := range message.Blocks {
		if block.Kind == "text" && strings.TrimSpace(block.Text) != "" || block.Kind == "image" {
			return at.Unix()
		}
	}
	return 0
}

func activityTranscriptFile(name string, p AgentProcess, uniqueCodexDir bool, binding func(string, string) (string, bool)) string {
	file, managed := binding(name, p.Kind)
	if file != "" {
		return file
	}
	return nativeActivityTranscriptFile(p, uniqueCodexDir && !managed)
}

func nativeActivityTranscriptFile(p AgentProcess, uniqueCodexDir bool) string {
	switch p.Kind {
	case "codex":
		id := codexResumeID(processArgv(p.Pid))
		if id != "" {
			if file := codexActivityFile(id, "", time.Time{}); file != "" {
				return file
			}
			return providerTranscriptFile(codexSessionsRoot(), "-"+id+".jsonl", false)
		}
		if uniqueCodexDir && p.Dir != "" {
			if started := processStart(p.Pid); !started.IsZero() {
				return codexActivityFile("", p.Dir, started)
			}
		}
		return ""
	case "pi":
		return piActivityTranscriptFile(p)
	default:
		return claudeTranscriptSource(p, "", nil)
	}
}

func codexActivityFile(id, dir string, started time.Time) string {
	db := openCodexState()
	if db == nil {
		return ""
	}
	defer db.Close()
	query := "SELECT rollout_path FROM threads WHERE id=?"
	args := []any{id}
	if id == "" {
		query = "SELECT rollout_path FROM threads WHERE cwd=? AND archived=0 AND updated_at_ms>=? LIMIT 2"
		args = []any{dir, started.UnixMilli()}
	}
	return uniqueCodexActivityFile(db, codexSessionsRoot(), query, args...)
}

func uniqueCodexActivityFile(db *sql.DB, root, query string, args ...any) string {
	rows, err := db.Query(query, args...)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var path string
	if !rows.Next() || rows.Scan(&path) != nil || rows.Next() || rows.Err() != nil || !transcriptFileWithin(root, path) {
		return ""
	}
	return path
}
