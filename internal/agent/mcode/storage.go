package mcode

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/fsguard"
	_ "modernc.org/sqlite"
)

const (
	databasePath = "v2/sqlite/runtime-state.sqlite"
	readTimeout  = 1500 * time.Millisecond
	maxStoreSize = 512 << 20
	maxMessage   = 512 << 10
	maxMsgID     = 160
	maxRole      = 32
	maxTurnID    = 70
	maxStatus    = 32
	maxHistory   = 160
	maxDirectory = 4096
	maxDisplay   = 4 << 20
)

func DefaultHome() string {
	if path := os.Getenv(DataDirEnv); filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return profileHome(os.Getenv("HOME"), os.Getenv("MINIMAX_PROFILE"))
}

var profileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var reservedProfile = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\..*)?$`)

func validProfile(profile string) bool {
	return profileName.MatchString(profile) && !strings.Contains(profile, "..") &&
		!strings.HasSuffix(profile, ".") && !reservedProfile.MatchString(profile)
}

func profileHome(home, profile string) string {
	if !filepath.IsAbs(home) {
		return ""
	}
	if profile == "" || profile == "default" {
		return filepath.Join(home, ".minimax")
	}
	if validProfile(profile) {
		return filepath.Join(home, ".minimax-"+profile)
	}
	return ""
}

func openPrivate(root *os.Root, name string) (*os.File, error) {
	file, err := fsguard.OpenRootReadNoFollow(root, name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !privateFile(info) {
		file.Close()
		return nil, os.ErrPermission
	}
	return file, nil
}

func ReadPrivateFile(home, name string, limit int64) ([]byte, error) {
	if filepath.Base(name) != name || limit < 1 {
		return nil, os.ErrInvalid
	}
	root, err := openHome(home)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := openPrivate(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(raw)) > limit {
		return nil, os.ErrInvalid
	}
	return raw, err
}

type Session struct {
	ID, Directory, Status, History string
	CreatedMS, UpdatedMS           int64
}

func Lookup(home, id string) (session Session, err error) {
	if !ValidConversationID(id) {
		return session, os.ErrInvalid
	}
	err = withDB(home, func(ctx context.Context, db *sql.DB) error {
		session, err = lookup(ctx, db, id)
		return err
	})
	return session, err
}

// FindLatestForDir finds the most recently updated non-archived conversation in home
// matching directory created at or after minCreatedMS.
func FindLatestForDir(home, directory string, minCreatedMS int64) (session Session, err error) {
	if !filepath.IsAbs(home) || !filepath.IsAbs(directory) {
		return session, os.ErrInvalid
	}
	err = withDB(home, func(ctx context.Context, db *sql.DB) error {
		var id string
		if qErr := db.QueryRowContext(ctx, `SELECT
			CASE WHEN typeof(session_id) = 'text' AND length(CAST(session_id AS BLOB)) <= 128 THEN session_id END
			FROM local_runtime_sessions
			WHERE workspace_dir = ? AND parent_session_id IS NULL AND archived = 0
			AND session_kind = 'conversation' AND created_at_ms >= ?
			ORDER BY updated_at_ms DESC LIMIT 1`, directory, minCreatedMS).Scan(&id); qErr != nil {
			return qErr
		}
		if !ValidConversationID(id) {
			return os.ErrInvalid
		}
		session, err = lookup(ctx, db, id)
		return err
	})
	return session, err
}

func lookup(ctx context.Context, db *sql.DB, id string) (session Session, err error) {
	session.ID = id
	err = db.QueryRowContext(ctx, `SELECT workspace_dir, status, history_relative_dir, created_at_ms, updated_at_ms
		FROM local_runtime_sessions WHERE session_id = ? AND parent_session_id IS NULL AND archived = 0
		AND session_kind = 'conversation'
		AND typeof(workspace_dir) = 'text' AND length(CAST(workspace_dir AS BLOB)) <= ?
		AND typeof(status) = 'text' AND length(CAST(status AS BLOB)) <= ?
		AND typeof(history_relative_dir) = 'text' AND length(CAST(history_relative_dir AS BLOB)) <= ?
		AND typeof(created_at_ms) = 'integer' AND typeof(updated_at_ms) = 'integer'`, id, maxDirectory, maxStatus, maxHistory).
		Scan(&session.Directory, &session.Status, &session.History, &session.CreatedMS, &session.UpdatedMS)
	if err == nil && (!filepath.IsAbs(session.Directory) || !boundedText(session.Directory, maxDirectory) ||
		!boundedText(session.Status, maxStatus) || !boundedText(session.History, maxHistory) ||
		session.CreatedMS <= 0 || session.UpdatedMS < session.CreatedMS || !validHistory(session)) {
		err = os.ErrInvalid
	}
	return session, err
}

func boundedText(text string, limit int) bool {
	return text != "" && len(text) <= limit && !strings.ContainsRune(text, 0)
}

var datedHistory = regexp.MustCompile(`^[0-9]{4}/[0-9]{2}/[0-9]{2}/[0-9]{2}-[0-9]{2}-[0-9]{2}-[0-9]{3}-session_[A-Za-z0-9_-]+$`)

func validHistory(session Session) bool {
	return datedHistory.MatchString(session.History) &&
		strings.HasSuffix(session.History, "-session_"+base64.RawURLEncoding.EncodeToString([]byte(session.ID)))
}

type DisplayMessage struct {
	Row, Time      int64
	ID, Role, Turn string
	Data           json.RawMessage
}

func Display(home, id string, offset, before int64, limit int) (messages []DisplayMessage, more bool, err error) {
	if !ValidConversationID(id) || offset < 0 || before < 0 || limit < 1 || limit > 500 {
		return nil, false, os.ErrInvalid
	}
	err = withDB(home, func(ctx context.Context, db *sql.DB) error {
		messages, more, err = displayRows(ctx, db, id, offset, before, limit)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return messages, more, nil
}

func displayRows(ctx context.Context, db *sql.DB, id string, offset, before int64, limit int) (messages []DisplayMessage, more bool, err error) {
	if !ValidConversationID(id) || offset < 0 || before < 0 || limit < 1 || limit > 500 {
		return nil, false, os.ErrInvalid
	}
	order := "ASC"
	if offset == 0 {
		order = "DESC"
	}
	rows, err := db.QueryContext(ctx, `SELECT
		CASE WHEN typeof(id) = 'integer' THEN id END,
		CASE WHEN typeof(msg_id) = 'text' AND length(CAST(msg_id AS BLOB)) <= ? THEN msg_id END,
		CASE WHEN role IS NULL THEN '' WHEN typeof(role) = 'text' AND length(CAST(role AS BLOB)) <= ? THEN role END,
		CASE WHEN turn_id IS NULL THEN '' WHEN typeof(turn_id) = 'text' AND length(CAST(turn_id AS BLOB)) <= ? THEN turn_id END,
		CASE WHEN typeof(created_at_ms) = 'integer' THEN created_at_ms END,
		CASE WHEN typeof(data_json) = 'text' AND length(CAST(data_json AS BLOB)) <= ? THEN data_json END
		FROM local_runtime_message_rows WHERE session_id = ? AND id >= ? AND (? = 0 OR id < ?)
		ORDER BY id `+order+" LIMIT ?", maxMsgID, maxRole, maxTurnID, maxMessage, id, offset, before, before, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var m DisplayMessage
		var raw string
		if err := rows.Scan(&m.Row, &m.ID, &m.Role, &m.Turn, &m.Time, &raw); err != nil {
			return nil, false, err
		}
		if !boundedText(m.ID, maxMsgID) || (m.Role != "" && !boundedText(m.Role, maxRole)) ||
			m.Turn != "" && !ValidTurnID(m.Turn) || m.Row <= 0 || m.Time <= 0 || len(raw) > maxMessage {
			return nil, false, os.ErrInvalid
		}
		total += len(raw) + len(m.ID) + len(m.Role) + len(m.Turn) + 16
		if len(messages) == limit || total > maxDisplay {
			more = true
			break
		}
		m.Data = json.RawMessage(raw)
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if offset == 0 {
		for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
			messages[i], messages[j] = messages[j], messages[i]
		}
	}
	return messages, more, nil
}

type Turn struct {
	Prompt, Answer, Reason, Ingress string
	FinishedMS                      int64
	FailureEvent                    string `json:",omitempty"`
}

func ObserveTurn(home, id, directory, turn string) (result Turn, err error) {
	if !ValidConversationID(id) || !ValidTurnID(turn) {
		return result, os.ErrInvalid
	}
	err = withStore(home, func(ctx context.Context, db *sql.DB, root *os.Root) error {
		session, err := lookup(ctx, db, id)
		if err != nil || session.Directory != directory || session.Status != "idle" && session.Status != "aborted" && session.Status != "error" {
			return fmt.Errorf("MCODE_SESSION_NOT_IDLE")
		}
		if err := db.QueryRowContext(ctx, `SELECT completed_at_ms, status FROM local_runtime_turn_ingress
			WHERE session_id = ? AND turn_id = ? AND status IN ('completed', 'aborted', 'failed')
			AND typeof(status) = 'text' AND length(CAST(status AS BLOB)) <= ? AND typeof(completed_at_ms) = 'integer'`, id, turn, maxStatus).
			Scan(&result.FinishedMS, &result.Ingress); err != nil || result.FinishedMS <= 0 || !boundedText(result.Ingress, maxStatus) {
			return fmt.Errorf("MCODE_TURN_NOT_COMPLETE")
		}
		var raw string
		if err := db.QueryRowContext(ctx, `SELECT data_json FROM local_runtime_message_rows WHERE session_id = ? AND turn_id = ?
			AND role = 'user' AND typeof(data_json) = 'text' AND length(CAST(data_json AS BLOB)) <= ?
			ORDER BY id LIMIT 1`, id, turn, maxMessage).Scan(&raw); err != nil || len(raw) > maxMessage {
			if err == nil {
				return os.ErrInvalid
			}
			return err
		}
		text, ok := extractUserPrompt(root, home, raw, turn)
		if !ok {
			return os.ErrInvalid
		}
		result.Prompt = text
		result.Answer, result.Reason, err = observedMessages(ctx, root, session, turn)
		if err == nil && result.Reason == "" && result.Ingress == "failed" && session.Status == "error" {
			result.FailureEvent, err = projectedFailure(ctx, db, id, turn, result.FinishedMS)
			if err == nil {
				result.Reason = "error"
			}
		}
		if err == nil && !(result.Ingress == "completed" && session.Status == "idle" && result.Reason == "stop" && strings.TrimSpace(result.Answer) != "" ||
			result.Ingress == "aborted" && result.Reason == "aborted" ||
			result.Ingress == "failed" && (session.Status == "idle" || session.Status == "error") && result.Reason == "error") {
			err = os.ErrInvalid
		}
		return err
	})
	return result, err
}

// extractUserPrompt returns the submitted user text from a local_runtime_message_rows
// payload. MCode turns large bracketed pastes into a single pasted-text.txt asset
// attachment under <home>/v2/assets/ with empty msg_content.
func extractUserPrompt(root *os.Root, home, raw, turn string) (string, bool) {
	var prompt struct {
		Text        string `json:"msg_content"`
		Turn        string `json:"turnId"`
		Attachments []struct {
			Meta struct {
				AttachmentType string `json:"attachmentType"`
				FileName       string `json:"fileName"`
			} `json:"meta"`
			Local struct {
				FilePath string `json:"filePath"`
			} `json:"local"`
		} `json:"attachments"`
	}
	if json.Unmarshal([]byte(raw), &prompt) != nil {
		return "", false
	}
	if turn != "" && prompt.Turn != turn {
		return "", false
	}
	if prompt.Text != "" {
		return prompt.Text, true
	}
	if root == nil || home == "" || len(prompt.Attachments) != 1 {
		return "", false
	}
	att := prompt.Attachments[0]
	if att.Meta.AttachmentType != "file" || att.Meta.FileName != "pasted-text.txt" || !filepath.IsAbs(att.Local.FilePath) {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(att.Local.FilePath))
	if err != nil || rel == "" || strings.HasPrefix(rel, "..") || !strings.HasPrefix(filepath.ToSlash(rel), "v2/assets/") {
		return "", false
	}
	parent, err := storeAssetDirectory(root, filepath.Dir(rel))
	if err != nil {
		return "", false
	}
	defer parent.Close()
	file, err := openPrivate(parent, filepath.Base(rel))
	if err != nil {
		return "", false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxMessage+1))
	if err != nil || len(data) == 0 || len(data) > maxMessage {
		return "", false
	}
	return string(data), true
}

// SubmittedPrompt reads the canonical user prompt text (including pasted-text.txt
// attachments) recorded for session id and turn.
func SubmittedPrompt(home, id, turn string) (string, bool) {
	if !ValidConversationID(id) || !ValidTurnID(turn) {
		return "", false
	}
	var text string
	err := withStore(home, func(ctx context.Context, db *sql.DB, root *os.Root) error {
		var raw string
		if err := db.QueryRowContext(ctx, `SELECT data_json FROM local_runtime_message_rows WHERE session_id = ? AND turn_id = ?
			AND role = 'user' AND typeof(data_json) = 'text' AND length(CAST(data_json AS BLOB)) <= ?
			ORDER BY id LIMIT 1`, id, turn, maxMessage).Scan(&raw); err != nil || len(raw) > maxMessage {
			if err == nil {
				return os.ErrInvalid
			}
			return err
		}
		resolved, ok := extractUserPrompt(root, home, raw, turn)
		if !ok {
			return os.ErrInvalid
		}
		text = resolved
		return nil
	})
	return text, err == nil && text != ""
}

// FindSubmittedTurnAfter finds the latest admitted turn immediately following previousTurn
// whose canonical user prompt (including pasted-text.txt attachment) hashes to promptHash.
func FindSubmittedTurnAfter(home, id, directory, previousTurn, promptHash string) (string, bool) {
	if !ValidConversationID(id) || !filepath.IsAbs(directory) || promptHash == "" ||
		(previousTurn != "" && !ValidTurnID(previousTurn)) {
		return "", false
	}
	var matched string
	err := withStore(home, func(ctx context.Context, db *sql.DB, root *os.Root) error {
		session, err := lookup(ctx, db, id)
		if err != nil || session.Directory != directory || session.Status != "idle" && session.Status != "aborted" && session.Status != "error" {
			return os.ErrInvalid
		}
		var latestTurn string
		var latestSeq int64
		if err := db.QueryRowContext(ctx, `SELECT turn_id, accepted_sequence
			FROM local_runtime_turn_ingress WHERE session_id = ?
			AND typeof(turn_id) = 'text' AND length(CAST(turn_id AS BLOB)) <= ?
			AND typeof(accepted_sequence) = 'integer' AND accepted_sequence > 0
			ORDER BY accepted_sequence DESC LIMIT 1`, id, maxTurnID).Scan(&latestTurn, &latestSeq); err != nil || !ValidTurnID(latestTurn) {
			return os.ErrInvalid
		}
		var prev string
		prevErr := db.QueryRowContext(ctx, `SELECT CASE WHEN typeof(turn_id) = 'text' AND length(CAST(turn_id AS BLOB)) <= ?
			AND typeof(accepted_sequence) = 'integer' THEN turn_id END FROM local_runtime_turn_ingress
			WHERE session_id = ? AND accepted_sequence < ? ORDER BY accepted_sequence DESC LIMIT 1`, maxTurnID, id, latestSeq).Scan(&prev)
		if !(previousTurn == "" && errors.Is(prevErr, sql.ErrNoRows) || prevErr == nil && ValidTurnID(prev) && prev == previousTurn) {
			return os.ErrInvalid
		}
		var raw string
		if err := db.QueryRowContext(ctx, `SELECT data_json FROM local_runtime_message_rows WHERE session_id = ? AND turn_id = ?
			AND role = 'user' AND typeof(data_json) = 'text' AND length(CAST(data_json AS BLOB)) <= ?
			ORDER BY id LIMIT 1`, id, latestTurn, maxMessage).Scan(&raw); err != nil || len(raw) > maxMessage {
			return os.ErrInvalid
		}
		text, ok := extractUserPrompt(root, home, raw, latestTurn)
		if !ok {
			return os.ErrInvalid
		}
		sum := sha256.Sum256([]byte(text))
		if hex.EncodeToString(sum[:]) != promptHash {
			return os.ErrInvalid
		}
		matched = latestTurn
		return nil
	})
	return matched, err == nil && matched != ""
}

// AllToolsSettled verifies from MCode's canonical SQLite message rows that every
// pending PreToolUse tool_call_id has reached a terminal status (2=completed,
// 3=failed/aborted) with recorded result data. MCode PTC child tool calls can
// abort without firing a PostToolUse hook even after the turn completes cleanly.
func AllToolsSettled(home, id, directory, turn string, pending map[string]bool) bool {
	if len(pending) == 0 {
		return true
	}
	if !ValidConversationID(id) || !ValidTurnID(turn) {
		return false
	}
	settled := map[string]bool{}
	err := withStore(home, func(ctx context.Context, db *sql.DB, _ *os.Root) error {
		session, err := lookup(ctx, db, id)
		if err != nil || session.Directory != directory || session.Status != "idle" && session.Status != "aborted" && session.Status != "error" {
			return fmt.Errorf("MCODE_SESSION_NOT_IDLE")
		}
		var ingress string
		if err := db.QueryRowContext(ctx, `SELECT status FROM local_runtime_turn_ingress
			WHERE session_id = ? AND turn_id = ? AND status IN ('completed', 'aborted', 'failed')`, id, turn).Scan(&ingress); err != nil {
			return err
		}
		rows, err := db.QueryContext(ctx, `SELECT data_json FROM local_runtime_message_rows
			WHERE session_id = ? AND turn_id = ? AND role = 'assistant'
			AND typeof(data_json) = 'text' AND length(CAST(data_json AS BLOB)) <= ?`, id, turn, maxMessage)
		if err != nil {
			return err
		}
		defer rows.Close()
		for count := 0; rows.Next(); count++ {
			if ctx.Err() != nil || count >= 5000 {
				return os.ErrInvalid
			}
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var msg struct {
				ToolCalls []struct {
					ID         string          `json:"tool_call_id"`
					Status     json.RawMessage `json:"tool_call_status"`
					ResultData string          `json:"tool_call_result_data"`
				} `json:"tool_calls"`
			}
			if json.Unmarshal([]byte(raw), &msg) != nil {
				continue
			}
			for _, tc := range msg.ToolCalls {
				if tc.ID == "" || strings.TrimSpace(tc.ResultData) == "" {
					continue
				}
				status := strings.Trim(strings.TrimSpace(string(tc.Status)), `"`)
				if status == "2" || status == "3" {
					settled[tc.ID] = true
				}
			}
		}
		return rows.Err()
	})
	if err != nil {
		return false
	}
	for toolID := range pending {
		if !settled[toolID] {
			return false
		}
	}
	return true
}

// MCode can rewind failed assistant rows while retaining the same turn's terminal projection.
func projectedFailure(ctx context.Context, db *sql.DB, session, turn string, completed int64) (string, error) {
	var event string
	err := db.QueryRowContext(ctx, `SELECT a.event_id
		FROM local_runtime_session_agent_state a
		JOIN local_runtime_turn_ingress i ON i.session_id=a.session_id AND i.turn_id=a.turn_id
		WHERE a.session_id=? AND a.turn_id=? AND a.terminal_outcome='failed'
		AND typeof(a.event_id)='text' AND length(CAST(a.event_id AS BLOB)) <= 160
		AND typeof(a.turn_sequence)='integer' AND typeof(i.accepted_sequence)='integer'
		AND a.turn_sequence=i.accepted_sequence AND a.turn_sequence > 0
		AND typeof(a.updated_at_ms)='integer' AND typeof(i.accepted_at_ms)='integer'
		AND i.accepted_at_ms > 0 AND a.updated_at_ms BETWEEN i.accepted_at_ms AND ?
		AND NOT EXISTS (SELECT 1 FROM local_runtime_session_locks l WHERE l.session_id=a.session_id)`,
		session, turn, completed).Scan(&event)
	suffix, matches := strings.CutPrefix(event, "evt_"+turn+"_")
	if err != nil || !boundedText(event, 160) || !matches || !failureEventSuffix.MatchString(suffix) {
		return "", os.ErrInvalid
	}
	return event, nil
}

var failureEventSuffix = regexp.MustCompile(`^[a-z0-9_]+_[0-9]+$`)

func observedMessages(ctx context.Context, root *os.Root, session Session, turn string) (answer, reason string, err error) {
	directory := filepath.Join("v2/sessions", session.History)
	parent, err := storeDirectory(root, directory)
	if err != nil {
		return "", "", err
	}
	defer parent.Close()
	file, err := openPrivate(parent, "messages.jsonl")
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > 32<<20 {
		return "", "", os.ErrInvalid
	}
	scanner := bufio.NewScanner(io.LimitReader(file, info.Size()))
	scanner.Buffer(make([]byte, 16<<10), maxMessage)
	tools := map[string]bool{}
	users := 0
	for rows := 0; scanner.Scan(); rows++ {
		if ctx.Err() != nil || rows >= 20000 {
			return "", "", os.ErrInvalid
		}
		var item struct {
			TurnID  string          `json:"turn_id"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &item) != nil {
			return "", "", os.ErrInvalid
		}
		if item.TurnID != turn {
			continue
		}
		var msg struct {
			Role, StopReason, ToolCallID string
			Content                      []struct{ Type, ID, Text string }
		}
		if json.Unmarshal(item.Message, &msg) != nil {
			return "", "", os.ErrInvalid
		}
		switch msg.Role {
		case "user":
			users++
		case "assistant":
			if users != 1 || msg.StopReason == "" {
				return "", "", os.ErrInvalid
			}
			reason, answer = msg.StopReason, ""
			for _, part := range msg.Content {
				switch part.Type {
				case "text":
					answer += part.Text
				case "toolCall":
					if part.ID == "" || tools[part.ID] || reason != "toolUse" {
						return "", "", os.ErrInvalid
					}
					tools[part.ID] = true
				}
			}
		case "toolResult":
			if !tools[msg.ToolCallID] {
				return "", "", os.ErrInvalid
			}
			delete(tools, msg.ToolCallID)
		default:
			return "", "", os.ErrInvalid
		}
	}
	if err := scanner.Err(); err != nil {
		return "", "", err
	}
	latest, err := storeDirectory(root, directory)
	if err != nil {
		return "", "", err
	}
	defer latest.Close()
	oldDir, err := parent.Stat(".")
	newDir, newErr := latest.Stat(".")
	if err != nil || newErr != nil || !os.SameFile(oldDir, newDir) {
		return "", "", os.ErrInvalid
	}
	current, err := latest.Lstat("messages.jsonl")
	if err != nil || !privateFile(current) || !os.SameFile(info, current) || current.Size() != info.Size() ||
		!current.ModTime().Equal(info.ModTime()) || users != 1 || len(tools) != 0 {
		return "", "", os.ErrInvalid
	}
	return answer, reason, nil
}

func LastTurn(home, id string) (turn string, err error) {
	if !ValidConversationID(id) {
		return "", os.ErrInvalid
	}
	err = withDB(home, func(ctx context.Context, db *sql.DB) error {
		return db.QueryRowContext(ctx, `SELECT CASE WHEN typeof(turn_id) = 'text' AND length(CAST(turn_id AS BLOB)) <= ?
			AND typeof(accepted_sequence) = 'integer' AND accepted_sequence > 0 THEN turn_id END
			FROM local_runtime_turn_ingress WHERE session_id = ? ORDER BY accepted_sequence DESC LIMIT 1`, maxTurnID, id).Scan(&turn)
	})
	if err != nil || !ValidTurnID(turn) {
		return "", os.ErrInvalid
	}
	return turn, nil
}

// Follows checks provider admission order so a later duplicate prompt cannot bind a lost hook.
func Follows(home, id, current, previous string) bool {
	if !ValidConversationID(id) || !ValidTurnID(current) || previous != "" && !ValidTurnID(previous) {
		return false
	}
	err := withDB(home, func(ctx context.Context, db *sql.DB) error {
		var sequence int64
		if err := db.QueryRowContext(ctx, `SELECT accepted_sequence FROM local_runtime_turn_ingress
			WHERE session_id = ? AND turn_id = ? AND typeof(accepted_sequence) = 'integer'`, id, current).Scan(&sequence); err != nil || sequence <= 0 {
			return os.ErrInvalid
		}
		var observed string
		err := db.QueryRowContext(ctx, `SELECT CASE WHEN typeof(turn_id) = 'text' AND length(CAST(turn_id AS BLOB)) <= ?
			AND typeof(accepted_sequence) = 'integer' THEN turn_id END FROM local_runtime_turn_ingress
			WHERE session_id = ? AND accepted_sequence < ? ORDER BY accepted_sequence DESC LIMIT 1`, maxTurnID, id, sequence).Scan(&observed)
		if previous == "" && errors.Is(err, sql.ErrNoRows) || err == nil && ValidTurnID(observed) && observed == previous {
			return nil
		}
		return os.ErrInvalid
	})
	return err == nil
}

func LastActivity(home, id string) (at int64) {
	if !ValidConversationID(id) {
		return 0
	}
	if withDB(home, func(ctx context.Context, db *sql.DB) error {
		return db.QueryRowContext(ctx, `SELECT CASE WHEN typeof(created_at_ms) = 'integer' THEN created_at_ms END FROM local_runtime_message_rows
			WHERE session_id = ? AND role IN ('user', 'assistant') ORDER BY id DESC LIMIT 1`, id).Scan(&at)
	}) != nil {
		return 0
	}
	return at
}

// HasPromptInWorkspace reports whether any non-archived session in directory
// accepted a user message matching promptHash at or after sinceMS.
func HasPromptInWorkspace(home, directory, promptHash string, sinceMS int64) (bool, error) {
	if !filepath.IsAbs(directory) || promptHash == "" {
		return false, os.ErrInvalid
	}
	found := false
	err := withStore(home, func(ctx context.Context, db *sql.DB, root *os.Root) error {
		rows, err := db.QueryContext(ctx, `SELECT m.data_json
			FROM local_runtime_message_rows m
			JOIN local_runtime_sessions s ON s.session_id = m.session_id
			WHERE s.workspace_dir = ? AND s.archived = 0 AND m.role = 'user'
			AND typeof(m.created_at_ms) = 'integer' AND m.created_at_ms >= ?
			AND typeof(m.data_json) = 'text' AND length(CAST(m.data_json AS BLOB)) <= ?`,
			directory, sinceMS, maxMessage)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			text, ok := extractUserPrompt(root, home, raw, "")
			if !ok {
				continue
			}
			sum := sha256.Sum256([]byte(text))
			if hex.EncodeToString(sum[:]) == promptHash {
				found = true
				return nil
			}
		}
		return rows.Err()
	})
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return found, err
}
