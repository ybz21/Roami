package agentexecution

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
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
	validConvID          func(string) bool
	hasLifecycleHooks    bool
	prepareErr           error
	prepareCalls         int
	buildLaunchCmd       func(spawn.AgentConfig, string) string
	buildResumeCmd       func(spawn.AgentConfig, string, string) string
	onSupportsCheck      func()
}

func (a *stubResidentTUIAdapter) Kind() string { return a.kind }

func (a *stubResidentTUIAdapter) SupportsResidentTUI() bool {
	if a.onSupportsCheck != nil {
		a.onSupportsCheck()
	}
	return a.supported
}

func (a *stubResidentTUIAdapter) HomeProfile() (string, string) {
	return a.homeEnvKey, a.homeDefaultDir
}

func (a *stubResidentTUIAdapter) HookConfig(executable string) (map[string]any, error) {
	return map[string]any{"executor": a.kind, "command": executable + " stub-hook"}, nil
}

func (a *stubResidentTUIAdapter) PrepareInteractive(_ runtime.Runtime, ac spawn.AgentConfig) (spawn.AgentConfig, bool, error) {
	a.prepareCalls++
	if a.prepareErr != nil {
		return ac, false, a.prepareErr
	}
	return ac, a.hasLifecycleHooks, nil
}

func (a *stubResidentTUIAdapter) BuildLaunch(ac spawn.AgentConfig, promptFile string) string {
	if a.buildLaunchCmd != nil {
		return a.buildLaunchCmd(ac, promptFile)
	}
	return a.kind + " launch " + promptFile
}

func (a *stubResidentTUIAdapter) BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string {
	if a.buildResumeCmd != nil {
		return a.buildResumeCmd(ac, conversation, promptFile)
	}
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

func (a *stubResidentTUIAdapter) ValidConversationID(id string) bool {
	if a.validConvID != nil {
		return a.validConvID(id)
	}
	return record.ConversationID.MatchString(id)
}

func (a *stubResidentTUIAdapter) StrictInitialBinding() bool      { return false }
func (a *stubResidentTUIAdapter) AllowsRecoveryModelChange() bool { return a.allowModelChange }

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

type stubStrictIDAdapter struct {
	*stubResidentTUIAdapter
}

func (a stubStrictIDAdapter) ValidEventConversationID(id string) bool {
	return a.ValidConversationID(id)
}

type stubNativeModelAdapter struct {
	*stubResidentTUIAdapter
	mapped string
}

func (a stubNativeModelAdapter) NativeModelID(_ context.Context, _ Service, model string) string {
	if model == "" {
		return ""
	}
	return a.mapped + ":" + model
}

type stubLaunchConfiguredAdapter struct {
	*stubResidentTUIAdapter
	routeModel string
	routeCalls int
}

func (a *stubLaunchConfiguredAdapter) ValidateLaunch(_ Spec) error { return nil }

func (a *stubLaunchConfiguredAdapter) ValidateRecoveryRoutes(_ context.Context, _ Service, _ Spec, _ SessionBinding) error {
	return nil
}

func (a *stubLaunchConfiguredAdapter) ConfigureLaunchRoutes(_ context.Context, _ Service, _, _ Spec, _ SessionBinding, _ *spawn.AgentConfig) (string, error) {
	a.routeCalls++
	return a.routeModel, nil
}

func (a *stubLaunchConfiguredAdapter) SkipRecoveryPromptHash(_ Result) bool { return false }

func swapResidentTUIAdapterForTest(t *testing.T, adapter ResidentTUIAdapter) {
	t.Helper()
	if isNilResidentTUIAdapter(adapter) {
		t.Fatal("nil adapter passed to swapResidentTUIAdapterForTest")
	}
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

func unregisterResidentTUIAdapterForTest(t *testing.T, kind string) {
	t.Helper()
	t.Cleanup(func() {
		residentTUIAdaptersMu.Lock()
		delete(residentTUIAdapters, kind)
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

func TestResidentTUIAdapterRegistryLookupSafetyAndReentrancy(t *testing.T) {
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

	claudeAdapter, _ := residentTUIAdapter("claude")
	codexAdapter, _ := residentTUIAdapter("codex")
	if _, ok := claudeAdapter.(NativeModelResolver); !ok {
		t.Fatal("claude adapter must implement NativeModelResolver")
	}
	if _, ok := claudeAdapter.(ModelIdleReconciler); !ok {
		t.Fatal("claude adapter must implement ModelIdleReconciler")
	}
	if _, ok := claudeAdapter.(DirectIdleObserver); !ok {
		t.Fatal("claude adapter must implement DirectIdleObserver")
	}
	if _, ok := claudeAdapter.(PreparedRefusalAdapter); !ok {
		t.Fatal("claude adapter must implement PreparedRefusalAdapter")
	}
	if _, ok := claudeAdapter.(ForeignCompletionExemptor); ok {
		t.Fatal("claude adapter must not exempt foreign completions")
	}
	if _, ok := codexAdapter.(NativeModelResolver); ok {
		t.Fatal("codex adapter must not implement NativeModelResolver")
	}
	if _, ok := codexAdapter.(ModelIdleReconciler); ok {
		t.Fatal("codex adapter must not implement ModelIdleReconciler")
	}
	if _, ok := codexAdapter.(InitialLaunchController); !ok {
		t.Fatal("codex adapter must implement InitialLaunchController")
	}
	if _, ok := codexAdapter.(ForeignCompletionExemptor); !ok {
		t.Fatal("codex adapter must implement ForeignCompletionExemptor")
	}

	// Duplicate registration must never silently replace built-in or existing security policies.
	if err := RegisterResidentTUIAdapter(&stubResidentTUIAdapter{kind: "codex", supported: true}); err == nil || !strings.Contains(err.Error(), "RESIDENT_TUI_ADAPTER_ALREADY_REGISTERED") {
		t.Fatalf("duplicate codex registration err=%v", err)
	}
	if got, _ := residentTUIAdapter("codex"); !got.StrictInitialBinding() {
		t.Fatal("built-in codex adapter was replaced after rejected duplicate registration")
	}

	// Typed-nil and untyped-nil adapters must return an error without panicking.
	var typedNil *stubResidentTUIAdapter
	for _, candidate := range []ResidentTUIAdapter{nil, typedNil, &stubResidentTUIAdapter{kind: "", supported: true}} {
		if err := RegisterResidentTUIAdapter(candidate); err == nil || err.Error() != "INVALID_RESIDENT_TUI_ADAPTER" {
			t.Fatalf("RegisterResidentTUIAdapter(%#v) err=%v", candidate, err)
		}
	}

	// Re-entrant write registration from SupportsResidentTUI must not deadlock lookup or Kinds.
	const reentrantKind = "stub-reentrant"
	const nestedKind = "stub-reentrant-nested"
	nested := &stubResidentTUIAdapter{kind: nestedKind, supported: true}
	reentrant := &stubResidentTUIAdapter{
		kind:      reentrantKind,
		supported: true,
		onSupportsCheck: func() {
			_ = RegisterResidentTUIAdapter(nested)
		},
	}
	unregisterResidentTUIAdapterForTest(t, nestedKind)
	swapResidentTUIAdapterForTest(t, reentrant)
	if _, ok := residentTUIAdapter(reentrantKind); !ok {
		t.Fatal("re-entrant residentTUIAdapter lookup failed")
	}
	if all := ResidentTUIAdapterKinds(); !slices.Contains(all, reentrantKind) || !slices.Contains(all, nestedKind) {
		t.Fatalf("re-entrant ResidentTUIAdapterKinds()=%v", all)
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
	swapResidentTUIAdapterForTest(t, disabled)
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

func TestStubResidentTUIAdapterForeignCompletionMarksProviderChanged(t *testing.T) {
	s, binding := fakePaneService(t)
	stub := &stubResidentTUIAdapter{kind: "stub-foreign", supported: true}
	swapResidentTUIAdapterForTest(t, stub)

	if err := s.ObserveSessionEvent(context.Background(), "stub-foreign", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: fixture.CompletionThread, TurnID: "turn-1", Prompt: "root work",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "stub-foreign", binding.Pane, SessionEvent{
		Type: "stub-turn-done", ThreadID: "00000000-0000-4000-8000-000000000099", NotificationTurn: "foreign-turn", Inputs: []string{"root work"}, LastAssistant: "foreign",
	}); err != nil {
		t.Fatal(err)
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.State != "unknown" || state.UnknownReason != "SESSION_PROVIDER_CHANGED" || state.ProviderConflict == nil || state.ProviderConflict.ProviderID != "00000000-0000-4000-8000-000000000099" {
		t.Fatalf("non-codex foreign completion must invalidate turn: %+v", state)
	}

	// Codex retains the narrow internal-thread notify exemption.
	codexService, codexBinding := fakePaneService(t)
	if err := codexService.ObserveSessionEvent(context.Background(), "codex", codexBinding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: fixture.CompletionThread, TurnID: "turn-1", Prompt: "root work",
	}); err != nil {
		t.Fatal(err)
	}
	if err := codexService.ObserveSessionEvent(context.Background(), "codex", codexBinding.Pane, SessionEvent{
		Type: "agent-turn-complete", ThreadID: "00000000-0000-4000-8000-000000000099", NotificationTurn: "child-turn", Inputs: []string{"child"}, LastAssistant: "child",
	}); err != nil {
		t.Fatal(err)
	}
	codexPath, err := codexService.lifecycleFile(codexBinding)
	if err != nil {
		t.Fatal(err)
	}
	var codexState record.Lifecycle
	if err := journal.Read(codexPath, &codexState); err != nil {
		t.Fatal(err)
	}
	if codexState.State != "busy" || codexState.UnknownReason != "" || codexState.ProviderConflict == nil {
		t.Fatalf("codex internal thread notify should keep busy + recorded conflict: %+v", codexState)
	}
}

func TestStubResidentTUIAdapterCustomConversationIDAcrossObserveAndRecovery(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	s, binding := fakePaneService(t)
	stub := stubStrictIDAdapter{
		stubResidentTUIAdapter: &stubResidentTUIAdapter{
			kind:          "stub-opencode",
			supported:     true,
			recoveryValid: true,
			validConvID: func(id string) bool {
				return strings.HasPrefix(id, "ses_") && len(id) > 4 && len(id) <= 128
			},
		},
	}
	swapResidentTUIAdapterForTest(t, stub)

	const nonUUID = "ses_01JXOPENCODE99"
	if err := s.ObserveSessionEvent(context.Background(), "stub-opencode", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: "not-a-ses-id", TurnID: "turn-1", Prompt: "work",
	}); err == nil || err.Error() != "INVALID_SESSION_EVENT" {
		t.Fatalf("malformed event conversation ID err=%v", err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "stub-opencode", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: nonUUID, TurnID: "turn-1", Prompt: "work",
	}); err != nil {
		t.Fatalf("valid non-UUID event rejected: %v", err)
	}

	workspace, err := s.rememberWorkspace(Workspace{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	stoppedBinding := SessionBinding{
		ID: "old", Name: "old", PID: 1073741824, ProviderID: nonUUID,
		Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
		ProviderHome: home, ProviderHomeProof: sessionDirectoryProof(home),
		Scope:     "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope",
		Processes: map[int]string{1073741824: "fixture-token"},
	}
	if !providerStopped(stoppedBinding) {
		t.Skip("saved scope/proc proof unavailable")
	}
	prior := Spec{Key: "ses-origin", Executor: "stub-opencode", Persistent: true, Directory: workspace.Directory, Prompt: "origin"}
	dir, _ := s.directory(prior.Key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	stopped := true
	if err := journal.Write(filepath.Join(dir, "result.json"), Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped}); err != nil {
		t.Fatal(err)
	}
	state := record.Lifecycle{
		Binding: stoppedBinding, Executor: "stub-opencode", Workspace: &workspace,
		State: "idle", CompletedKey: prior.Key, TurnID: "turn-1",
		PromptHash: record.Hash(record.SessionPrompt(dir, prior)), Tools: map[string]bool{},
	}
	source := providerRecoverySource{
		Spec:      prior,
		Receipt:   Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding},
		Lifecycle: state,
	}
	spec := Spec{
		Key: "ses-next", Executor: "stub-opencode", Persistent: true,
		SessionID: stoppedBinding.ID, ResumeFrom: prior.Key, ResumeProvider: nonUUID, Prompt: "next",
	}
	if got, err := s.providerRecovery(context.Background(), spec, source); err != nil || got != workspace {
		t.Fatalf("non-UUID providerRecovery failed: %+v %v", got, err)
	}

	badSpec := spec
	badSpec.ResumeProvider = "bad-id"
	badBinding := stoppedBinding
	badBinding.ProviderID = "bad-id"
	badSource := source
	badSource.Receipt.Binding = &badBinding
	badSource.Lifecycle.Binding = badBinding
	if _, err := s.providerRecovery(context.Background(), badSpec, badSource); err == nil || err.Error() != "SESSION_RECOVERY_BINDING_CONFLICT" {
		t.Fatalf("invalid recovery ID err=%v", err)
	}
}

func TestStubResidentTUIAdapterRecoveredPreparedContinuation(t *testing.T) {
	s := testService(t)
	stub := &stubResidentTUIAdapter{kind: "stub-prepared", supported: true}
	swapResidentTUIAdapterForTest(t, stub)

	yes := true
	workspace := Workspace{ID: "ws-1", Directory: t.TempDir()}
	binding := SessionBinding{ID: "recovered-session", ProviderID: fixture.CompletionThread, Directory: workspace.Directory, PID: 11, Processes: map[int]string{11: "root"}}
	originSpec := Spec{Key: "stub-recovery-origin", Executor: "stub-prepared", Model: "m1", Persistent: true, SessionID: "old-session", ResumeFrom: "old-turn", ResumeProvider: binding.ProviderID}
	originReceipt := Receipt{Session: binding.ID, Binding: &binding, Workspace: &workspace, RecoveredFrom: originSpec.ResumeFrom, ConfiguredModel: originSpec.Model}
	originResult := Result{State: "succeeded", InputStopped: &yes, OutcomeKnown: &yes}
	state := record.Lifecycle{Executor: "stub-prepared", Model: originSpec.Model, Binding: binding, Workspace: &workspace, State: "idle", CompletedKey: originSpec.Key}

	selected, err := preparedSelection(originSpec.Key, originSpec, originReceipt, state, originResult)
	if err != nil || !selected.Ready || selected.RecoveredFrom != originSpec.ResumeFrom {
		t.Fatalf("stub recovered preparedSelection: %+v %v", selected, err)
	}

	originDir, _ := s.directory(originSpec.Key)
	if err := os.MkdirAll(originDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(originDir, "spec.json"), originSpec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(originDir, "receipt.json"), originReceipt); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(originDir, "result.json"), originResult); err != nil {
		t.Fatal(err)
	}

	continuation := Spec{Key: "stub-continuation", Executor: "stub-prepared", SessionID: binding.ID, PreparedFrom: originSpec.Key, Persistent: true}
	if err := s.preparedContinuation(continuation, state); err != nil {
		t.Fatalf("stub preparedContinuation: %v", err)
	}

	contDir, _ := s.directory(continuation.Key)
	if err := os.MkdirAll(contDir, 0700); err != nil {
		t.Fatal(err)
	}
	contReceipt := Receipt{Session: binding.ID, Binding: &binding, Workspace: &workspace}
	if err := journal.Write(filepath.Join(contDir, "spec.json"), continuation); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(contDir, "receipt.json"), contReceipt); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(contDir, "result.json"), originResult); err != nil {
		t.Fatal(err)
	}
	stateAfterCont := state
	stateAfterCont.CompletedKey = continuation.Key
	terminal, err := s.providerRecoveryTerminalSource(providerRecoverySource{Spec: originSpec, Receipt: originReceipt, Lifecycle: stateAfterCont})
	if err != nil || terminal.Spec.Key != continuation.Key {
		t.Fatalf("stub providerRecoveryTerminalSource: %+v %v", terminal, err)
	}

	// Unregistered executor must remain gated out of recovered prepared origins.
	unregisteredSpec := originSpec
	unregisteredSpec.Executor = "unregistered-tui"
	unregisteredState := state
	unregisteredState.Executor = "unregistered-tui"
	if _, err := preparedSelection(unregisteredSpec.Key, unregisteredSpec, originReceipt, unregisteredState, originResult); err == nil {
		t.Fatal("unregistered executor passed recovered preparedSelection")
	}
}

func TestStubResidentTUIAdapterNativeModelResolverStandalone(t *testing.T) {
	s := testService(t)
	adapter := stubNativeModelAdapter{
		stubResidentTUIAdapter: &stubResidentTUIAdapter{kind: "stub-model-map", supported: true},
		mapped:                 "native",
	}
	if _, ok := any(adapter).(ModelIdleReconciler); ok {
		t.Fatal("standalone NativeModelResolver test adapter should not implement ModelIdleReconciler")
	}
	swapResidentTUIAdapterForTest(t, adapter)

	if got := s.nativeModelID(context.Background(), "stub-model-map", "logical-v1"); got != "native:logical-v1" {
		t.Fatalf("nativeModelID=%q want %q", got, "native:logical-v1")
	}
}

func TestStubResidentTUIAdapterObserveEventNativeContextGateAndReconcile(t *testing.T) {
	s, binding := fakePaneService(t)
	stub := &stubResidentTUIAdapter{
		kind:              "stub-tui",
		supported:         true,
		homeEnvKey:        "STUB_TUI_HOME",
		homeDefaultDir:    ".stub-tui",
		hasLifecycleHooks: true,
	}
	swapResidentTUIAdapterForTest(t, stub)

	cfg, err := HookConfiguration("/bin/roami", "stub-tui")
	if err != nil || cfg["executor"] != "stub-tui" {
		t.Fatalf("HookConfiguration(stub-tui)=%v %v", cfg, err)
	}
	home := t.TempDir()
	t.Setenv("STUB_TUI_HOME", home)
	if got := providerHome("stub-tui"); got != home {
		t.Fatalf("providerHome(stub-tui)=%q want %q", got, home)
	}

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

	// Without a launch key the stub passes the provider check and fails on context presence instead.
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
		kind:              "stub-scoped",
		supported:         true,
		homeEnvKey:        "STUB_SCOPED_HOME",
		homeDefaultDir:    ".stub-scoped",
		hasLifecycleHooks: true,
	}
	swapResidentTUIAdapterForTest(t, stub)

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
	swapResidentTUIAdapterForTest(t, stub)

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
	swapResidentTUIAdapterForTest(t, stub)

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

	changedModel := spec
	changedModel.Model = "m2"
	if _, err := s.providerRecovery(context.Background(), changedModel, source); err == nil || err.Error() != "SESSION_RECOVERY_BINDING_CONFLICT" {
		t.Fatalf("disallowed model change err=%v", err)
	}

	stub.allowModelChange = true
	if got, err := s.providerRecovery(context.Background(), changedModel, source); err != nil || got != workspace {
		t.Fatalf("allowed model change: %+v %v", got, err)
	}
	stub.allowModelChange = false

	stub.recoveryValid = false
	if _, err := s.providerRecovery(context.Background(), spec, source); err == nil || err.Error() != "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("invalid transcript err=%v", err)
	}

	unknownSpec := spec
	unknownSpec.Executor = "unknown"
	unknownSource := source
	unknownSource.Spec.Executor = "unknown"
	unknownSource.Lifecycle.Executor = "unknown"
	if _, err := s.providerRecovery(context.Background(), unknownSpec, unknownSource); err == nil || err.Error() != "SESSION_RECOVERY_BINDING_CONFLICT" {
		t.Fatalf("unregistered recovery err=%v", err)
	}
}

func TestStubResidentTUIAdapterPersistentLaunchPlanningAndRecoveryHooks(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	s := testService(t)
	workdir := t.TempDir()
	workspace, err := s.rememberWorkspace(Workspace{Directory: workdir})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("STUB_PLAN_HOME", home)

	base := &stubResidentTUIAdapter{
		kind:              "stub-plan",
		supported:         true,
		homeEnvKey:        "STUB_PLAN_HOME",
		homeDefaultDir:    ".stub-plan",
		recoveryValid:     true,
		hasLifecycleHooks: true,
		buildLaunchCmd: func(ac spawn.AgentConfig, promptFile string) string {
			return fmt.Sprintf("launch:%s:%s", ac.Model, promptFile)
		},
		buildResumeCmd: func(ac spawn.AgentConfig, conversation, promptFile string) string {
			return fmt.Sprintf("resume:%s:%s:%s", ac.Model, conversation, promptFile)
		},
	}
	adapter := &stubLaunchConfiguredAdapter{stubResidentTUIAdapter: base, routeModel: "routed-model"}
	swapResidentTUIAdapterForTest(t, adapter)

	initialSpec := Spec{Key: "stub-plan-init", Executor: "stub-plan", Persistent: true, Directory: workdir, Model: "logical", Prompt: "init"}
	ac, _, recoveryModel, err := s.preparePersistentLaunch(context.Background(), t.TempDir(), initialSpec, adapter, SessionBinding{Directory: workdir}, workdir)
	if err != nil || adapter.routeCalls != 1 || base.prepareCalls != 1 || recoveryModel != "routed-model" {
		t.Fatalf("initial preparePersistentLaunch: routeCalls=%d prepareCalls=%d model=%q err=%v", adapter.routeCalls, base.prepareCalls, recoveryModel, err)
	}
	if cmd := s.buildPersistentCommand(context.Background(), adapter, initialSpec, ac, recoveryModel, "/tmp/init.txt"); cmd != "launch:routed-model:/tmp/init.txt" {
		t.Fatalf("initial command=%q", cmd)
	}

	stoppedBinding := SessionBinding{
		ID: "old-missing", Name: "old-missing", PID: 1073741824, ProviderID: fixture.CompletionThread,
		Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
		ProviderHome: home, ProviderHomeProof: sessionDirectoryProof(home),
		Scope:     "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope",
		Processes: map[int]string{1073741824: "fixture-token"},
	}
	if !providerStopped(stoppedBinding) {
		t.Skip("saved scope/proc proof unavailable")
	}
	s.Runtime.TmuxBin = filepath.Join(s.Runtime.DataDir, "tmux-missing")
	if err := os.WriteFile(s.Runtime.TmuxBin, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	priorSpec := Spec{Key: "stub-plan-prior", Executor: "stub-plan", Persistent: true, Directory: workspace.Directory, Model: "m1", Prompt: "origin"}
	priorDir, _ := s.directory(priorSpec.Key)
	if err := os.MkdirAll(priorDir, 0700); err != nil {
		t.Fatal(err)
	}
	stopped := true
	priorReceipt := Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding}
	priorState := record.Lifecycle{
		Binding: stoppedBinding, Executor: "stub-plan", Model: "m1", Workspace: &workspace,
		State: "idle", CompletedKey: priorSpec.Key, TurnID: "turn-1",
		PromptHash: record.Hash(record.SessionPrompt(priorDir, priorSpec)), Tools: map[string]bool{},
	}
	if err := journal.Write(filepath.Join(priorDir, "spec.json"), priorSpec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(priorDir, "receipt.json"), priorReceipt); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(priorDir, "result.json"), Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped}); err != nil {
		t.Fatal(err)
	}
	priorLifecycle, err := s.lifecycleFile(stoppedBinding)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(priorLifecycle, priorState); err != nil {
		t.Fatal(err)
	}
	resumeSpec := Spec{
		Key: "stub-plan-resume", Executor: "stub-plan", Persistent: true,
		SessionID: stoppedBinding.ID, ResumeFrom: priorSpec.Key, ResumeProvider: fixture.CompletionThread, Prompt: "resume",
	}
	if err := journal.Write(filepath.Join(filepath.Dir(priorLifecycle), "recovery-claim.json"), resumeSpec); err != nil {
		t.Fatal(err)
	}
	resumeDir, _ := s.directory(resumeSpec.Key)
	if err := os.MkdirAll(resumeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(resumeDir, "provider-restore-source.json"), providerRecoverySource{
		Spec: priorSpec, Receipt: priorReceipt, Lifecycle: priorState,
	}); err != nil {
		t.Fatal(err)
	}

	// Recovery must fail closed when PrepareInteractive reports hasLifecycleHooks=false.
	base.hasLifecycleHooks = false
	if _, _, _, err := s.preparePersistentLaunch(context.Background(), resumeDir, resumeSpec, adapter, SessionBinding{Directory: workdir}, workdir); err == nil || err.Error() != "SESSION_RECOVERY_HOOKS_UNAVAILABLE" {
		t.Fatalf("missing recovery hooks err=%v", err)
	}

	base.hasLifecycleHooks = true
	resumedAC, _, resumedModel, err := s.preparePersistentLaunch(context.Background(), resumeDir, resumeSpec, adapter, SessionBinding{Directory: workdir}, workdir)
	if err != nil {
		t.Fatalf("resume preparePersistentLaunch: %v", err)
	}
	if cmd := s.buildPersistentCommand(context.Background(), adapter, resumeSpec, resumedAC, resumedModel, "/tmp/resume.txt"); cmd != "resume:routed-model:"+fixture.CompletionThread+":/tmp/resume.txt" {
		t.Fatalf("resume command=%q", cmd)
	}
}

func TestStubResidentTUIAdapterServiceRunPersistentDispatch(t *testing.T) {
	if _, _, _, err := process.PaneSnapshot(os.Getpid()); err != nil {
		t.Skip("persistent runner dispatch requires pane process snapshot scope")
	}
	for _, mode := range []string{"initial", "resume"} {
		t.Run(mode, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "exec-marker.json")
			cmd := exec.Command(os.Args[0], "-test.run=^TestStubPersistentRunHelperProcess$")
			cmd.Env = append(os.Environ(),
				"ROAMI_STUB_PERSISTENT_MODE="+mode,
				"ROAMI_STUB_PERSISTENT_MARKER="+marker,
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("subprocess Run(%s) failed: %v\n%s", mode, err, out)
			}
			raw, err := os.ReadFile(marker)
			if err != nil {
				t.Fatalf("marker missing (%s): %v", mode, err)
			}
			var got struct {
				Mode         string `json:"mode"`
				Model        string `json:"model"`
				Conversation string `json:"conversation"`
				PromptFile   string `json:"promptFile"`
				RouteCalls   int    `json:"routeCalls"`
				PrepareCalls int    `json:"prepareCalls"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("invalid marker JSON: %v (%s)", err, raw)
			}
			if got.Mode != mode || got.Model != "routed-exec-model" || got.RouteCalls != 1 || got.PrepareCalls != 1 || !strings.HasSuffix(got.PromptFile, "/prompt.txt") {
				t.Fatalf("unexpected persistent dispatch record: %+v", got)
			}
			if mode == "resume" && got.Conversation != fixture.CompletionThread {
				t.Fatalf("resume conversation=%q", got.Conversation)
			}
		})
	}
}

func TestStubPersistentRunHelperProcess(t *testing.T) {
	mode := os.Getenv("ROAMI_STUB_PERSISTENT_MODE")
	marker := os.Getenv("ROAMI_STUB_PERSISTENT_MARKER")
	if mode == "" || marker == "" {
		return
	}
	s, binding := sessionFixture(t)
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("STUB_EXEC_HOME", home)

	var adapter *stubLaunchConfiguredAdapter
	base := &stubResidentTUIAdapter{
		kind:              "stub-exec",
		supported:         true,
		homeEnvKey:        "STUB_EXEC_HOME",
		homeDefaultDir:    ".stub-exec",
		recoveryValid:     true,
		hasLifecycleHooks: true,
		buildLaunchCmd: func(ac spawn.AgentConfig, promptFile string) string {
			payload, _ := json.Marshal(map[string]any{
				"mode": "initial", "model": ac.Model, "promptFile": promptFile,
				"routeCalls": adapter.routeCalls, "prepareCalls": adapter.prepareCalls,
			})
			return "printf '%s' " + quote(string(payload)) + " > " + quote(marker)
		},
		buildResumeCmd: func(ac spawn.AgentConfig, conversation, promptFile string) string {
			payload, _ := json.Marshal(map[string]any{
				"mode": "resume", "model": ac.Model, "conversation": conversation, "promptFile": promptFile,
				"routeCalls": adapter.routeCalls, "prepareCalls": adapter.prepareCalls,
			})
			return "printf '%s' " + quote(string(payload)) + " > " + quote(marker)
		},
	}
	adapter = &stubLaunchConfiguredAdapter{stubResidentTUIAdapter: base, routeModel: "routed-exec-model"}
	swapResidentTUIAdapterForTest(t, adapter)

	var spec Spec
	if mode == "initial" {
		spec = Spec{Key: "stub-exec-init", Executor: "stub-exec", Persistent: true, Directory: workspace.Directory, Model: "logical", Prompt: "run initial"}
	} else {
		stoppedBinding := SessionBinding{
			ID: "old-session", Name: "old-session", PID: 1073741824, ProviderID: fixture.CompletionThread,
			Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
			ProviderHome: home, ProviderHomeProof: sessionDirectoryProof(home),
			Scope:     "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope",
			Processes: map[int]string{1073741824: "fixture-token"},
		}
		priorSpec := Spec{Key: "stub-exec-prior", Executor: "stub-exec", Persistent: true, Directory: workspace.Directory, Model: "m1", Prompt: "prior"}
		priorDir, _ := s.directory(priorSpec.Key)
		if err := os.MkdirAll(priorDir, 0700); err != nil {
			t.Fatal(err)
		}
		stopped := true
		priorReceipt := Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding}
		priorState := record.Lifecycle{
			Binding: stoppedBinding, Executor: "stub-exec", Model: "m1", Workspace: &workspace,
			State: "idle", CompletedKey: priorSpec.Key, TurnID: "turn-1",
			PromptHash: record.Hash(record.SessionPrompt(priorDir, priorSpec)), Tools: map[string]bool{},
		}
		for name, value := range map[string]any{
			"spec.json":    priorSpec,
			"receipt.json": priorReceipt,
			"result.json":  Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped},
		} {
			if err := journal.Write(filepath.Join(priorDir, name), value); err != nil {
				t.Fatal(err)
			}
		}
		priorLifecycle, err := s.lifecycleFile(stoppedBinding)
		if err != nil {
			t.Fatal(err)
		}
		if err := journal.Write(priorLifecycle, priorState); err != nil {
			t.Fatal(err)
		}
		spec = Spec{
			Key: "stub-exec-resume", Executor: "stub-exec", Persistent: true,
			SessionID: stoppedBinding.ID, ResumeFrom: priorSpec.Key, ResumeProvider: fixture.CompletionThread, Prompt: "run resume",
		}
		if err := journal.Write(filepath.Join(filepath.Dir(priorLifecycle), "recovery-claim.json"), spec); err != nil {
			t.Fatal(err)
		}
		dir, _ := s.directory(spec.Key)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := journal.Write(filepath.Join(dir, "provider-restore-source.json"), providerRecoverySource{
			Spec: priorSpec, Receipt: priorReceipt, Lifecycle: priorState,
		}); err != nil {
			t.Fatal(err)
		}
	}

	dir, _ := s.directory(spec.Key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{State: "launched", Session: binding.ID, Workspace: &workspace}); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(context.Background(), spec.Key, io.Discard, io.Discard); err != nil {
		t.Fatalf("Service.Run(%s): %v", mode, err)
	}
}
