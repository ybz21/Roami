package opencode

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/output"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
	_ "modernc.org/sqlite"
)

const (
	maxOpenCodeDBBytes   = 2 << 30
	maxOpenCodeRows      = 50_000
	openCodeQueryTimeout = 5 * time.Second
)

// OpenCode v2 generates prefixed alphanumeric session IDs (e.g. ses_e5a376a2cffeCG8oWNy2SX8DdI).
var conversationIDPattern = regexp.MustCompile(`^ses_[A-Za-z0-9_-]{1,124}$`)

// ValidConversationID enforces OpenCode's ses_... identifier format against traversal and injection.
func ValidConversationID(id string) bool {
	return conversationIDPattern.MatchString(id)
}

// Variables allow unit tests to verify row and cumulative evidence byte caps without allocating gigabytes.
var (
	maxOpenCodeRowBytes      int64 = 4 << 20
	maxOpenCodeEvidenceBytes int64 = 64 << 20
)

type dbSessionRow struct {
	ID          string
	Directory   string
	ParentID    sql.NullString
	TimeCreated int64
	TimeUpdated int64
	TimeIdle    int64
	IdleOutcome string
	TimeBusy    int64
}

type dbUserMessage struct {
	Text string `json:"text"`
	Time struct {
		Created int64 `json:"created"`
	} `json:"time"`
}

type dbAssistantMessage struct {
	Finish string          `json:"finish"`
	Error  json.RawMessage `json:"error"`
	Time   struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	Content []struct {
		Type  string `json:"type"`
		ID    string `json:"id"`
		Text  string `json:"text"`
		State struct {
			Status string `json:"status"`
		} `json:"state"`
		Time struct {
			Completed int64 `json:"completed"`
		} `json:"time"`
	} `json:"content"`
}

type dbIdleMessage struct {
	Outcome string `json:"outcome"`
	Time    struct {
		Created int64 `json:"created"`
	} `json:"time"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

type idleRecord struct {
	Outcome      string
	FinishedMS   int64
	ErrorMessage string
}

// ObservedOutcome verifies a stopped, prompt-bound OpenCode turn from its local SQLite store.
func ObservedOutcome(binding execrecord.SessionBinding, turn, promptHash string, cancelled bool) (*execrecord.Result, string) {
	result, evidence, _ := observedTerminal(binding, turn, promptHash, cancelled, false)
	return result, evidence
}

func observedTerminal(binding execrecord.SessionBinding, turn, promptHash string, cancelled, reconcileInput bool) (*execrecord.Result, string, map[string]int64) {
	if !ValidConversationID(binding.ProviderID) || turn == "" || promptHash == "" {
		return nil, "", nil
	}
	dbPath, info := ownedDBPath(binding)
	if info == nil {
		return nil, "", nil
	}
	db, err := openReadOnlyDB(dbPath)
	if err != nil {
		return nil, "", nil
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), openCodeQueryTimeout)
	defer cancel()

	sess, ok := loadVerifiedSession(ctx, db, binding)
	if !ok {
		return nil, "", nil
	}
	if !sessionMessageBudgetAllowed(ctx, db, binding.ProviderID) {
		return nil, "", nil
	}

	rows, err := db.QueryContext(
		ctx,
		`SELECT id, type, seq, time_created, time_updated, data FROM session_message WHERE session_id = ? ORDER BY seq ASC LIMIT ?`,
		binding.ProviderID, maxOpenCodeRows+1,
	)
	if err != nil {
		return nil, "", nil
	}
	defer rows.Close()

	hash := sha256.New()
	writeHashFields(hash, sess.ID, sess.Directory, strconv.FormatInt(sess.TimeCreated, 10), strconv.FormatInt(sess.TimeUpdated, 10), strconv.FormatInt(sess.TimeIdle, 10), sess.IdleOutcome, strconv.FormatInt(sess.TimeBusy, 10))

	matched := false
	followups := 0
	assistantAnswer := ""
	assistantCompleted := false
	assistantFailed := false
	runningTools := map[string]bool{}
	completedTools := map[string]int64{}
	var idle *idleRecord
	var maxSeq int64
	rowCount := 0
	var scannedBytes int64

	for rows.Next() {
		rowCount++
		if rowCount > maxOpenCodeRows {
			return nil, "", nil
		}
		var id, kind, data string
		var seq, created, updated int64
		if rows.Scan(&id, &kind, &seq, &created, &updated, &data) != nil {
			return nil, "", nil
		}
		rowBytes := int64(len(data))
		if rowBytes > maxOpenCodeRowBytes {
			return nil, "", nil
		}
		scannedBytes += rowBytes
		if scannedBytes > maxOpenCodeEvidenceBytes {
			return nil, "", nil
		}
		if seq > maxSeq {
			maxSeq = seq
		}
		writeHashFields(hash, id, kind, strconv.FormatInt(seq, 10), strconv.FormatInt(created, 10), strconv.FormatInt(updated, 10), data)

		switch kind {
		case "user":
			var msg dbUserMessage
			if json.Unmarshal([]byte(data), &msg) != nil {
				return nil, "", nil
			}
			if !matched {
				if id != turn {
					continue
				}
				if execrecord.Hash(msg.Text) != promptHash {
					return nil, "", nil
				}
				matched = true
				assistantAnswer, assistantCompleted, assistantFailed = "", false, false
				runningTools, completedTools = map[string]bool{}, map[string]int64{}
				idle = nil
			} else {
				if !reconcileInput {
					return nil, "", nil
				}
				followups++
				assistantAnswer, assistantCompleted, assistantFailed = "", false, false
				idle = nil
			}
		case "assistant":
			if !matched {
				continue
			}
			var msg dbAssistantMessage
			if json.Unmarshal([]byte(data), &msg) != nil {
				return nil, "", nil
			}
			idle = nil
			if len(msg.Error) != 0 && string(msg.Error) != "null" {
				assistantFailed = true
			}
			var text strings.Builder
			for _, part := range msg.Content {
				switch part.Type {
				case "tool":
					if part.ID == "" {
						return nil, "", nil
					}
					if part.State.Status == "completed" || part.State.Status == "error" {
						delete(runningTools, part.ID)
						doneMS := part.Time.Completed
						if doneMS <= 0 {
							doneMS = msg.Time.Completed
						}
						if doneMS <= 0 {
							doneMS = updated
						}
						completedTools[part.ID] = doneMS
					} else {
						runningTools[part.ID] = true
					}
				case "text":
					if part.Text != "" {
						text.WriteString(part.Text)
						text.WriteByte('\n')
					}
				}
			}
			assistantAnswer = strings.TrimSpace(text.String())
			doneTS := msg.Time.Completed
			if doneTS <= 0 {
				doneTS = updated
			}
			assistantCompleted = doneTS > 0 && (msg.Finish == "stop" || msg.Finish == "end_turn")
		case "idle":
			if !matched {
				continue
			}
			var msg dbIdleMessage
			if json.Unmarshal([]byte(data), &msg) != nil {
				return nil, "", nil
			}
			finished := msg.Time.Created
			if finished <= 0 {
				finished = created
			}
			if finished <= 0 {
				return nil, "", nil
			}
			errMsg := strings.TrimSpace(msg.Error.Message)
			if errMsg == "" {
				errMsg = strings.TrimSpace(msg.Error.Type)
			}
			idle = &idleRecord{Outcome: msg.Outcome, FinishedMS: finished, ErrorMessage: errMsg}
		}
	}
	if rows.Err() != nil || !matched || idle == nil || len(runningTools) != 0 {
		return nil, "", nil
	}
	if sess.TimeIdle < idle.FinishedMS || sess.IdleOutcome != idle.Outcome {
		return nil, "", nil
	}
	if !sessionSnapshotStable(ctx, db, dbPath, info, sess, maxSeq) {
		return nil, "", nil
	}

	evidence := hex.EncodeToString(hash.Sum(nil))
	if reconcileInput {
		if followups == 0 {
			return nil, "", nil
		}
		if idle.Outcome != "succeeded" && idle.Outcome != "failed" && idle.Outcome != "interrupted" {
			return nil, "", nil
		}
		// A changed input settles as a failed execution, never the original task's success.
		return &execrecord.Result{
			State:      "failed",
			Summary:    "SESSION_SCOPE_CHANGED_STOPPED",
			FinishedMS: idle.FinishedMS,
		}, evidence, completedTools
	}

	switch idle.Outcome {
	case "succeeded":
		if assistantFailed || !assistantCompleted || assistantAnswer == "" {
			return nil, "", nil
		}
		return &execrecord.Result{
			State:      "succeeded",
			Summary:    output.Truncate(assistantAnswer, 32000),
			FinishedMS: idle.FinishedMS,
		}, evidence, completedTools
	case "interrupted":
		if !cancelled {
			return nil, "", nil
		}
		return &execrecord.Result{
			State:      "cancelled",
			Summary:    "Session task stopped after cancellation request",
			FinishedMS: idle.FinishedMS,
		}, evidence, completedTools
	case "failed":
		summary := idle.ErrorMessage
		if summary == "" {
			summary = "OPENCODE_EXECUTION_FAILED"
		}
		return &execrecord.Result{
			State:      "failed",
			Summary:    output.Truncate(summary, 32000),
			FinishedMS: idle.FinishedMS,
		}, evidence, completedTools
	default:
		return nil, "", nil
	}
}

// Reject sessions whose row count, largest payload, or cumulative payload exceeds bounded memory budgets.
func sessionMessageBudgetAllowed(ctx context.Context, db *sql.DB, sessionID string) bool {
	var count, maxRow, totalBytes int64
	err := db.QueryRowContext(
		ctx,
		`SELECT COUNT(*), COALESCE(MAX(LENGTH(CAST(data AS BLOB))), 0), COALESCE(SUM(LENGTH(CAST(data AS BLOB))), 0) FROM session_message WHERE session_id = ?`,
		sessionID,
	).Scan(&count, &maxRow, &totalBytes)
	return err == nil && count <= maxOpenCodeRows && maxRow <= maxOpenCodeRowBytes && totalBytes <= maxOpenCodeEvidenceBytes
}

func loadVerifiedSession(ctx context.Context, db *sql.DB, binding execrecord.SessionBinding) (dbSessionRow, bool) {
	var row dbSessionRow
	err := db.QueryRowContext(
		ctx,
		`SELECT id, directory, parent_id, time_created, time_updated, COALESCE(time_idle, 0), COALESCE(idle_outcome, ''), COALESCE(time_busy, 0) FROM session_v2 WHERE id = ?`,
		binding.ProviderID,
	).Scan(&row.ID, &row.Directory, &row.ParentID, &row.TimeCreated, &row.TimeUpdated, &row.TimeIdle, &row.IdleOutcome, &row.TimeBusy)
	if err != nil || row.ID != binding.ProviderID {
		return dbSessionRow{}, false
	}
	if row.ParentID.Valid && strings.TrimSpace(row.ParentID.String) != "" {
		return dbSessionRow{}, false
	}
	canonical, err := execrecord.CanonicalDirectory(row.Directory)
	if err != nil || canonical != binding.Directory {
		return dbSessionRow{}, false
	}
	if row.TimeIdle <= 0 || row.TimeBusy > row.TimeIdle {
		return dbSessionRow{}, false
	}
	return row, true
}

func sessionSnapshotStable(ctx context.Context, db *sql.DB, dbPath string, info os.FileInfo, before dbSessionRow, maxSeq int64) bool {
	current, err := os.Lstat(dbPath)
	if err != nil || !os.SameFile(info, current) || !current.Mode().IsRegular() || current.Mode().Perm()&0002 != 0 || !fsguard.OwnedByCurrentUser(current) {
		return false
	}
	var updated, idle, busy, latestSeq int64
	var outcome string
	err = db.QueryRowContext(
		ctx,
		`SELECT time_updated, COALESCE(time_idle, 0), COALESCE(idle_outcome, ''), COALESCE(time_busy, 0), COALESCE((SELECT MAX(seq) FROM session_message WHERE session_id = ?), 0) FROM session_v2 WHERE id = ?`,
		before.ID, before.ID,
	).Scan(&updated, &idle, &outcome, &busy, &latestSeq)
	return err == nil && updated == before.TimeUpdated && idle == before.TimeIdle && outcome == before.IdleOutcome && busy == before.TimeBusy && latestSeq == maxSeq
}

func ownedDBPath(binding execrecord.SessionBinding) (string, os.FileInfo) {
	if !ValidConversationID(binding.ProviderID) {
		return "", nil
	}
	home := binding.ProviderHome
	if home == "" {
		home = strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil || userHome == "" {
			return "", nil
		}
		home = filepath.Join(userHome, ".local", "share")
	}
	if !filepath.IsAbs(home) {
		return "", nil
	}
	root, err := filepath.EvalSymlinks(filepath.Join(home, "opencode"))
	if err != nil {
		return "", nil
	}
	path := filepath.Join(root, "opencode.db")
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return "", nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0002 != 0 || info.Size() <= 0 || info.Size() > maxOpenCodeDBBytes {
		return "", nil
	}
	if !fsguard.OwnedByCurrentUser(info) {
		return "", nil
	}
	// Reject a spoofed or symlinked WAL sidecar next to opencode.db.
	if walInfo, walErr := os.Lstat(path + "-wal"); walErr == nil {
		if !walInfo.Mode().IsRegular() || walInfo.Mode().Perm()&0002 != 0 || !fsguard.OwnedByCurrentUser(walInfo) {
			return "", nil
		}
	} else if !os.IsNotExist(walErr) {
		return "", nil
	}
	return path, info
}

func openReadOnlyDB(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(2000)&_pragma=query_only(ON)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("OPENCODE_DB_UNAVAILABLE")
	}
	return db, nil
}

func writeHashFields(h interface{ Write([]byte) (int, error) }, fields ...string) {
	for _, field := range fields {
		_, _ = h.Write([]byte(field))
		_, _ = h.Write([]byte{0})
	}
	_, _ = h.Write([]byte{'\n'})
}
