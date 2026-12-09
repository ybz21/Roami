package mcode

import (
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleSessionID = "mvs_021813f393244ed09bfa34fc8eeac235"
const sampleTurnID = "turn_mxgaujhw_tey21k"

func mcodeStore(t *testing.T, lines string) (home, workspace, transcript string) {
	t.Helper()
	home, workspace = t.TempDir(), t.TempDir()
	history := "2026/12/09/15-31-21-884-session_" + base64.RawURLEncoding.EncodeToString([]byte(sampleSessionID))
	transcript = filepath.Join(home, "v2/sessions", history, "messages.jsonl")
	for _, dir := range []string{filepath.Dir(transcript), filepath.Join(home, "v2/sqlite")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(transcript, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, databasePath)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE local_runtime_sessions(session_id TEXT, workspace_dir TEXT, status TEXT, history_relative_dir TEXT,
			created_at_ms INTEGER, updated_at_ms INTEGER, parent_session_id TEXT, session_kind TEXT, archived INTEGER)`,
		`CREATE TABLE local_runtime_turn_ingress(session_id TEXT, turn_id TEXT, completed_at_ms INTEGER, status TEXT, accepted_sequence INTEGER)`,
		`CREATE TABLE local_runtime_message_rows(id INTEGER, session_id TEXT, turn_id TEXT, role TEXT, data_json TEXT)`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(`INSERT INTO local_runtime_sessions VALUES(?, ?, 'idle', ?, 1, 3, NULL, 'conversation', 0)`, sampleSessionID, workspace, history); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO local_runtime_turn_ingress VALUES(?, ?, 3, 'completed', 1)`, sampleSessionID, sampleTurnID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO local_runtime_message_rows VALUES(1, ?, ?, 'user', ?)`, sampleSessionID, sampleTurnID, `{"msg_content":"Repeat","turnId":"`+sampleTurnID+`"}`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	return home, workspace, transcript
}

func TestObservedTurnRequiresExactSettledTurn(t *testing.T) {
	user := `{"turn_id":"` + sampleTurnID + `","message":{"role":"user"}}` + "\n"
	assistant := `{"turn_id":"` + sampleTurnID + `","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"reply"}]}}` + "\n"
	for name, lines := range map[string]string{
		"success":        user + assistant,
		"missing reason": user + strings.Replace(assistant, `"stopReason":"stop",`, "", 1),
		"invalid type":   user + strings.Replace(assistant, `"stop"`, `1`, 1),
		"unsettled tool": user +
			`{"turn_id":"` + sampleTurnID + `","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"call-1"}]}}` + "\n" + assistant,
		"later repeated prompt": user + strings.ReplaceAll(user+assistant, sampleTurnID, "turn_other_turn"),
		"duplicate user":        user + user + assistant,
		"malformed row":         user + assistant + "{",
	} {
		t.Run(name, func(t *testing.T) {
			home, directory, _ := mcodeStore(t, lines)
			outcome, err := ObserveTurn(home, sampleSessionID, directory, sampleTurnID)
			if (err == nil) != (name == "success") {
				t.Fatalf("observed %+v, %v", outcome, err)
			}
		})
	}
}

func TestStoreRejectsUnsafeFiles(t *testing.T) {
	for name, mutate := range map[string]func(string) error{
		"writable":  func(path string) error { return os.Chmod(path, 0660) },
		"hard link": func(path string) error { return os.Link(path, path+".link") },
		"symlink": func(path string) error {
			if err := os.Rename(path, path+".original"); err != nil {
				return err
			}
			return os.Symlink(path+".original", path)
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, _, _ := mcodeStore(t, "")
			if err := mutate(filepath.Join(home, databasePath)); err != nil {
				t.Fatal(err)
			}
			if _, err := Lookup(home, sampleSessionID); err == nil {
				t.Fatal("accepted unsafe SQLite store")
			}
		})
	}
}

func TestTurnAdmissionRejectsLaterRepeatedInput(t *testing.T) {
	home, _, _ := mcodeStore(t, "")
	other := "turn_later_input"
	db, err := sql.Open("sqlite", filepath.Join(home, databasePath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO local_runtime_turn_ingress VALUES(?, ?, 4, 'completed', 2)`, sampleSessionID, other)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !Follows(home, sampleSessionID, sampleTurnID, "") ||
		Follows(home, sampleSessionID, other, "") ||
		!Follows(home, sampleSessionID, other, sampleTurnID) ||
		Follows(home, sampleSessionID, sampleTurnID, other) {
		t.Fatal("turn admission did not preserve the original input order")
	}
}
