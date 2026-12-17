package agentexecution

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/agent/mcode"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/spawn"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
	corestorage "github.com/ybz21/Roami/internal/storage"
	_ "modernc.org/sqlite"
)

const mcodeTestID = "mvs_021813f393244ed09bfa34fc8eeac235"

func TestMCodeResidentTUIContract(t *testing.T) {
	adapter, ok := residentTUIAdapter("mcode")
	if !ok || !adapter.StrictInitialBinding() {
		t.Fatal("missing strict resident adapter")
	}
	if _, ok := adapter.(ForeignCompletionExemptor); ok {
		t.Fatal("MCode must not exempt foreign completion")
	}
	for _, id := range []string{"../" + mcodeTestID, mcodeTestID + ";", mcodeTestID + "*", "/" + mcodeTestID, ""} {
		if adapter.ValidConversationID(id) {
			t.Errorf("accepted %q", id)
		}
	}
	if !adapter.ValidConversationID(mcodeTestID) {
		t.Fatal("rejected the real session format")
	}
	args, clear, ok := agentlifecycle.ResumeInteractiveArgs("mcode", mcodeTestID)
	if !ok || !clear || len(args) != 2 || args[0] != "--session" || args[1] != mcodeTestID {
		t.Fatalf("resume flags: %q, %v, %v", args, clear, ok)
	}
	_, completed, ignored := adapter.NormalizeEvent(SessionEvent{Hook: "Stop", ProviderID: mcodeTestID, TurnID: "turn_mxgaujhw_tey21k", StopAssistant: "reply"})
	if completed || ignored {
		t.Fatal("Stop cannot prove completion")
	}
	decoded, _, _ := adapter.NormalizeEvent(SessionEvent{Hook: "UserPromptSubmit", ProviderID: mcodeTestID, TurnID: "turn_bad/format"})
	if decoded.TurnID != "" {
		t.Fatal("invalid turn identity was retained")
	}
}

func TestMCodeForeignStopInvalidatesState(t *testing.T) {
	service, binding := fakePaneService(t)
	binding.ProviderID = mcodeTestID
	path, err := service.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	const foreign = "mvs_521813f393244ed09bfa34fc8eeac235"
	state := record.Lifecycle{
		Executor: "mcode", Binding: binding, State: "busy", LaunchKey: "local-turn",
		TurnID: "turn_mxgaujhw_tey21k",
	}
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}
	err = service.ObserveSessionEvent(context.Background(), "mcode", binding.Pane, SessionEvent{
		Hook: "Stop", ProviderID: foreign, TurnID: "turn_mxgaujhw_foreign", StopAssistant: "foreign output",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.State != "unknown" || state.UnknownReason != "SESSION_PROVIDER_CHANGED" || state.ProviderConflict == nil ||
		state.ProviderConflict.ProviderID != foreign || state.Binding.ProviderID != mcodeTestID {
		t.Fatalf("foreign Stop did not fence the original turn: %+v", state)
	}
}

func TestMCodePreparerFailsClosedWhenMissingBinary(t *testing.T) {
	path := t.TempDir()
	_, env, supported, err := agentlifecycle.PrepareInteractiveConfig(context.Background(), "mcode", agentlifecycle.SessionOptions{
		Binary: path + "/missing", Executable: path + "/roami", Directory: path, DataDir: path,
	})
	if !supported || err == nil || env != nil {
		t.Fatalf("unsupported installation returned profile: %v %v %v", env, supported, err)
	}
}

func TestMCodeValidatesModelFormat(t *testing.T) {
	for _, bad := range []string{"8262b57d-14d7-46c6-a394-97ecdd0c0d21", "free", "/model", "provider/", "custom_provider:/model"} {
		if validMCodeModelFlag(bad) {
			t.Fatalf("accepted invalid mcode model %q", bad)
		}
	}
	for _, good := range []string{
		"minimax/MiniMax-M3",
		"custom_provider:roami_abc/roami.gateway/local/node/gateway/pool/workbuddy/123",
	} {
		if !validMCodeModelFlag(good) {
			t.Fatalf("rejected valid mcode model %q", good)
		}
	}
	adapter := mcodeResidentTUIAdapter{}
	ac := spawn.DefaultAgentConfig(t.TempDir())
	ac.Kind, ac.Interactive, ac.Model = "mcode", true, "8262b57d-14d7-46c6-a394-97ecdd0c0d21"
	if err := adapter.ValidateLaunchConfig(ac, ""); err == nil {
		t.Fatal("expected ValidateLaunchConfig to fail")
	}
}

func TestMCodeNativeModelIDResolvesGatewayPoolUUID(t *testing.T) {
	s := testService(t)
	mcodeHome := t.TempDir()
	if err := os.Chmod(mcodeHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(mcode.DataDirEnv, mcodeHome)
	const (
		poolID      = "8262b57d-14d7-46c6-a394-97ecdd0c0d21"
		publishedID = "roami.gateway/local/test/gateway/pool/workbuddy/674a46764e54f343"
		baseURL     = "http://127.0.0.1:41155/v1"
	)
	store := agentproviders.NewStore(s.Runtime.DataDir)
	apiKey := "test-key"
	view, err := store.View(context.Background(), "mcode")
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.Save(context.Background(), "mcode", "", agentproviders.ProfileInput{
		Name: "Roami Gateway", BaseURL: baseURL, Model: publishedID, Protocol: "openai-completions",
		AuthMode: "api_key", APIKey: &apiKey, Models: []agentproviders.ModelOption{{ID: publishedID, Name: "workbuddy"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	applied, err := store.Apply(context.Background(), "mcode", created.ID, view.Revision)
	if err != nil {
		t.Fatal(err)
	}

	storagePaths, err := corestorage.ResolvePaths(s.Runtime.HomeDir, s.Runtime.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storagePaths.Ensure(); err != nil {
		t.Fatal(err)
	}
	paths, err := agentruntime.Resolve(storagePaths.Home, storagePaths.Data)
	if err != nil {
		t.Fatal(err)
	}
	socket := httpapi.Socket(paths.Socket)
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0600); err != nil {
		ln.Close()
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"baseUrl":           baseURL,
				"publishedModelIds": map[string]string{poolID: publishedID},
			},
		})
	})}
	go srv.Serve(ln)
	defer srv.Close()

	got := s.nativeModelID(context.Background(), "mcode", poolID)
	want := "custom_provider:roami_" + applied.ActiveID + "/" + publishedID
	if got != want {
		t.Fatalf("nativeModelID(mcode, %q) = %q, want %q", poolID, got, want)
	}
	if direct := s.nativeModelID(context.Background(), "mcode", "minimax/MiniMax-M3"); direct != "minimax/MiniMax-M3" {
		t.Fatalf("native mcode model rewritten: %q", direct)
	}
}

func seedMCodePromptSQLite(t *testing.T, home, dir, prompt string, createdMS int64) {
	t.Helper()
	dbPath := filepath.Join(home, "v2", "sqlite", "runtime-state.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TABLE local_runtime_sessions (session_id TEXT, workspace_dir TEXT, archived INTEGER);
		CREATE TABLE local_runtime_message_rows (id INTEGER PRIMARY KEY, session_id TEXT, role TEXT, created_at_ms INTEGER, data_json TEXT);
	`); err != nil {
		t.Fatal(err)
	}
	if prompt != "" {
		raw, _ := json.Marshal(map[string]string{"msg_content": prompt})
		if _, err := db.Exec(`INSERT INTO local_runtime_sessions VALUES ('mvs_0123456789abcdef0123456789abcdef', ?, 0)`, dir); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO local_runtime_message_rows(session_id, role, created_at_ms, data_json) VALUES ('mvs_0123456789abcdef0123456789abcdef', 'user', ?, ?)`, createdMS, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dbPath, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileMissingUnstartedMCodeInitialLaunch(t *testing.T) {
	s, key, receipt := missingExecutionFixture(t)
	mcodeHome := t.TempDir()
	if err := os.Chmod(mcodeHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(mcode.DataDirEnv, mcodeHome)

	binding := *receipt.Binding
	binding.ProviderID = ""
	binding.HostProof = sessionHostProof()
	binding.DirectoryProof = sessionDirectoryProof(binding.Directory)
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	receipt.Binding = nil
	receipt.State = "launched"
	receipt.Workspace = &workspace

	spec := Spec{Key: key, Executor: "mcode", Directory: binding.Directory, Prompt: "check analytics", Persistent: true, TimeoutSeconds: 120}
	dir, _ := s.directory(key)
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
		t.Fatal(err)
	}
	state := record.Lifecycle{
		Binding: binding, Workspace: &workspace, Executor: "mcode", State: "submitting",
		LaunchKey: key, InitialLaunch: true, Tools: map[string]bool{}, UpdatedMS: time.Now().UnixMilli(),
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}
	release, err := s.claimWorkspace(context.Background(), binding.Directory, key)
	if err != nil {
		t.Fatal(err)
	}
	release()

	// Refuse fail-closed if mcode sqlite recorded the prompt.
	seedMCodePromptSQLite(t, mcodeHome, binding.Directory, record.SessionPrompt(dir, spec), state.UpdatedMS)
	if _, err := s.ReconcileSession(context.Background(), key); err == nil || !strings.Contains(err.Error(), "SESSION_RECONCILIATION_STOP_UNCONFIRMED") {
		t.Fatalf("expected refusal when mcode recorded prompt, got: %v", err)
	}

	// Settle cleanly when mcode has zero matching turns for this launch.
	if err := os.RemoveAll(filepath.Join(mcodeHome, "v2")); err != nil {
		t.Fatal(err)
	}
	settled, err := s.ReconcileSession(context.Background(), key)
	if err != nil || settled.State != "failed" || settled.Result == nil ||
		settled.Result.Summary != "SESSION_INITIAL_LAUNCH_EXITED" ||
		settled.Result.ExecutionStarted == nil || *settled.Result.ExecutionStarted ||
		settled.Result.InputStopped == nil || !*settled.Result.InputStopped ||
		settled.Result.OutcomeKnown == nil || !*settled.Result.OutcomeKnown ||
		len(settled.Result.StopEvidence) != 64 {
		t.Fatalf("unexpected reconciliation result: %+v err=%v", settled, err)
	}
	// Workspace writer is now ready for a subsequent execution.
	nextRelease, err := s.claimWorkspace(context.Background(), binding.Directory, "next-key")
	if err != nil {
		t.Fatalf("workspace still blocked after reconciliation: %v", err)
	}
	nextRelease()
}

func TestLaunchReturnsSessionWorkspaceOccupiedWhenPriorSessionRunning(t *testing.T) {
	s, binding := fakePaneService(t)
	binding.ProviderID = mcodeTestID
	binding.HostProof = sessionHostProof()
	binding.DirectoryProof = sessionDirectoryProof(binding.Directory)
	binding.Processes = map[int]string{binding.PID: process.Token(binding.PID)}
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	priorKey := "prior-running-member"
	priorDir, _ := s.directory(priorKey)
	if err := os.MkdirAll(priorDir, 0700); err != nil {
		t.Fatal(err)
	}
	priorSpec := Spec{Key: priorKey, Executor: "mcode", Directory: binding.Directory, Prompt: "first member", Persistent: true, TimeoutSeconds: 120}
	if err := journal.Write(filepath.Join(priorDir, "spec.json"), priorSpec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(priorDir, "receipt.json"), Receipt{
		Session: binding.ID, State: "running", Workspace: &workspace, Binding: &binding,
		DeadlineMS: time.Now().Add(time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	statePath, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(statePath, record.Lifecycle{
		Binding: binding, Workspace: &workspace, Executor: "mcode", State: "busy",
		LaunchKey: priorKey, TurnID: "turn_abc_123", PromptHash: record.Hash("first member"),
		Tools: map[string]bool{}, UpdatedMS: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	release, err := s.claimWorkspace(context.Background(), binding.Directory, priorKey)
	if err != nil {
		t.Fatal(err)
	}
	release()

	binDir := t.TempDir()
	fakeBin := filepath.Join(binDir, "mcode")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	nextKey := "second-concurrent-member"
	_, err = s.Launch(context.Background(), Spec{
		Key: nextKey, Executor: "mcode", Directory: binding.Directory,
		Prompt: "second member", Persistent: true, TimeoutSeconds: 120,
	})
	if err == nil || err.Error() != "SESSION_WORKSPACE_OCCUPIED" {
		t.Fatalf("expected SESSION_WORKSPACE_OCCUPIED, got %v", err)
	}
	nextDir, _ := s.directory(nextKey)
	if _, statErr := os.Stat(filepath.Join(nextDir, "spec.json")); !os.IsNotExist(statErr) {
		t.Fatal("deferred launch should not have journaled spec.json")
	}
}
