package agentexecution

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

type stubResidentTUIAdapter struct {
	kind                 string
	supported            bool
	homeEnvKey           string
	homeDefaultDir       string
	allowModelChange     bool
	recoveryValid        bool
	recoveryChecks       []RecoveryTranscriptCheck
	tailResult           record.TranscriptTail
	tailErr              error
	reconcileCalls       int
	reconcileStatusReply Status
}

func (a *stubResidentTUIAdapter) Kind() string              { return a.kind }
func (a *stubResidentTUIAdapter) SupportsResidentTUI() bool { return a.supported }
func (a *stubResidentTUIAdapter) HomeProfile() (string, string) {
	return a.homeEnvKey, a.homeDefaultDir
}

func (a *stubResidentTUIAdapter) HookConfig(executable string) (map[string]any, error) {
	return map[string]any{"executor": a.kind, "command": executable + " stub-hook"}, nil
}

func (a *stubResidentTUIAdapter) PrepareInteractive(_ runtime.Runtime, ac spawn.AgentConfig) (spawn.AgentConfig, bool, error) {
	return ac, true, nil
}

func (a *stubResidentTUIAdapter) BuildLaunch(_ spawn.AgentConfig, promptFile string) string {
	return a.kind + " launch " + promptFile
}

func (a *stubResidentTUIAdapter) BuildResume(_ spawn.AgentConfig, conversation, promptFile string) string {
	return a.kind + " resume " + conversation + " " + promptFile
}

func (a *stubResidentTUIAdapter) NormalizeEvent(event SessionEvent) (SessionEvent, bool, bool) {
	if event.Type == "stub-turn-done" {
		event.ProviderID, event.TurnID = event.ThreadID, event.NotificationTurn
		return event, true, false
	}
	return event, false, false
}

func (a *stubResidentTUIAdapter) PromptHash(prompt, _ string) string { return record.Hash(prompt) }
func (a *stubResidentTUIAdapter) StrictInitialBinding() bool         { return false }
func (a *stubResidentTUIAdapter) AllowsRecoveryModelChange() bool    { return a.allowModelChange }

func (a *stubResidentTUIAdapter) VerifyRecoveryTranscript(_ Service, check RecoveryTranscriptCheck) bool {
	a.recoveryChecks = append(a.recoveryChecks, check)
	return a.recoveryValid
}

func (a *stubResidentTUIAdapter) StoppedTranscriptTail(_ SessionBinding) (record.TranscriptTail, error) {
	return a.tailResult, a.tailErr
}

func (a *stubResidentTUIAdapter) ReconcileStatus(_ Service, _ string, status Status, _ *record.Lifecycle, _ string) (Status, bool, error) {
	return status, false, nil
}

func (a *stubResidentTUIAdapter) ReconcileSession(_ context.Context, _ Service, req SessionReconciliationRequest) (Status, error) {
	a.reconcileCalls++
	if a.reconcileStatusReply.Result != nil {
		return a.reconcileStatusReply, nil
	}
	stopped := true
	result := Result{State: "succeeded", Summary: "reconciled by " + a.kind, FinishedMS: time.Now().UnixMilli(), InputStopped: &stopped, OutcomeKnown: &stopped}
	if err := journal.Write(filepath.Join(req.Dir, "result.json"), result); err != nil {
		return Status{}, err
	}
	req.State.State, req.State.UnknownReason, req.State.LaunchKey, req.State.CompletedKey = "idle", "", "", req.Key
	if err := journal.Write(req.StatePath, *req.State); err != nil {
		return Status{}, err
	}
	req.Receipt.State = "succeeded"
	return Status{Receipt: req.Receipt, Result: &result}, nil
}

func registerResidentTUIAdapterForTest(t *testing.T, adapter ResidentTUIAdapter) {
	t.Helper()
	kind := adapter.Kind()
	residentTUIAdaptersMu.Lock()
	previous, hadPrevious := residentTUIAdapters[kind]
	residentTUIAdapters[kind] = adapter
	residentTUIAdaptersMu.Unlock()
	t.Cleanup(func() {
		residentTUIAdaptersMu.Lock()
		if hadPrevious {
			residentTUIAdapters[kind] = previous
		} else {
			delete(residentTUIAdapters, kind)
		}
		residentTUIAdaptersMu.Unlock()
	})
}

func fakePaneService(t *testing.T) (Service, SessionBinding) {
	t.Helper()
	s := testService(t)
	directory := t.TempDir()
	binding := SessionBinding{
		Name: "2026-1209-1540-0001", ID: "2026-1209-1540-0001", TmuxID: "$1",
		Created: "1792200000", Server: "fixture-server", Pane: "%3",
		PID: os.Getpid(), Directory: directory,
	}
	binding.HostProof, binding.DirectoryProof = sessionHostProof(), sessionDirectoryProof(directory)
	identity := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%d\t%s\n", binding.Name, binding.TmuxID, binding.Created, binding.Server, binding.Pane, binding.PID, binding.Directory)
	if err := os.WriteFile(filepath.Join(s.Runtime.DataDir, "identity"), []byte(identity), 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(s.Runtime.DataDir, "tmux")
	script := `#!/bin/sh
root=` + quote(s.Runtime.DataDir) + `
case "$1" in
 list-sessions) printf '$1\t1792200000\t2026-1209-1540-0001\tlabel\n' ;;
 list-panes|display-message) cat "$root/identity" ;;
 capture-pane) printf '%s\n' '────' '❯' '────' ;;
 load-buffer) cat > "$root/prompt" ;;
 paste-buffer|send-keys|delete-buffer) exit 0 ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s.Runtime.TmuxBin = bin
	return s, binding
}

func TestResidentTUIAdapterRegistryLookupAndRejection(t *testing.T) {
	kinds := ResidentTUIAdapterKinds()
	for _, want := range []string{"claude", "codex"} {
		if !slices.Contains(kinds, want) {
			t.Fatalf("ResidentTUIAdapterKinds()=%v missing %q", kinds, want)
		}
		adapter, ok := residentTUIAdapter(want)
		if !ok || adapter.Kind() != want || !adapter.SupportsResidentTUI() {
			t.Fatalf("residentTUIAdapter(%q)=%v,%v", want, adapter, ok)
		}
	}

	// Optional capabilities stay scoped to adapters that actually support them.
	claudeAdapter, _ := residentTUIAdapter("claude")
	codexAdapter, _ := residentTUIAdapter("codex")
	if _, ok := claudeAdapter.(ModelControllableAdapter); !ok {
		t.Fatal("claude adapter must implement ModelControllableAdapter")
	}
	if _, ok := claudeAdapter.(DirectIdleObserver); !ok {
		t.Fatal("claude adapter must implement DirectIdleObserver")
	}
	if _, ok := codexAdapter.(ModelControllableAdapter); ok {
		t.Fatal("codex adapter must not implement ModelControllableAdapter")
	}
	if _, ok := codexAdapter.(InitialLaunchController); !ok {
		t.Fatal("codex adapter must implement InitialLaunchController")
	}

	s := testService(t)
	for _, invalid := range []string{"", "unknown", "Claude", "CODEX"} {
		if _, ok := residentTUIAdapter(invalid); ok {
			t.Fatalf("unexpected adapter lookup success for %q", invalid)
		}
		if _, err := HookConfiguration("/usr/local/bin/roami", invalid); err == nil || err.Error() != "SESSION_COMPLETION_ADAPTER_UNAVAILABLE" {
			t.Fatalf("HookConfiguration(%q) err=%v", invalid, err)
		}
		if err := s.ObserveSessionEvent(context.Background(), invalid, "%1", SessionEvent{}); err == nil || err.Error() != "INVALID_EXECUTOR" {
			t.Fatalf("ObserveSessionEvent(%q) err=%v", invalid, err)
		}
	}

	disabled := &stubResidentTUIAdapter{kind: "disabled-tui", supported: false}
	registerResidentTUIAdapterForTest(t, disabled)
	if _, ok := residentTUIAdapter("disabled-tui"); ok {
		t.Fatal("adapter with SupportsResidentTUI()=false must not resolve")
	}
}

func TestResidentTUIAdapterHookConfigPreservesStableSymlink(t *testing.T) {
	root := t.TempDir()
	releaseBin := filepath.Join(root, "releases", "2026-1209", "bin")
	if err := os.MkdirAll(releaseBin, 0700); err != nil {
		t.Fatal(err)
	}
	releaseExe := filepath.Join(releaseBin, "roami")
	if err := os.WriteFile(releaseExe, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "releases", "2026-1209"), filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	stableExe := filepath.Join(root, "current", "bin", "roami")

	for _, kind := range []string{"claude", "codex"} {
		cfg, err := HookConfiguration(releaseExe, kind)
		if err != nil {
			t.Fatalf("HookConfiguration(%s): %v", kind, err)
		}
		raw := fmt.Sprint(cfg)
		if !strings.Contains(raw, stableExe) {
			t.Fatalf("%s hook config did not resolve stable symlink %q: %s", kind, stableExe, raw)
		}
	}
}

func TestStubResidentTUIAdapterObserveEventNativeContextGateAndReconcile(t *testing.T) {
	s, binding := fakePaneService(t)
	stub := &stubResidentTUIAdapter{
		kind:           "stub-tui",
		supported:      true,
		homeEnvKey:     "STUB_TUI_HOME",
		homeDefaultDir: ".stub-tui",
	}
	registerResidentTUIAdapterForTest(t, stub)

	cfg, err := HookConfiguration("/bin/roami", "stub-tui")
	if err != nil || cfg["executor"] != "stub-tui" {
		t.Fatalf("HookConfiguration(stub-tui)=%v %v", cfg, err)
	}
	home := t.TempDir()
	t.Setenv("STUB_TUI_HOME", home)
	if got := providerHome("stub-tui"); got != home {
		t.Fatalf("providerHome(stub-tui)=%q want %q", got, home)
	}
	if got := stub.BuildLaunch(spawn.AgentConfig{}, "/tmp/p.txt"); got != "stub-tui launch /tmp/p.txt" {
		t.Fatalf("BuildLaunch=%q", got)
	}
	if got := stub.BuildResume(spawn.AgentConfig{}, "conv-1", "/tmp/p.txt"); got != "stub-tui resume conv-1 /tmp/p.txt" {
		t.Fatalf("BuildResume=%q", got)
	}

	// Drive ObserveSessionEvent through UserPromptSubmit -> PreToolUse -> PostToolUse -> stub completion.
	if err := s.ObserveSessionEvent(context.Background(), "stub-tui", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: fixture.CompletionThread, TurnID: "turn-1", Prompt: "hello stub",
	}); err != nil {
		t.Fatalf("UserPromptSubmit: %v", err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "stub-tui", binding.Pane, SessionEvent{
		Hook: "PreToolUse", ProviderID: fixture.CompletionThread, TurnID: "turn-1", ToolID: "tool-1",
	}); err != nil {
		t.Fatalf("PreToolUse: %v", err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "stub-tui", binding.Pane, SessionEvent{
		Hook: "PostToolUse", ProviderID: fixture.CompletionThread, TurnID: "turn-1", ToolID: "tool-1",
	}); err != nil {
		t.Fatalf("PostToolUse: %v", err)
	}

	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.Executor != "stub-tui" || state.State != "busy" || state.Binding.ProviderID != fixture.CompletionThread || state.TurnID != "turn-1" || len(state.Tools) != 0 {
		t.Fatalf("unexpected busy lifecycle: %+v", state)
	}

	// CurrentNativeContext accepts the registered stub executor past the provider gate,
	// whereas an unregistered executor is rejected with NATIVE_CONTEXT_PROVIDER_UNSUPPORTED.
	if _, err := s.CurrentNativeContext(binding.Pane, os.Getpid()); err == nil || err.Error() != "NATIVE_EXECUTION_CONTEXT_REQUIRED" {
		t.Fatalf("stub native context without launch key err=%v, want NATIVE_EXECUTION_CONTEXT_REQUIRED", err)
	}
	badState := state
	badState.Executor = "unregistered-tui"
	if err := journal.Write(path, badState); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CurrentNativeContext(binding.Pane, os.Getpid()); err == nil || err.Error() != "NATIVE_CONTEXT_PROVIDER_UNSUPPORTED" {
		t.Fatalf("unregistered native context err=%v, want NATIVE_CONTEXT_PROVIDER_UNSUPPORTED", err)
	}
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}

	if err := s.ObserveSessionEvent(context.Background(), "stub-tui", binding.Pane, SessionEvent{
		Type: "stub-turn-done", ThreadID: fixture.CompletionThread, NotificationTurn: "turn-1", Inputs: []string{"hello stub"}, LastAssistant: "done",
	}); err != nil {
		t.Fatalf("completion event: %v", err)
	}
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.State != "idle" || state.Executor != "stub-tui" {
		t.Fatalf("expected idle lifecycle after stub completion, got: %+v", state)
	}

	// ReconcileSession routes through the stub adapter interface.
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	reconcileKey := "stub-reconcile"
	reconcileDir, _ := s.directory(reconcileKey)
	if err := os.MkdirAll(reconcileDir, 0700); err != nil {
		t.Fatal(err)
	}
	binding.ProviderID = fixture.CompletionThread
	reconcileSpec := Spec{Key: reconcileKey, Executor: "stub-tui", Persistent: true, SessionID: binding.ID, Prompt: "uncertain"}
	reconcileReceipt := Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding}
	if err := journal.Write(filepath.Join(reconcileDir, "spec.json"), reconcileSpec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(reconcileDir, "receipt.json"), reconcileReceipt); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(path, record.Lifecycle{
		Binding: binding, Executor: "stub-tui", State: "unknown", UnknownReason: "SESSION_PROMPT_MISMATCH",
		LaunchKey: reconcileKey, TurnID: "turn-x", Tools: map[string]bool{},
	}); err != nil {
		t.Fatal(err)
	}
	reconciled, err := s.ReconcileSession(context.Background(), reconcileKey)
	if err != nil || stub.reconcileCalls != 1 || reconciled.Result == nil || reconciled.Result.Summary != "reconciled by stub-tui" {
		t.Fatalf("ReconcileSession(stub-tui)=%+v calls=%d err=%v", reconciled, stub.reconcileCalls, err)
	}
}

func TestStubResidentTUIAdapterCurrentNativeContextWithScope(t *testing.T) {
	s, binding := sessionFixture(t)
	stub := &stubResidentTUIAdapter{
		kind:           "stub-scoped",
		supported:      true,
		homeEnvKey:     "STUB_SCOPED_HOME",
		homeDefaultDir: ".stub-scoped",
	}
	registerResidentTUIAdapterForTest(t, stub)

	if err := s.ObserveSessionEvent(context.Background(), "stub-scoped", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: fixture.CompletionThread, TurnID: "seed-1", Prompt: "seed prompt",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "stub-scoped", binding.Pane, SessionEvent{
		Type: "stub-turn-done", ThreadID: fixture.CompletionThread, NotificationTurn: "seed-1", Inputs: []string{"seed prompt"}, LastAssistant: "ready",
	}); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Key: "stub-scoped-key", Executor: "stub-scoped", SessionID: binding.ID, Prompt: "Run stub check", TimeoutSeconds: 30}
	status, err := s.Launch(context.Background(), spec)
	if err != nil || status.Binding == nil || status.Binding.ProviderID != fixture.CompletionThread {
		t.Fatalf("stub continuation launch: %+v %v", status, err)
	}
	promptBytes, err := os.ReadFile(filepath.Join(s.Runtime.DataDir, "prompt"))
	if err != nil {
		t.Fatal(err)
	}
	prompt := string(promptBytes)
	if err := s.ObserveSessionEvent(context.Background(), "stub-scoped", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: fixture.CompletionThread, TurnID: "turn-2", Prompt: prompt,
	}); err != nil {
		t.Fatal(err)
	}
	observed, err := s.CurrentNativeContext(binding.Pane, os.Getpid())
	if err != nil {
		t.Fatalf("CurrentNativeContext(stub-scoped): %v", err)
	}
	if observed.Executor != "stub-scoped" || observed.ProviderConversationID != fixture.CompletionThread || observed.ProviderTurnID != "turn-2" || observed.LaunchKey != spec.Key {
		t.Fatalf("unexpected NativeExecutionContext: %+v", observed)
	}
	if err := s.CheckExecutionPeer(binding.Pane, os.Getpid(), spec.Key); err != nil {
		t.Fatalf("CheckExecutionPeer(stub-scoped): %v", err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "stub-scoped", binding.Pane, SessionEvent{
		Type: "stub-turn-done", ThreadID: fixture.CompletionThread, NotificationTurn: "turn-2", Inputs: []string{prompt}, LastAssistant: "stub complete",
	}); err != nil {
		t.Fatal(err)
	}
	doneStatus, err := s.Status(spec.Key)
	if err != nil || doneStatus.State != "succeeded" || doneStatus.Result == nil || doneStatus.Result.Summary != "stub complete" {
		t.Fatalf("settled status: %+v %v", doneStatus, err)
	}
}

func TestStubResidentTUIAdapterStoppedTranscriptTail(t *testing.T) {
	s := testService(t)
	home := t.TempDir()
	wantTail := record.TranscriptTail{
		SHA256: strings.Repeat("a", 64),
		Start:  0,
		End:    9,
		Text:   "stub tail",
	}
	stub := &stubResidentTUIAdapter{
		kind:       "stub-tail",
		supported:  true,
		tailResult: wantTail,
	}
	registerResidentTUIAdapterForTest(t, stub)

	key := "stub-tail-key"
	dir, err := s.directory(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "spec.json"), Spec{Key: key, Executor: "stub-tail"}); err != nil {
		t.Fatal(err)
	}
	stopped := true
	status := Status{
		Receipt: Receipt{Binding: &SessionBinding{ProviderHome: home, ProviderHomeProof: sessionDirectoryProof(home)}},
		Result:  &Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped},
	}
	got, err := s.StoppedTranscriptTail(key, status)
	if err != nil || got != wantTail {
		t.Fatalf("StoppedTranscriptTail(stub-tail)=%+v %v", got, err)
	}

	// Unregistered executor returns ROLLOVER_TRANSCRIPT_UNAVAILABLE.
	if err := journal.Write(filepath.Join(dir, "spec.json"), Spec{Key: key, Executor: "unknown"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StoppedTranscriptTail(key, status); err == nil || err.Error() != "ROLLOVER_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("StoppedTranscriptTail(unknown) err=%v", err)
	}
}

func TestStubResidentTUIAdapterProviderRecovery(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	s := testService(t)
	workspace, err := s.rememberWorkspace(Workspace{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	stoppedBinding := SessionBinding{
		ID: "old", Name: "old", PID: 1073741824, ProviderID: fixture.CompletionThread,
		Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
		ProviderHome: home, ProviderHomeProof: sessionDirectoryProof(home),
		Scope:     "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope",
		Processes: map[int]string{1073741824: "fixture-token"},
	}
	if !providerStopped(stoppedBinding) {
		t.Skip("saved scope/proc proof unavailable")
	}

	stub := &stubResidentTUIAdapter{
		kind:             "stub-recover",
		supported:        true,
		allowModelChange: false,
		recoveryValid:    true,
	}
	registerResidentTUIAdapterForTest(t, stub)

	prior := Spec{Key: "stub-origin", Executor: "stub-recover", Persistent: true, Directory: workspace.Directory, Model: "m1", Prompt: "origin prompt"}
	dir, _ := s.directory(prior.Key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	stopped := true
	result := Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		t.Fatal(err)
	}
	state := record.Lifecycle{
		Binding: stoppedBinding, Executor: "stub-recover", Model: "m1", Workspace: &workspace,
		State: "idle", CompletedKey: prior.Key, TurnID: "turn-1",
		PromptHash: record.Hash(record.SessionPrompt(dir, prior)), Tools: map[string]bool{},
	}
	source := providerRecoverySource{
		Spec:      prior,
		Receipt:   Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding},
		Lifecycle: state,
	}
	spec := Spec{
		Key: "stub-next", Executor: "stub-recover", Persistent: true,
		SessionID: stoppedBinding.ID, ResumeFrom: prior.Key, ResumeProvider: fixture.CompletionThread, Prompt: "next",
	}

	got, err := s.providerRecovery(context.Background(), spec, source)
	if err != nil || got != workspace {
		t.Fatalf("providerRecovery(stub-recover valid): %+v %v", got, err)
	}
	if len(stub.recoveryChecks) != 1 || stub.recoveryChecks[0].Lifecycle.TurnID != "turn-1" {
		t.Fatalf("recoveryChecks=%+v", stub.recoveryChecks)
	}

	// Disallowed model change is rejected via AllowsRecoveryModelChange().
	changedModel := spec
	changedModel.Model = "m2"
	if _, err := s.providerRecovery(context.Background(), changedModel, source); err == nil || err.Error() != "SESSION_RECOVERY_BINDING_CONFLICT" {
		t.Fatalf("disallowed model change err=%v", err)
	}

	// Enabling model change on the adapter allows the model override.
	stub.allowModelChange = true
	if got, err := s.providerRecovery(context.Background(), changedModel, source); err != nil || got != workspace {
		t.Fatalf("allowed model change: %+v %v", got, err)
	}
	stub.allowModelChange = false

	// Failing transcript proof propagates SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE.
	stub.recoveryValid = false
	if _, err := s.providerRecovery(context.Background(), spec, source); err == nil || err.Error() != "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("invalid transcript err=%v", err)
	}

	// Unregistered executor is rejected with SESSION_RECOVERY_BINDING_CONFLICT.
	unknownSpec := spec
	unknownSpec.Executor = "unknown"
	unknownSource := source
	unknownSource.Spec.Executor = "unknown"
	unknownSource.Lifecycle.Executor = "unknown"
	if _, err := s.providerRecovery(context.Background(), unknownSpec, unknownSource); err == nil || err.Error() != "SESSION_RECOVERY_BINDING_CONFLICT" {
		t.Fatalf("unregistered recovery err=%v", err)
	}
}
