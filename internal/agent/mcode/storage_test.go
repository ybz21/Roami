package mcode

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleSessionID = "mvs_021813f393244ed09bfa34fc8eeac235"
const sampleTurnID = "turn_mxgaujhw_tey21k"

func mcodeStore(t *testing.T, lines string) (home, workspace, transcript string) {
	t.Helper()
	home = t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	workspace, transcript = mcodeStoreAt(t, home, lines)
	return home, workspace, transcript
}

func mcodeStoreAt(t *testing.T, home, lines string) (workspace, transcript string) {
	t.Helper()
	workspace = t.TempDir()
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
		`CREATE TABLE local_runtime_message_rows(id INTEGER, session_id TEXT, turn_id TEXT, role TEXT, data_json TEXT,
			msg_id TEXT DEFAULT 'message_1', created_at_ms INTEGER DEFAULT 2)`,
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
	if _, err = db.Exec(`INSERT INTO local_runtime_message_rows(id,session_id,turn_id,role,data_json) VALUES(1, ?, ?, 'user', ?)`, sampleSessionID, sampleTurnID, `{"msg_content":"Repeat","turnId":"`+sampleTurnID+`"}`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	return workspace, transcript
}

func updateMCodeStore(t *testing.T, home, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, databasePath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestStoreRejectsGroupWritableDirectories(t *testing.T) {
	for _, parent := range []string{".", "v2", "v2/sqlite", "v2/sessions", "v2/sessions/2026/12"} {
		t.Run(parent, func(t *testing.T) {
			home, directory, _ := mcodeStore(t, `{"turn_id":"`+sampleTurnID+`","message":{"role":"user"}}
{"turn_id":"`+sampleTurnID+`","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}]}}
`)
			if err := os.Chmod(filepath.Join(home, parent), 0770); err != nil {
				t.Fatal(err)
			}
			if _, err := ObserveTurn(home, sampleSessionID, directory, sampleTurnID); err == nil {
				t.Fatal("accepted a group-writable directory")
			}
		})
	}
}

func TestStoreSnapshotReadsWALAndPinsOriginalFiles(t *testing.T) {
	home, directory, _ := mcodeStore(t, "")
	sourcePath := filepath.Dir(filepath.Join(home, databasePath))
	db, err := sql.Open("sqlite", filepath.Join(home, databasePath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, sql := range []string{"PRAGMA journal_mode=WAL", "PRAGMA wal_autocheckpoint=0", "UPDATE local_runtime_sessions SET status='wal-only'"} {
		if _, err := db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	session, err := Lookup(home, sampleSessionID)
	if err != nil || session.Status != "wal-only" || session.Directory != directory {
		t.Fatalf("WAL-backed lookup: %+v %v", session, err)
	}

	root, err := openHome(home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	source, err := storeDirectory(root, filepath.Dir(databasePath))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	files, err := openStoreFiles(source)
	if err != nil {
		t.Fatal(err)
	}
	defer files.close()

	replacement, _, _ := mcodeStore(t, "")
	updateMCodeStore(t, replacement, "UPDATE local_runtime_sessions SET status='wrong-store'")
	replacementPath := filepath.Dir(filepath.Join(replacement, databasePath))
	swap := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	swap(sourcePath, sourcePath+".original")
	swap(replacementPath, sourcePath)
	// Copy while the path resolves to the replacement, then restore before validating path identity.
	snapshot := filepath.Join(t.TempDir(), "snapshot.sqlite")
	if err := files.copy(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	swap(sourcePath, replacementPath)
	swap(sourcePath+".original", sourcePath)
	saved, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	session, err = lookup(context.Background(), saved, sampleSessionID)
	if err != nil || session.Status != "wal-only" || session.Directory != directory {
		t.Fatalf("swap and restore changed the snapshot: %+v %v", session, err)
	}
	info, err := os.Stat(snapshot)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("unsafe snapshot: %v %v", info, err)
	}
	err = withDB(home, func(ctx context.Context, snapshot *sql.DB) error {
		swap(sourcePath, sourcePath+".original")
		swap(replacementPath, sourcePath)
		_, err := lookup(ctx, snapshot, sampleSessionID)
		return err
	})
	swap(sourcePath, replacementPath)
	swap(sourcePath+".original", sourcePath)
	if err == nil {
		t.Fatal("accepted a directory still replaced after the query")
	}
}

func TestStoreRejectsOversizedSQLiteFields(t *testing.T) {
	oversized := strings.Repeat("界", 200000)
	home, _, _ := mcodeStore(t, "")
	updateMCodeStore(t, home, "UPDATE local_runtime_sessions SET status=?", oversized)
	if _, err := Lookup(home, sampleSessionID); err == nil {
		t.Fatal("accepted oversized session status")
	}
	for _, column := range []string{"msg_id", "role", "turn_id", "data_json", "created_at_ms"} {
		t.Run(column, func(t *testing.T) {
			home, _, _ := mcodeStore(t, "")
			updateMCodeStore(t, home, "UPDATE local_runtime_message_rows SET "+column+"=?", oversized)
			if rows, _, err := Display(home, sampleSessionID, 0, 0, 100); err == nil || len(rows) != 0 {
				t.Fatalf("exposed unbounded %s", column)
			}
		})
	}
	updateMCodeStore(t, home, "UPDATE local_runtime_turn_ingress SET turn_id=?", oversized)
	updateMCodeStore(t, home, "INSERT INTO local_runtime_turn_ingress VALUES(?, 'turn_next_input', 4, 'completed', 2)", sampleSessionID)
	if Follows(home, sampleSessionID, "turn_next_input", "") {
		t.Fatal("ignored a malformed prior turn")
	}
	updateMCodeStore(t, home, "UPDATE local_runtime_turn_ingress SET turn_id=? WHERE accepted_sequence=2", oversized)
	if _, err := LastTurn(home, sampleSessionID); err == nil {
		t.Fatal("accepted oversized latest turn")
	}
}

func TestDisplayBudgetIncludesMetadata(t *testing.T) {
	home, _, _ := mcodeStore(t, "")
	updateMCodeStore(t, home, "DELETE FROM local_runtime_message_rows")
	for id := 1; id <= 8; id++ {
		updateMCodeStore(t, home, "INSERT INTO local_runtime_message_rows VALUES(?, ?, ?, 'assistant', ?, ?, 2)",
			id, sampleSessionID, sampleTurnID, strings.Repeat("x", maxMessage-16), strings.Repeat("i", maxMsgID))
	}
	rows, more, err := Display(home, sampleSessionID, 0, 0, 10)
	if err != nil || len(rows) != 7 || !more {
		t.Fatalf("display byte budget: rows=%d more=%t error=%v", len(rows), more, err)
	}
}

func TestDisplayToleratesNullRoleTodoEventRows(t *testing.T) {
	home, directory, _ := mcodeStore(t, "")
	updateMCodeStore(t, home, "DELETE FROM local_runtime_message_rows")
	updateMCodeStore(t, home, "INSERT INTO local_runtime_message_rows VALUES(1, ?, ?, 'user', '{\"msg_content\":\"Run E2E\"}', 'u1', 100)", sampleSessionID, sampleTurnID)
	updateMCodeStore(t, home, "INSERT INTO local_runtime_message_rows VALUES(2, ?, ?, NULL, '{\"msg_type\":3,\"msg_content\":\"{\\\"eventType\\\":\\\"todo_updated\\\"}\"}', 'todo_1', 200)", sampleSessionID, sampleTurnID)
	updateMCodeStore(t, home, "INSERT INTO local_runtime_message_rows VALUES(3, ?, ?, 'assistant', '{\"msg_content\":\"All 7 tasks done\",\"finish_reason\":\"stop\"}', 'a1', 300)", sampleSessionID, sampleTurnID)

	rows, more, err := Display(home, sampleSessionID, 0, 0, 50)
	if err != nil || more || len(rows) != 3 {
		t.Fatalf("expected Display to tolerate NULL-role todo row, got rows=%d more=%t err=%v", len(rows), more, err)
	}
	if rows[1].Role != "" || rows[2].Role != "assistant" {
		t.Fatalf("unexpected row roles: %+v", rows)
	}
	found, err := FindLatestForDir(home, directory, 0)
	if err != nil || found.ID != sampleSessionID {
		t.Fatalf("FindLatestForDir failed: %+v err=%v", found, err)
	}
}

func TestMCodeProjectedModelFailureRequiresExactStoppedTurn(t *testing.T) {
	user := `{"turn_id":"` + sampleTurnID + `","message":{"role":"user"}}` + "\n"
	for _, tc := range []struct{ name, change string }{
		{"persisted failure", ""},
		{"wrong turn", "UPDATE local_runtime_session_agent_state SET turn_id='turn_later_input'"},
		{"wrong sequence", "UPDATE local_runtime_session_agent_state SET turn_sequence=2"},
		{"stale projection", "UPDATE local_runtime_session_agent_state SET updated_at_ms=0"},
		{"foreign event", "UPDATE local_runtime_session_agent_state SET event_id='evt_turn_later_input_coding_failed_status_7'"},
		{"active lease", "INSERT INTO local_runtime_session_locks SELECT session_id FROM local_runtime_sessions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, directory, _ := mcodeStore(t, user)
			for _, q := range []string{
				"ALTER TABLE local_runtime_turn_ingress ADD COLUMN accepted_at_ms INTEGER DEFAULT 1",
				"UPDATE local_runtime_sessions SET status='error'",
				"UPDATE local_runtime_turn_ingress SET status='failed'",
				`CREATE TABLE local_runtime_session_agent_state(session_id TEXT, turn_id TEXT, turn_sequence INTEGER,
					event_id TEXT, terminal_outcome TEXT, updated_at_ms INTEGER)`,
				"CREATE TABLE local_runtime_session_locks(session_id TEXT)",
			} {
				updateMCodeStore(t, home, q)
			}
			const event = "evt_" + sampleTurnID + "_coding_failed_status_10"
			updateMCodeStore(t, home, `INSERT INTO local_runtime_session_agent_state VALUES(?,?,1,?,'failed',2)`,
				sampleSessionID, sampleTurnID, event)
			if tc.change != "" {
				updateMCodeStore(t, home, tc.change)
			}
			turn, err := ObserveTurn(home, sampleSessionID, directory, sampleTurnID)
			if (err == nil) != (tc.change == "") || err == nil && (turn.Reason != "error" || turn.FailureEvent != event) {
				t.Fatalf("projected failure = %+v %v", turn, err)
			}
		})
	}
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

func TestSubmittedPromptAndObserveTurnSupportPastedTextAttachment(t *testing.T) {
	home, workspace, transcript := mcodeStore(t, "")
	assetDir := filepath.Join(home, "v2", "assets", "2026", "12", "17")
	if err := os.MkdirAll(assetDir, 0775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(home, "v2", "assets"), 0775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(assetDir, 0775); err != nil {
		t.Fatal(err)
	}
	pastedPrompt := "long pasted swarm follow-up prompt\n\n[nonce1234]"
	assetFile := filepath.Join(assetDir, "17-45-50-asset-pasted-text.txt")
	if err := os.WriteFile(assetFile, []byte(pastedPrompt), 0600); err != nil {
		t.Fatal(err)
	}
	turn2 := "turn_pasted_followup"
	rowJSON, err := json.Marshal(map[string]any{
		"msg_id":      "msg-user-pasted",
		"role":        "user",
		"msg_content": "",
		"turnId":      turn2,
		"attachments": []map[string]any{{
			"meta":  map[string]any{"attachmentType": "file", "fileName": "pasted-text.txt"},
			"local": map[string]any{"filePath": assetFile},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, databasePath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO local_runtime_turn_ingress VALUES(?, ?, 4, 'completed', 200)`, sampleSessionID, turn2); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO local_runtime_message_rows(id,session_id,msg_id,role,turn_id,created_at_ms,data_json) VALUES(99,?,?,?,?,?,?)`,
		sampleSessionID, "msg-user-pasted", "user", turn2, 200, string(rowJSON)); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"turn_id":"` + turn2 + `","message":{"role":"user","content":[]}}` + "\n" +
		`{"turn_id":"` + turn2 + `","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"Handled pasted follow-up."}]}}` + "\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}

	got, ok := SubmittedPrompt(home, sampleSessionID, turn2)
	if !ok || got != pastedPrompt {
		t.Fatalf("SubmittedPrompt mismatch: ok=%t got=%q", ok, got)
	}
	sum := sha256.Sum256([]byte(pastedPrompt))
	wantHash := hex.EncodeToString(sum[:])
	foundTurn, ok := FindSubmittedTurnAfter(home, sampleSessionID, workspace, sampleTurnID, wantHash)
	if !ok || foundTurn != turn2 {
		t.Fatalf("FindSubmittedTurnAfter mismatch: ok=%t turn=%q", ok, foundTurn)
	}
	observed, err := ObserveTurn(home, sampleSessionID, workspace, turn2)
	if err != nil || observed.Prompt != pastedPrompt || observed.Answer != "Handled pasted follow-up." {
		t.Fatalf("ObserveTurn mismatch: %+v err=%v", observed, err)
	}
	hasPrompt, err := HasPromptInWorkspace(home, workspace, wantHash, 100)
	if err != nil || !hasPrompt {
		t.Fatalf("HasPromptInWorkspace mismatch: found=%t err=%v", hasPrompt, err)
	}

	// Attachment paths outside <home>/v2/assets must be rejected.
	outsideFile := filepath.Join(t.TempDir(), "pasted-text.txt")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	badJSON, _ := json.Marshal(map[string]any{
		"msg_content": "",
		"turnId":      turn2,
		"attachments": []map[string]any{{
			"meta":  map[string]any{"attachmentType": "file", "fileName": "pasted-text.txt"},
			"local": map[string]any{"filePath": outsideFile},
		}},
	})
	root, err := openHome(home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, ok := extractUserPrompt(root, home, string(badJSON), turn2); ok {
		t.Fatal("accepted attachment outside v2/assets")
	}
}

func TestOpenSnapshotSupportsMultiQueryLookupAndDisplay(t *testing.T) {
	home, workspace, _ := mcodeStore(t, "")
	snap, err := OpenSnapshot(home)
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}
	defer snap.Close()

	session, err := snap.Lookup(sampleSessionID)
	if err != nil || session.Directory != workspace || session.ID != sampleSessionID {
		t.Fatalf("Lookup: %+v err=%v", session, err)
	}
	rows, more, err := snap.Display(sampleSessionID, 0, 0, 50)
	if err != nil || more || len(rows) != 1 {
		t.Fatalf("Display: rows=%d more=%t err=%v", len(rows), more, err)
	}
	if err := snap.Verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}
