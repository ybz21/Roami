package mcode

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	provider "github.com/ybz21/Roami/internal/agent/mcode"
)

func TestMCodeBindingRejectsAnyIdentityChange(t *testing.T) {
	directory, home := t.TempDir(), t.TempDir()
	pid, explicit := os.Getpid(), true
	binding := record.SessionBinding{
		Name: "session", ID: "session", NativeProcess: "native", Created: "10", Server: "host", Pane: "p-1", PID: pid,
		Directory: directory, DirectoryProof: agentlifecycle.DirectoryProof(directory), HostProof: agentlifecycle.HostProof(),
		ProviderID: "mvs_021813f393244ed09bfa34fc8eeac235", ProviderHome: home,
		ProviderHomeProof: agentlifecycle.DirectoryProof(home), ProviderHomeExplicit: &explicit,
		Scope: "/scope", Processes: map[int]string{pid: "token"}, ForeignProcesses: map[int]string{},
	}
	if !bindingsMatch(binding, binding) {
		t.Fatal("identical binding rejected")
	}
	implicit := false
	for name, alter := range map[string]func(*record.SessionBinding){
		"host":              func(b *record.SessionBinding) { b.HostProof = "different" },
		"directory":         func(b *record.SessionBinding) { b.DirectoryProof = "different" },
		"profile":           func(b *record.SessionBinding) { b.ProviderHome = directory },
		"profile proof":     func(b *record.SessionBinding) { b.ProviderHomeProof = "" },
		"profile mode":      func(b *record.SessionBinding) { b.ProviderHomeExplicit = &implicit },
		"provider id":       func(b *record.SessionBinding) { b.ProviderID = "mvs_521813f393244ed09bfa34fc8eeac235" },
		"pane":              func(b *record.SessionBinding) { b.Pane = "p-4" },
		"scope":             func(b *record.SessionBinding) { b.Scope = "/other" },
		"processes":         func(b *record.SessionBinding) { b.Processes = map[int]string{pid: "other"} },
		"foreign processes": func(b *record.SessionBinding) { b.ForeignProcesses = map[int]string{42: "other"} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := binding
			alter(&changed)
			if bindingsMatch(binding, changed) {
				t.Fatal("different binding accepted")
			}
		})
	}
}

type mcodeTestHost struct {
	dir    string
	writer string
}

func (h mcodeTestHost) Directory(string) (string, error) { return h.dir, nil }

func (h mcodeTestHost) LockWorkspaceWriter(context.Context, string) (string, func(), error) {
	return h.writer, func() {}, nil
}

const failedTurn = "turn_round1_failed"
const repeatedTurn = "turn_round1_repeat"

func mcodeReconciliationFixture(t *testing.T, firstReason string, includeTerminal bool) (Session, record.Spec, record.Status, record.Lifecycle, string) {
	t.Helper()
	root, home, directory, writer := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	const id = "mvs_021813f393244ed09bfa34fc8eeac235"
	spec := record.Spec{Key: "mcode-reconcile", Executor: "mcode", Persistent: true, Prompt: "Repeat same prompt"}
	prompt := record.SessionPrompt(root, spec)
	pid, explicit := os.Getpid(), true
	b := record.SessionBinding{
		Name: "session", ID: "session", NativeProcess: "native", Created: "10", Server: "host", Pane: "p-1", PID: pid,
		Directory: directory, DirectoryProof: agentlifecycle.DirectoryProof(directory), HostProof: agentlifecycle.HostProof(),
		ProviderID: id, ProviderHome: home, ProviderHomeProof: agentlifecycle.DirectoryProof(home),
		ProviderHomeExplicit: &explicit, Scope: "/scope", Processes: map[int]string{pid: "token"},
	}
	state := record.Lifecycle{
		Executor: "mcode", Binding: b, State: "busy", LaunchKey: spec.Key, TurnID: failedTurn, PromptHash: record.Hash(prompt),
	}
	status := record.Status{Receipt: record.Receipt{Binding: &b, Workspace: &record.Workspace{Directory: directory}}}
	history := "2026/12/10/11-32-01-234-session_" + base64.RawURLEncoding.EncodeToString([]byte(id))
	file := filepath.Join(home, "v2", "sessions", history, "messages.jsonl")
	dbPath := filepath.Join(home, "v2", "sqlite", "runtime-state.sqlite")
	for _, dir := range []string{filepath.Dir(file), filepath.Dir(dbPath)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE local_runtime_sessions(session_id TEXT, workspace_dir TEXT, status TEXT, history_relative_dir TEXT,
		created_at_ms INTEGER, updated_at_ms INTEGER, parent_session_id TEXT, session_kind TEXT, archived INTEGER)`)
	exec(`CREATE TABLE local_runtime_turn_ingress(session_id TEXT, turn_id TEXT, completed_at_ms INTEGER, status TEXT, accepted_sequence INTEGER)`)
	exec(`CREATE TABLE local_runtime_message_rows(id INTEGER, session_id TEXT, turn_id TEXT, role TEXT, data_json TEXT)`)
	sessionStatus := "idle"
	if firstReason == "error" {
		sessionStatus = "error"
	}
	exec(`INSERT INTO local_runtime_sessions VALUES(?, ?, ?, ?, 1, 3, NULL, 'conversation', 0)`, id, directory, sessionStatus, history)
	lines := ""
	for i, turn := range []string{failedTurn, repeatedTurn} {
		reason, ingress, content := "stop", "completed", `[{"type":"text","text":"fixture response"}]`
		if i == 0 {
			reason = firstReason
			if reason == "preparation-error" {
				reason, content = "error", "[]"
			}
			if reason == "error" {
				ingress = "failed"
			}
		}
		exec(`INSERT INTO local_runtime_turn_ingress VALUES(?, ?, ?, ?, ?)`, id, turn, i+2, ingress, i+1)
		raw, err := json.Marshal(map[string]string{"msg_content": prompt, "turnId": turn})
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO local_runtime_message_rows VALUES(?, ?, ?, 'user', ?)`, i+1, id, turn, string(raw))
		lines += `{"turn_id":"` + turn + `","message":{"role":"user"}}` + "\n"
		if i == 0 && !includeTerminal {
			continue
		}
		lines += `{"turn_id":"` + turn + `","message":{"role":"assistant","stopReason":"` + reason + `","content":` + content + `}}` + "\n"
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dbPath, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "state.json")
	for name, value := range map[string]any{
		filepath.Join(root, "spec.json"): spec, filepath.Join(writer, "writer.json"): map[string]string{"key": spec.Key}, path: state,
	} {
		if err := journal.Write(name, value); err != nil {
			t.Fatal(err)
		}
	}
	return Session{Host: mcodeTestHost{dir: root, writer: writer}, stopped: func(record.SessionBinding) bool { return true }}, spec, status, state, path
}

func TestMCodeFailedTurnSettlesAndRecoveryVerifiesExactTurn(t *testing.T) {
	for _, mode := range []string{"status", "recovery"} {
		t.Run(mode, func(t *testing.T) {
			s, spec, status, state, path := mcodeReconciliationFixture(t, "error", true)
			dir := filepath.Dir(path)
			var result record.Status
			if mode == "status" {
				out, ok, err := s.ReconcileStatus(spec.Key, status, &state, path)
				if err != nil || !ok {
					t.Fatalf("failed model turn did not settle: %v", err)
				}
				result = out
			} else {
				state.State = "unknown"
				out, err := s.Reconcile(context.Background(), spec.Key, dir, path, spec, status.Receipt, state.Binding, &state, false)
				if err != nil {
					t.Fatal(err)
				}
				result = out
			}
			if result.Result == nil || result.State != "failed" || result.Result.Summary != "MCODE_TURN_FAILED" ||
				!Verify(state.Binding, state, dir, *result.Result) {
				t.Fatalf("failed result did not retain recoverable proof: %+v", result.Result)
			}
			state.TurnID = repeatedTurn
			if Verify(state.Binding, state, dir, *result.Result) {
				t.Fatal("rebound error evidence to the later identical prompt")
			}
		})
	}
	_, _, _, state, _ := mcodeReconciliationFixture(t, "preparation-error", true)
	if later, ok := Observe(state.Binding, repeatedTurn, state.PromptHash); !ok || later.Reason != "stop" {
		t.Fatalf("later successful turn was not independently observable: %+v", later)
	}
}

func TestMCodePreparationFailureRequiresCanonicalStop(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		s, spec, status, state, path := mcodeReconciliationFixture(t, "preparation-error", terminal)
		result, settled, err := s.ReconcileStatus(spec.Key, status, &state, path)
		if err != nil || settled != terminal {
			t.Fatalf("preparation evidence present=%t settled=%t err=%v", terminal, settled, err)
		}
		if terminal && result.State != "failed" {
			t.Fatalf("preparation failure did not publish as failed: %+v", result.Result)
		}
		if !terminal {
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), "result.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("result without stop evidence: %v", err)
			}
		}
	}
}

func TestMCodeCancellationWinsAtPublicationLock(t *testing.T) {
	s, spec, status, state, path := mcodeReconciliationFixture(t, "stop", true)
	dir := filepath.Dir(path)
	unlock, err := journal.Lock(filepath.Join(dir, "cancel.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	observed := make(chan struct{})
	var once sync.Once
	s.stopped = func(record.SessionBinding) bool {
		once.Do(func() { close(observed) })
		return true
	}
	done := make(chan record.Status, 1)
	go func() {
		result, _, _ := s.ReconcileStatus(spec.Key, status, &state, path)
		done <- result
	}()
	select {
	case <-observed:
	case <-time.After(3 * time.Second):
		t.Fatal("reconciliation did not reach publication")
	}
	if _, err := os.Stat(filepath.Join(dir, "result.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reconciliation published while cancellation held the lock: %v", err)
	}
	if err := journal.Write(filepath.Join(dir, "cancel.json"), map[string]bool{"requested": true}); err != nil {
		t.Fatal(err)
	}
	unlock()
	unlock = nil
	select {
	case result := <-done:
		if result.Result == nil || result.Result.State != "cancelled" {
			t.Fatalf("published before checking cancellation: %+v", result.Result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reconciliation blocked after cancellation completed")
	}
}

func TestMCodeReconciliationSettlesOrphanedPTCToolsFromCanonicalDB(t *testing.T) {
	s, spec, status, state, path := mcodeReconciliationFixture(t, "stop", true)
	const orphanTool = "b59b9350-26b9-4a4d-a755-7d02dede6715"
	state.Tools = map[string]bool{orphanTool: true}

	// Without a settled record in MCode's SQLite DB, pending tools must still block settlement.
	if _, settled, err := s.ReconcileStatus(spec.Key, status, &state, path); err != nil || settled {
		t.Fatalf("unobserved pending tool settled prematurely: settled=%t err=%v", settled, err)
	}

	// Record the aborted PTC child bash tool in local_runtime_message_rows (status "3" + result data).
	dbPath := filepath.Join(state.Binding.ProviderHome, "v2", "sqlite", "runtime-state.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	rowJSON, err := json.Marshal(map[string]any{
		"role":    "assistant",
		"turn_id": state.TurnID,
		"tool_calls": []map[string]any{{
			"tool_name":             "bash",
			"tool_call_id":          orphanTool,
			"tool_call_status":      "3",
			"tool_call_result_data": `{"content":[{"type":"text","text":"Command aborted"}]}`,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO local_runtime_message_rows(session_id,turn_id,role,data_json) VALUES(?,?,?,?)`,
		state.Binding.ProviderID, state.TurnID, "assistant", string(rowJSON)); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	result, settled, err := s.ReconcileStatus(spec.Key, status, &state, path)
	if err != nil || !settled {
		t.Fatalf("expected settled PTC orphan tool to reconcile: settled=%t err=%v", settled, err)
	}
	if result.State != "succeeded" || len(state.Tools) != 0 || state.State != "idle" {
		t.Fatalf("unexpected settled state: result=%+v state=%+v", result, state)
	}
}

func TestMCodeReconciliationRecoversPastedPromptMismatchTurn(t *testing.T) {
	s, spec, status, state, path := mcodeReconciliationFixture(t, "stop", true)
	dir := filepath.Dir(path)
	followupKey := "mcode-reconcile-pasted-followup"
	followupSpec := record.Spec{Key: followupKey, Executor: "mcode", Persistent: true, Prompt: "Long follow-up pasted as attachment"}
	if err := journal.Write(filepath.Join(dir, "spec.json"), followupSpec); err != nil {
		t.Fatal(err)
	}
	expectedPrompt := record.SessionPrompt(dir, followupSpec)

	assetDir := filepath.Join(state.Binding.ProviderHome, "v2", "assets", "2026", "12", "17")
	if err := os.MkdirAll(assetDir, 0775); err != nil {
		t.Fatal(err)
	}
	assetFile := filepath.Join(assetDir, "17-45-50-asset-pasted-text.txt")
	if err := os.WriteFile(assetFile, []byte(expectedPrompt), 0600); err != nil {
		t.Fatal(err)
	}

	followupTurn := "turn_pasted_reconcile"
	rowJSON, err := json.Marshal(map[string]any{
		"msg_id":      "msg-user-pasted",
		"role":        "user",
		"msg_content": "",
		"turnId":      followupTurn,
		"attachments": []map[string]any{{
			"meta":  map[string]any{"attachmentType": "file", "fileName": "pasted-text.txt"},
			"local": map[string]any{"filePath": assetFile},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(state.Binding.ProviderHome, "v2", "sqlite", "runtime-state.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO local_runtime_turn_ingress VALUES(?, ?, 10, 'completed', 500)`, state.Binding.ProviderID, followupTurn); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO local_runtime_message_rows(session_id,turn_id,role,data_json) VALUES(?,?,?,?)`,
		state.Binding.ProviderID, followupTurn, "user", string(rowJSON)); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	sess, err := provider.Lookup(state.Binding.ProviderHome, state.Binding.ProviderID)
	if err != nil {
		t.Fatal(err)
	}
	transcriptPath := filepath.Join(state.Binding.ProviderHome, "v2", "sessions", sess.History, "messages.jsonl")
	f, err := os.OpenFile(transcriptPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"turn_id":"` + followupTurn + `","message":{"role":"user","content":[]}}` + "\n" +
		`{"turn_id":"` + followupTurn + `","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"Follow-up completed cleanly."}]}}` + "\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}

	// Non-adjacent previous turn must not match due to admission-order check.
	state.State = "unknown"
	state.UnknownReason = "SESSION_PROMPT_MISMATCH"
	state.LaunchKey = followupKey
	_ = spec
	if _, settled, err := s.ReconcileStatus(followupKey, status, &state, path); err != nil || settled {
		t.Fatalf("non-adjacent turn must not reconcile: settled=%t err=%v", settled, err)
	}

	// Simulate UserPromptSubmit having marked SESSION_PROMPT_MISMATCH after the immediately preceding turn.
	state.TurnID = repeatedTurn
	result, settled, err := s.ReconcileStatus(followupKey, status, &state, path)
	if err != nil || !settled {
		t.Fatalf("expected pasted follow-up to reconcile from SESSION_PROMPT_MISMATCH: settled=%t err=%v", settled, err)
	}
	if result.State != "succeeded" || result.Result == nil || result.Result.Summary != "Follow-up completed cleanly." ||
		state.State != "idle" || state.TurnID != followupTurn || state.PromptHash != record.Hash(expectedPrompt) {
		t.Fatalf("unexpected reconciled pasted follow-up state: result=%+v state=%+v", result, state)
	}
}
