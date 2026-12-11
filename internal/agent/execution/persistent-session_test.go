package agentexecution

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/agents/claude"
	"github.com/ybz21/Roami/internal/memguard"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/terminal"
)

func TestPersistentSessionsRetainContextUntilExplicitClosure(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv required")
	}
	repository, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	recordRuntimeSources(t, repository, "persistent_session_scenario.py")
	if _, err := os.ReadFile(filepath.Join(repository, "agent-runtime", "tests", "persistent_provider.py")); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	binary := filepath.Join(root, "roami")
	build := exec.Command("go", "build", "-o", root+string(os.PathSeparator), "./cmd/roami", "./cmd/roami-term")
	build.Dir = repository
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, output)
	}
	launcher := filepath.Join(repository, "scripts/dev/isolated-roami.sh")
	run := func(t *testing.T, scopeMode string, env ...string) {
		instance := filepath.Join(root, scopeMode)
		t.Cleanup(func() {
			if output, err := exec.Command(launcher, instance, "--stop").CombinedOutput(); err != nil {
				t.Errorf("isolated cleanup: %v %s", err, output)
			}
		})
		command := exec.Command(launcher, instance, "uv", "run", "--frozen", "--directory", filepath.Join(repository, "agent-runtime"), "python", "tests/persistent_session_scenario.py", binary, instance, scopeMode)
		command.Dir = repository
		command.Env = append(os.Environ(), "ROAMI_TERM_BIN="+filepath.Join(root, "roami-term"))
		command.Env = append(command.Env, env...)
		output, err := command.CombinedOutput()
		if err != nil || !strings.Contains(string(output), "persistent session scenario passed") {
			t.Fatalf("persistent context: %v\n%s", err, output)
		}
		t.Log(strings.TrimSpace(string(output)))
	}
	t.Run("unavailable-scope", func(t *testing.T) {
		run(t, "unavailable", memguard.EnvMax+"=off")
	})
	t.Run("verified-scope", func(t *testing.T) {
		if !terminal.NewBackendWithMemoryGuard(os.Getenv).Capabilities().MemoryLimit {
			t.Skip("native pane scopes are unavailable on this runner")
		}
		run(t, "verified")
	})
}

func preparedNativePane(t *testing.T) (Service, SessionBinding) {
	t.Helper()
	s := testService(t)
	root := s.Runtime.DataDir
	binary := filepath.Join(t.TempDir(), "roami-term")
	build := exec.Command("go", "build", "-o", binary, "./cmd/roami-term")
	build.Dir = "../../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build terminal fixture: %v %s", err, out)
	}
	launcher := "../../../scripts/dev/isolated-roami.sh"
	if out, err := exec.Command(launcher, root, "true").CombinedOutput(); err != nil {
		t.Fatalf("initialize isolated fixture: %v %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command(launcher, root, "--stop").CombinedOutput(); err != nil {
			t.Errorf("isolated cleanup: %v %s", err, out)
		}
	})
	s.Terminal = sessionipc.NewManager(root, binary, "")
	t.Cleanup(s.Terminal.Close)
	ctx := context.Background()
	router, err := s.Terminal.Router(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := router.Create(ctx, sessionbackend.CreateSpec{Dir: t.TempDir(), Exe: "/bin/sleep", Args: []string{"60"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = router.Close(ctx, ref.SessionID) })
	binding, err := s.paneBinding(ref.SessionID, false)
	if err != nil {
		t.Fatal(err)
	}
	binding.ProviderID = "prepared-provider"
	_, binding.Scope, binding.Processes, _ = process.PaneSnapshot(binding.PID)
	return s, binding
}

func replacePaneWorkspace(t *testing.T, binding SessionBinding) {
	t.Helper()
	if err := os.Remove(binding.Directory); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(binding.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(binding.PID), "cwd"))
	if err != nil || cwd != binding.Directory+" (deleted)" {
		t.Fatalf("pane lost deleted cwd: %s %v", cwd, err)
	}
	if proof := sessionDirectoryProof(binding.Directory); proof == "" || proof == binding.DirectoryProof {
		t.Fatalf("workspace inode was not replaced: %q", proof)
	}
}

func writeSettledSession(t *testing.T, s Service, key string, state record.Lifecycle, result Result) {
	t.Helper()
	dir, err := s.directory(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	binding := state.Binding
	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	for path, value := range map[string]any{
		path:                               state,
		filepath.Join(dir, "spec.json"):    Spec{Key: key, Executor: state.Executor, Model: state.Model, Persistent: true},
		filepath.Join(dir, "receipt.json"): Receipt{Session: binding.ID, Binding: &binding, Workspace: &Workspace{Directory: binding.Directory}},
		filepath.Join(dir, "result.json"):  result,
	} {
		if err := journal.Write(path, value); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCloseSessionAfterWorkspaceReplacement(t *testing.T) {
	s, binding := preparedNativePane(t)
	if binding.Scope == "" {
		t.Skip("live close requires a delegated pane scope")
	}
	const key = "prepared-main"
	known := true
	state := record.Lifecycle{State: "idle", Binding: binding, Executor: "codex", Model: "free", CompletedKey: key}
	writeSettledSession(t, s, key, state, Result{State: "succeeded", InputStopped: &known, OutcomeKnown: &known})
	replacePaneWorkspace(t, binding)
	assertSessionClosed(t, s, key, key, binding)
	if err := s.resolveExecutionSession(binding.ID); err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" {
		t.Fatalf("closed pane is still reachable: %v", err)
	}
}

func TestCloseSessionClaudeModelIdle(t *testing.T) {
	for _, scenario := range []struct {
		name, wantErr    string
		replaceWorkspace bool
	}{
		{name: "proven idle"},
		{name: "workspace replaced", replaceWorkspace: true},
		{name: "missing transcript", wantErr: "SESSION_NOT_IDLE"},
		{name: "later user prompt", wantErr: "SESSION_NOT_IDLE"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, binding := preparedNativePane(t)
			if binding.Scope == "" && scenario.name != "missing transcript" {
				t.Skip("Claude model idle proof requires a delegated pane scope")
			}
			binding.ProviderID = fixture.ReportProviderID
			binding.ProviderHome = t.TempDir()
			binding.ProviderHomeProof = sessionDirectoryProof(binding.ProviderHome)
			const key = "prepared-claude-model-idle"
			const model = "configured-free"
			dir, err := s.directory(key)
			if err != nil {
				t.Fatal(err)
			}
			prompt := record.SessionPrompt(dir, Spec{Key: key, Executor: "claude", Model: model, Persistent: true})
			state := record.Lifecycle{
				State: "unknown", Binding: binding, Executor: "claude", Model: model,
				CompletedKey: key, TurnID: "initial", PromptHash: record.Hash(prompt),
				SelectedModel: &record.ClaudeModelSelection{NativeID: "mapped-model", NativeDisplay: "workbuddy"},
			}
			known := true
			now := time.Now().UTC()
			result := Result{State: "succeeded", Summary: "READY", InputStopped: &known, OutcomeKnown: &known, FinishedMS: now.UnixMilli()}
			writeSettledSession(t, s, key, state, result)

			if scenario.name != "missing transcript" {
				projects := filepath.Join(binding.ProviderHome, "projects", "workspace")
				if err := os.MkdirAll(projects, 0700); err != nil {
					t.Fatal(err)
				}
				line := func(kind, turn, content string, meta bool) map[string]any {
					return map[string]any{
						"type": kind, "promptId": turn, "sessionId": binding.ProviderID, "cwd": binding.Directory,
						"timestamp": now.Add(-time.Second).Format(time.RFC3339Nano), "isMeta": meta,
						"message": map[string]string{"content": content},
					}
				}
				lines := []map[string]any{line("user", state.TurnID, prompt, false), line("assistant", state.TurnID, result.Summary, false)}
				for _, picker := range []string{"picker-first", "picker-second"} {
					lines = append(lines,
						line("user", picker, claude.ClaudeLocalCommandCaveat, true),
						line("user", picker, "<command-name>/model</command-name>\n <command-message>model</command-message>\n <command-args></command-args>", false),
						line("user", picker, "<local-command-stdout>Set model to `workbuddy`</local-command-stdout>", false),
					)
				}
				if scenario.name == "later user prompt" {
					lines = append(lines, line("user", "next", "Start new work", false))
				}
				fixture.WriteReportRecords(t, filepath.Join(projects, binding.ProviderID+".jsonl"), lines)
			}
			if scenario.replaceWorkspace {
				replacePaneWorkspace(t, binding)
				if _, err := s.PreparedSession(key); err == nil || err.Error() != "SESSION_BINDING_UNAVAILABLE" {
					t.Fatalf("prepared session accepted replaced workspace: %v", err)
				}
			}
			if scenario.wantErr != "" {
				if status, err := s.CloseSession(context.Background(), key); err == nil || err.Error() != scenario.wantErr || status.SessionClosed {
					t.Fatalf("close: %+v %v, want %s", status, err, scenario.wantErr)
				}
				if err := s.resolveExecutionSession(binding.ID); err != nil {
					t.Fatalf("live pane became unavailable: %v", err)
				}
				return
			}
			assertSessionClosed(t, s, key, key, binding)
			if err := s.resolveExecutionSession(binding.ID); err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" {
				t.Fatalf("closed pane is still reachable: %v", err)
			}
		})
	}
}

func TestCloseSessionAfterWorkspaceRemoval(t *testing.T) {
	s, binding := preparedNativePane(t)
	if binding.Scope == "" {
		t.Skip("live close requires a delegated pane scope")
	}
	const key = "prepared-main"
	known := true
	state := record.Lifecycle{State: "idle", Binding: binding, Executor: "codex", CompletedKey: key}
	writeSettledSession(t, s, key, state, Result{State: "succeeded", InputStopped: &known, OutcomeKnown: &known})
	if err := os.RemoveAll(binding.Directory); err != nil {
		t.Fatal(err)
	}
	if _, err := s.paneBinding(binding.ID, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ordinary binding accepted the missing directory: %v", err)
	}
	assertSessionClosed(t, s, key, key, binding)
	if err := s.resolveExecutionSession(binding.ID); err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" {
		t.Fatalf("closed pane is still reachable: %v", err)
	}
}

func TestCloseSessionRejectsEndedIdleOnLivePane(t *testing.T) {
	s, binding := preparedNativePane(t)
	const key = "prepared-main"
	known := true
	state := record.Lifecycle{State: "idle", Binding: binding, Executor: "codex", CompletedKey: key, EndedIdle: true}
	for _, lifecycleState := range []string{"idle", "unknown"} {
		t.Run(lifecycleState, func(t *testing.T) {
			state := state
			state.State = lifecycleState
			if state.State == "unknown" {
				state.UnknownReason = "SESSION_INTERRUPTED"
			}
			writeSettledSession(t, s, key, state, Result{State: "succeeded", InputStopped: &known, OutcomeKnown: &known})
			if status, err := s.CloseSession(context.Background(), key); err == nil || err.Error() != "SESSION_NOT_IDLE" {
				t.Fatalf("live ended-idle close: %+v %v", status, err)
			}
			if err := s.resolveExecutionSession(binding.ID); err != nil {
				t.Fatalf("live pane became unavailable: %v", err)
			}
		})
	}
}

func TestCloseSessionRequiresSettledLifecycleAndExitedProvider(t *testing.T) {
	for _, scenario := range []struct{ name, wantErr string }{
		{"prepared launch", ""},
		{"latest turn", ""},
		{"ended idle", ""},
		{"ended idle with conflicting reason", "SESSION_NOT_IDLE"},
		{"unknown lifecycle", "SESSION_NOT_IDLE"},
		{"provider conflict", "SESSION_NOT_IDLE"},
		{"pending model selection", "SESSION_NOT_IDLE"},
		{"latest result missing", "SESSION_PREPARATION_UNCONFIRMED"},
		{"latest input not stopped", "SESSION_PREPARATION_UNCONFIRMED"},
		{"latest outcome unknown", "SESSION_PREPARATION_UNCONFIRMED"},
		{"no completed key", "SESSION_PREPARATION_UNCONFIRMED"},
		{"process tracked only in lifecycle still alive", "SESSION_NOT_IDLE"},
		{"mismatched resource", "SESSION_BINDING_CONFLICT"},
		{"mismatched PID", "SESSION_BINDING_CONFLICT"},
		{"mismatched directory", "SESSION_BINDING_CONFLICT"},
		{"mismatched provider", "SESSION_BINDING_CONFLICT"},
		{"mismatched host", "SESSION_BINDING_CONFLICT"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, key, receipt := missingExecutionFixture(t)
			binding := *receipt.Binding
			binding.HostProof = sessionHostProof()
			binding.DirectoryProof = sessionDirectoryProof(binding.Directory)
			state := record.Lifecycle{State: "idle", Executor: "codex", Model: "free", CompletedKey: "latest-turn"}
			known, unknown := true, false
			origin := Result{State: "succeeded", InputStopped: &known, OutcomeKnown: &known}
			latest := Result{State: "cancelled", InputStopped: &known, OutcomeKnown: &known}
			switch scenario.name {
			case "prepared launch":
				state.CompletedKey = key
			case "ended idle":
				state.State, state.EndedIdle, state.UnknownReason = "unknown", true, "SESSION_INTERRUPTED"
			case "ended idle with conflicting reason":
				state.State, state.EndedIdle, state.UnknownReason = "unknown", true, "SESSION_COMPLETION_MISMATCH"
			case "no completed key":
				state.CompletedKey = ""
			case "unknown lifecycle":
				state.UnknownReason = "SESSION_COMPLETION_MISMATCH"
			case "provider conflict":
				state.ProviderConflict = &record.ProviderConflict{}
			case "pending model selection":
				state.ModelSelection = &record.ClaudeModelIntent{}
			case "latest input not stopped":
				latest.InputStopped = &unknown
			case "latest outcome unknown":
				latest.OutcomeKnown = nil
			}
			state.Binding = binding
			if state.CompletedKey != "" && state.CompletedKey != key && scenario.name != "latest result missing" {
				writeSettledSession(t, s, state.CompletedKey, state, latest)
			}
			writeSettledSession(t, s, key, state, origin)
			switch scenario.name {
			case "process tracked only in lifecycle still alive":
				state.Binding.Processes[os.Getpid()] = process.Token(os.Getpid())
			case "mismatched resource":
				state.Binding.Pane = "%4"
			case "mismatched PID":
				state.Binding.PID++
			case "mismatched directory":
				state.Binding.Directory = t.TempDir()
			case "mismatched provider":
				state.Binding.ProviderID = "another-provider"
			case "mismatched host":
				state.Binding.HostProof = "another-host"
			}
			path, err := s.lifecycleFile(binding)
			if err != nil {
				t.Fatal(err)
			}
			if err := journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			if scenario.wantErr == "" {
				assertSessionClosed(t, s, key, state.CompletedKey, binding)
				return
			}
			if status, err := s.CloseSession(context.Background(), key); err == nil || err.Error() != scenario.wantErr {
				t.Fatalf("close: %+v %v, want %s", status, err, scenario.wantErr)
			}
			status, err := s.Status(key)
			if err != nil || status.SessionClosed || status.ClosedCompletedKey != "" {
				t.Fatalf("unconfirmed closure was recorded: %+v %v", status, err)
			}
		})
	}
}

func TestSessionClosureRejectsInvalidSeal(t *testing.T) {
	for _, content := range []string{`{}`, `{"state":"idle","sessionClosed":true,"closedCompletedKey":"forged"}`, `{`} {
		t.Run(content, func(t *testing.T) {
			s := testService(t)
			const key = "prepared-main"
			state := record.Lifecycle{Binding: SessionBinding{ProviderID: "provider"}}
			writeSettledSession(t, s, key, state, Result{State: "succeeded"})
			dir, _ := s.directory(key)
			if err := os.WriteFile(filepath.Join(dir, "closed.json"), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			status, statusErr := s.Status(key)
			if status.SessionClosed || status.ClosedCompletedKey != "" {
				t.Fatalf("invalid seal reported closure: %+v", status)
			}
			closed, closeErr := s.CloseSession(context.Background(), key)
			if closed.SessionClosed || closeErr == nil {
				t.Fatalf("invalid seal accepted: %+v %v", closed, closeErr)
			}
			if json.Valid([]byte(content)) {
				if statusErr != nil || closeErr.Error() != "SESSION_LIFECYCLE_UNAVAILABLE" {
					t.Fatalf("non-closed seal: status error %v, close error %v", statusErr, closeErr)
				}
			} else {
				var syntaxErr *json.SyntaxError
				if !errors.As(statusErr, &syntaxErr) || !errors.As(closeErr, &syntaxErr) {
					t.Fatalf("invalid JSON error was lost: status error %v, close error %v", statusErr, closeErr)
				}
			}
		})
	}
}

func assertSessionClosed(t *testing.T, s Service, key, completedKey string, binding SessionBinding) {
	t.Helper()
	for range 2 {
		closed, err := s.CloseSession(context.Background(), key)
		if err != nil || closed.State != "closed" || !closed.SessionClosed || closed.ClosedCompletedKey != completedKey {
			t.Fatalf("close: %+v %v", closed, err)
		}
	}
	var seal Status
	path := filepath.Join(s.Runtime.DataDir, "agents", "closed-sessions", binding.ResourceID()+".json")
	if err := journal.Read(path, &seal); err != nil || seal.State != "closed" || !seal.SessionClosed || seal.ClosedCompletedKey != completedKey {
		t.Fatalf("resource seal: %+v %v", seal, err)
	}
	status, err := s.Status(key)
	if err != nil || status.State != "succeeded" || status.Result == nil || status.Result.State != "succeeded" ||
		!status.SessionClosed || status.ClosedCompletedKey != completedKey {
		t.Fatalf("status: %+v %v", status, err)
	}
}
