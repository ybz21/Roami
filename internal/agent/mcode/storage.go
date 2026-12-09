package mcode

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/fsguard"
	_ "modernc.org/sqlite"
)

const (
	databasePath = "v2/sqlite/runtime-state.sqlite"
	readTimeout  = 600 * time.Millisecond
	maxStoreSize = 512 << 20
	maxMessage   = 512 << 10
)

func DefaultHome() string {
	if path := os.Getenv(DataDirEnv); filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return profileHome(os.Getenv("HOME"), os.Getenv("MINIMAX_PROFILE"))
}

var profileName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func profileHome(home, profile string) string {
	if !filepath.IsAbs(home) {
		return ""
	}
	if profile == "" || profile == "default" {
		return filepath.Join(home, ".minimax")
	}
	if profileName.MatchString(profile) {
		return filepath.Join(home, ".minimax-"+profile)
	}
	return ""
}

func privateFile(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || !fsguard.OwnedByCurrentUser(info) {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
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

func openHome(home string) (*os.Root, error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return nil, os.ErrInvalid
	}
	canonical, err := filepath.EvalSymlinks(home)
	if err != nil || canonical != home {
		return nil, os.ErrPermission
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() || info.Mode().Perm()&0002 != 0 || !fsguard.OwnedByCurrentUser(info) {
		root.Close()
		return nil, os.ErrPermission
	}
	return root, nil
}

func ReadPrivateFile(home, name string, limit int64) ([]byte, error) {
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

func withDB(home string, read func(context.Context, *sql.DB) error) error {
	root, err := openHome(home)
	if err != nil {
		return err
	}
	defer root.Close()
	// SQLite opens sidecars internally. Keep their directory private and verify every existing inode.
	for _, dir := range []string{"v2", "v2/sqlite"} {
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0002 != 0 || !fsguard.OwnedByCurrentUser(info) ||
			dir == "v2/sqlite" && info.Mode().Perm()&0022 != 0 {
			return os.ErrPermission
		}
	}
	files := map[string]os.FileInfo{}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		f, err := openPrivate(root, databasePath+suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || info.Size() > maxStoreSize {
			return os.ErrInvalid
		}
		files[suffix] = info
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(home, databasePath), RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=trusted_schema(OFF)&_pragma=busy_timeout(150)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	if err := read(ctx, db); err != nil {
		return err
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		info, err := root.Lstat(databasePath + suffix)
		old := files[suffix]
		if old == nil && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !privateFile(info) || !os.SameFile(info, old) {
			return os.ErrPermission
		}
	}
	return nil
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

func lookup(ctx context.Context, db *sql.DB, id string) (session Session, err error) {
	session.ID = id
	err = db.QueryRowContext(ctx, `SELECT workspace_dir, status, history_relative_dir, created_at_ms, updated_at_ms
		FROM local_runtime_sessions WHERE session_id = ? AND parent_session_id IS NULL AND archived = 0
		AND session_kind = 'conversation' AND length(workspace_dir) <= 4096 AND length(history_relative_dir) <= 160`, id).
		Scan(&session.Directory, &session.Status, &session.History, &session.CreatedMS, &session.UpdatedMS)
	if err == nil && (!filepath.IsAbs(session.Directory) || session.CreatedMS <= 0 || !validHistory(session)) {
		err = os.ErrInvalid
	}
	return session, err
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
		order := "ASC"
		if offset == 0 {
			order = "DESC"
		}
		rows, err := db.QueryContext(ctx, `SELECT id, msg_id, role, COALESCE(turn_id,''), created_at_ms,
			CASE WHEN length(CAST(data_json AS BLOB)) <= ? THEN data_json ELSE '' END
			FROM local_runtime_message_rows WHERE session_id = ? AND id >= ? AND (? = 0 OR id < ?)
			ORDER BY id `+order+" LIMIT ?", maxMessage, id, offset, before, before, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		total := 0
		for rows.Next() {
			var m DisplayMessage
			var raw string
			if err := rows.Scan(&m.Row, &m.ID, &m.Role, &m.Turn, &m.Time, &raw); err != nil {
				return err
			}
			total += len(raw)
			if len(messages) == limit || total > 4<<20 {
				more = true
				break
			}
			m.Data = json.RawMessage(raw)
			messages = append(messages, m)
		}
		return rows.Err()
	})
	if offset == 0 {
		for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
			messages[i], messages[j] = messages[j], messages[i]
		}
	}
	return messages, more, err
}

type Turn struct {
	Prompt, Answer, Reason, Ingress string
	FinishedMS                      int64
}

func ObserveTurn(home, id, directory, turn string) (result Turn, err error) {
	if !ValidConversationID(id) || !ValidTurnID(turn) {
		return result, os.ErrInvalid
	}
	err = withDB(home, func(ctx context.Context, db *sql.DB) error {
		session, err := lookup(ctx, db, id)
		if err != nil || session.Directory != directory || session.Status != "idle" && session.Status != "aborted" {
			return fmt.Errorf("MCODE_SESSION_NOT_IDLE")
		}
		if err := db.QueryRowContext(ctx, `SELECT completed_at_ms, status FROM local_runtime_turn_ingress
			WHERE session_id = ? AND turn_id = ? AND status IN ('completed', 'aborted') AND typeof(completed_at_ms) = 'integer'`, id, turn).
			Scan(&result.FinishedMS, &result.Ingress); err != nil || result.FinishedMS <= 0 {
			return fmt.Errorf("MCODE_TURN_NOT_COMPLETE")
		}
		var raw string
		if err := db.QueryRowContext(ctx, `SELECT data_json FROM local_runtime_message_rows WHERE session_id = ? AND turn_id = ?
			AND role = 'user' AND length(CAST(data_json AS BLOB)) <= ? ORDER BY id LIMIT 1`, id, turn, maxMessage).Scan(&raw); err != nil {
			return err
		}
		var prompt struct {
			Text string `json:"msg_content"`
			Turn string `json:"turnId"`
		}
		if json.Unmarshal([]byte(raw), &prompt) != nil || prompt.Turn != turn || prompt.Text == "" {
			return os.ErrInvalid
		}
		result.Prompt = prompt.Text
		result.Answer, result.Reason, err = observedMessages(ctx, home, session, turn)
		if err == nil && !(result.Ingress == "completed" && session.Status == "idle" && result.Reason == "stop" && strings.TrimSpace(result.Answer) != "" ||
			result.Ingress == "aborted" && result.Reason == "aborted") {
			err = os.ErrInvalid
		}
		return err
	})
	return result, err
}

func observedMessages(ctx context.Context, home string, session Session, turn string) (answer, reason string, err error) {
	root, err := openHome(home)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	name := filepath.Join("v2/sessions", session.History, "messages.jsonl")
	if relative, err := filepath.EvalSymlinks(filepath.Join(home, name)); err != nil || relative != filepath.Join(home, name) {
		return "", "", os.ErrPermission
	}
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0002 != 0 || !fsguard.OwnedByCurrentUser(info) {
			return "", "", os.ErrPermission
		}
	}
	file, err := openPrivate(root, name)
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
	current, err := root.Lstat(name)
	if err != nil || !privateFile(current) || !os.SameFile(info, current) || current.Size() != info.Size() ||
		!current.ModTime().Equal(info.ModTime()) || users != 1 || len(tools) != 0 || reason == "" {
		return "", "", os.ErrInvalid
	}
	return answer, reason, nil
}

func LastTurn(home, id string) (turn string, err error) {
	if !ValidConversationID(id) {
		return "", os.ErrInvalid
	}
	err = withDB(home, func(ctx context.Context, db *sql.DB) error {
		return db.QueryRowContext(ctx, `SELECT turn_id FROM local_runtime_turn_ingress WHERE session_id = ?
			AND typeof(accepted_sequence) = 'integer' ORDER BY accepted_sequence DESC LIMIT 1`, id).Scan(&turn)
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
		err := db.QueryRowContext(ctx, `SELECT turn_id FROM local_runtime_turn_ingress
			WHERE session_id = ? AND accepted_sequence < ? ORDER BY accepted_sequence DESC LIMIT 1`, id, sequence).Scan(&observed)
		if previous == "" && errors.Is(err, sql.ErrNoRows) || err == nil && observed == previous {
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
		return db.QueryRowContext(ctx, `SELECT created_at_ms FROM local_runtime_message_rows
			WHERE session_id = ? AND role IN ('user', 'assistant') ORDER BY id DESC LIMIT 1`, id).Scan(&at)
	}) != nil {
		return 0
	}
	return at
}
