package agentexecution

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestProviderProcessesGoneRejectsSurvivingAndUnknownWriters(t *testing.T) {
	binding := SessionBinding{PID: 100, Processes: map[int]string{100: "root", 101: "worker"}}
	for _, sample := range []struct {
		name      string
		processes map[int]process.Identity
		scope     []int
		want      bool
	}{
		{"gone", map[int]process.Identity{}, nil, true},
		{"recycled root", map[int]process.Identity{100: {Token: "new"}}, nil, true},
		{"root alive", map[int]process.Identity{100: {Token: "root"}}, nil, false},
		{"orphan alive", map[int]process.Identity{101: {Token: "worker"}}, nil, false},
		{"unknown scoped process", map[int]process.Identity{}, []int{500}, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			if got := providerProcessesGone(binding, sample.processes, sample.scope); got != sample.want {
				t.Fatalf("stopped=%v", got)
			}
		})
	}
	binding.Processes = nil
	if providerProcessesGone(binding, map[int]process.Identity{}, nil) {
		t.Fatal("missing root proof was accepted")
	}
}

func TestProviderRecoveryRejectsGuessedOrChangedSourceBeforeObservingProcesses(t *testing.T) {
	s := testService(t)
	directory := t.TempDir()
	workspace, err := s.rememberWorkspace(Workspace{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	binding := SessionBinding{ID: "old", Name: "old", ProviderID: fixture.CompletionThread, Directory: directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(directory)}
	prior := Spec{Key: "original", Executor: "codex", Persistent: true, Directory: directory, Prompt: "original input"}
	dir, _ := s.directory(prior.Key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	state := record.Lifecycle{Binding: binding, Workspace: &workspace, Executor: "codex", State: "idle", CompletedKey: prior.Key, TurnID: "turn-1", PromptHash: record.Hash(record.SessionPrompt(dir, prior)), Tools: map[string]bool{}}
	base := providerRecoverySource{Spec: prior, Receipt: Receipt{Session: binding.ID, Workspace: &workspace, Binding: &binding}, Lifecycle: state}
	spec := Spec{Key: "next", Executor: "codex", Persistent: true, SessionID: binding.ID, ResumeFrom: prior.Key, ResumeProvider: fixture.CompletionThread, Prompt: "next"}
	for _, sample := range []struct {
		name   string
		change func(*providerRecoverySource, *Spec)
		code   string
	}{
		{"other executor", func(_ *providerRecoverySource, v *Spec) { v.Executor = "claude" }, "SESSION_RECOVERY_BINDING_CONFLICT"},
		{"other provider", func(_ *providerRecoverySource, v *Spec) { v.ResumeProvider = "00000000-0000-4000-8000-000000000002" }, "SESSION_RECOVERY_BINDING_CONFLICT"},
		{"missing provider", func(_ *providerRecoverySource, v *Spec) { v.ResumeProvider = "" }, "SESSION_RECOVERY_BINDING_CONFLICT"},
		{"other session", func(_ *providerRecoverySource, v *Spec) { v.SessionID = "other" }, "SESSION_RECOVERY_BINDING_CONFLICT"},
		{"stale completion", func(v *providerRecoverySource, _ *Spec) { v.Lifecycle.CompletedKey = "newer" }, "SESSION_RECOVERY_SOURCE_CHANGED"},
		{"manual turn", func(v *providerRecoverySource, _ *Spec) { v.Lifecycle.PromptHash = "manual" }, "SESSION_RECOVERY_SOURCE_CHANGED"},
		{"tools pending", func(v *providerRecoverySource, _ *Spec) { v.Lifecycle.Tools = map[string]bool{"write": true} }, "SESSION_RECOVERY_SOURCE_CHANGED"},
		{"unknown lifecycle", func(v *providerRecoverySource, _ *Spec) { v.Lifecycle.State = "unknown" }, "SESSION_RECOVERY_SOURCE_CHANGED"},
		{"missing stop result", func(_ *providerRecoverySource, _ *Spec) {}, "SESSION_RECOVERY_OUTCOME_UNRESOLVED"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			source, request := base, spec
			sample.change(&source, &request)
			_, err := s.providerRecovery(context.Background(), request, source)
			if err == nil || err.Error() != sample.code {
				t.Fatalf("err=%v", err)
			}
		})
	}
	for _, result := range []Result{{State: "unknown"}, {State: "succeeded"}, {State: "succeeded", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(false)}} {
		if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
			t.Fatal(err)
		}
		if _, err := s.providerRecovery(context.Background(), spec, base); err == nil || err.Error() != "SESSION_RECOVERY_OUTCOME_UNRESOLVED" {
			t.Fatalf("unknown result accepted: %v", err)
		}
	}
	if err := journal.Write(filepath.Join(dir, "closed.json"), Status{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.providerRecovery(context.Background(), spec, base); err == nil || err.Error() != "SESSION_RECOVERY_EXPLICITLY_CLOSED" {
		t.Fatalf("closed source accepted: %v", err)
	}
}

func boolPointer(value bool) *bool { return &value }

func TestProviderRecoveryWorkspaceNeverSubstitutesAnotherRegistryEntry(t *testing.T) {
	s := testService(t)
	saved, err := s.rememberWorkspace(Workspace{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.recoveryWorkspace(context.Background(), saved)
	if err != nil || !reflect.DeepEqual(got, saved) {
		t.Fatalf("workspace=%+v %v", got, err)
	}
	changed := saved
	changed.Directory = t.TempDir()
	if _, err := s.recoveryWorkspace(context.Background(), changed); err == nil {
		t.Fatal("different directory accepted")
	}
	changed = saved
	changed.ProjectID = "other"
	if _, err := s.recoveryWorkspace(context.Background(), changed); err == nil {
		t.Fatal("different project accepted")
	}
}

func TestProviderRecoveryThroughRealPythonAndGoCLI(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv required")
	}
	sessionFixture(t)
	repository, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	recordRuntimeSources(t, repository, "provider_recovery_scenario.py", "persistent_provider.py")
	root := t.TempDir()
	binary := filepath.Join(root, "roami")
	terminal := filepath.Join(root, "roami-term")
	for _, target := range []struct{ path, pkg string }{
		{binary, "./cmd/roami"},
		{terminal, "./cmd/roami-term"},
	} {
		build := exec.Command("go", "build", "-o", target.path, target.pkg)
		build.Dir = repository
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v %s", target.pkg, err, output)
		}
	}
	t.Setenv("ROAMI_TERM_BIN", terminal)
	instance := filepath.Join(root, "instance")
	launcher := filepath.Join(repository, "scripts/dev/isolated-roami.sh")
	t.Cleanup(func() {
		if output, err := exec.Command(launcher, instance, "--stop").CombinedOutput(); err != nil {
			t.Logf("cleanup: %v %s", err, output)
		}
	})
	command := exec.Command(launcher, instance, "uv", "run", "--frozen", "--directory", filepath.Join(repository, "agent-runtime"), "python", "tests/provider_recovery_scenario.py", binary, instance)
	command.Dir = repository
	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "provider recovery scenario passed") {
		t.Fatalf("recovery: %v\n%s", err, output)
	}
	t.Log("provider recovery scenario passed, including scheduled Main and member revival and the external execution fence")
}

func TestResumedCodexCannotAdoptAnotherProviderFromInitialInput(t *testing.T) {
	s, binding := sessionFixture(t)
	binding.ProviderID = fixture.CompletionThread
	state := record.Lifecycle{Binding: binding, Executor: "codex", State: "submitting", LaunchKey: "restore", InitialLaunch: true, Resuming: true, Tools: map[string]bool{}}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}
	dir, _ := s.directory("restore")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Key: "restore", Executor: "codex", Persistent: true, SessionID: "original", ResumeFrom: "previous", ResumeProvider: fixture.CompletionThread, Prompt: "continue"}
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{Session: binding.ID, Workspace: &Workspace{Directory: binding.Directory}}); err != nil {
		t.Fatal(err)
	}
	event := SessionEvent{Hook: "UserPromptSubmit", ProviderID: "00000000-0000-4000-8000-000000000002", TurnID: "wrong-turn", Prompt: record.SessionPrompt(dir, spec)}
	if err := s.applySessionEvent("codex", binding, event); err != nil {
		t.Fatal(err)
	}
	if err := journal.Read(path, &state); err != nil || state.State != "unknown" || state.Binding.ProviderID != fixture.CompletionThread {
		t.Fatalf("changed provider accepted: %+v %v", state, err)
	}
	event.ProviderID = fixture.CompletionThread
	if err := s.applySessionEvent("codex", binding, event); err != nil {
		t.Fatal(err)
	}
	var receipt Receipt
	if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil || receipt.Binding != nil {
		t.Fatalf("unknown resumed session was rebound: %+v %v", receipt, err)
	}
}

func TestRecoveryClaimCanOnlyAdvanceAfterProvenNoInputAndVanishedTerminal(t *testing.T) {
	s := testService(t)
	bin := filepath.Join(t.TempDir(), "tmux")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s.Runtime.TmuxBin = bin
	prior := Spec{Key: "failed-restore", Executor: "codex", Persistent: true, SessionID: "original-session", ResumeFrom: "original", ResumeProvider: fixture.CompletionThread, Prompt: "prior"}
	next := prior
	next.Key, next.Prompt = "next-restore", "next"
	root := t.TempDir()
	claim := filepath.Join(root, "recovery-claim.json")
	if got, err := s.availableRecoveryClaim(claim, next); err != nil || got != nil {
		t.Fatalf("empty claim=%+v %v", got, err)
	}
	if err := journal.Write(claim, prior); err != nil {
		t.Fatal(err)
	}
	dir, _ := s.directory(prior.Key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "spec.json"), prior); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{Session: "failed-unconfirmed-session"}); err != nil {
		t.Fatal(err)
	}
	for _, result := range []Result{
		{State: "unknown"},
		{State: "failed"},
		{State: "failed", ExecutionStarted: boolPointer(true), ExitCodeSource: "not_started", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)},
		{State: "failed", ExecutionStarted: boolPointer(false), ExitCodeSource: "not_started", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(false)},
	} {
		if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
			t.Fatal(err)
		}
		if _, err := s.availableRecoveryClaim(claim, next); err == nil {
			t.Fatalf("unsafe claim advanced: %+v", result)
		}
	}
	known := Result{State: "failed", ExecutionStarted: boolPointer(false), ExitCodeSource: "not_started", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)}
	if err := journal.Write(filepath.Join(dir, "result.json"), known); err != nil {
		t.Fatal(err)
	}
	if got, err := s.availableRecoveryClaim(claim, next); err != nil || got == nil || *got != prior {
		t.Fatalf("proven preinput retry: %+v %v", got, err)
	}
	blocked := workspaceClaimResult(s.blockedWorkspaceWriter("earlier-writer", "WORKSPACE_PRIOR_RESULT_MISSING"))
	if err := journal.Write(filepath.Join(dir, "result.json"), blocked); err != nil {
		t.Fatal(err)
	}
	if got, err := s.availableRecoveryClaim(claim, next); err != nil || got == nil || *got != prior {
		t.Fatalf("workspace-blocked preinput retry: %+v %v", got, err)
	}
	next.ResumeProvider = "00000000-0000-4000-8000-000000000002"
	if _, err := s.availableRecoveryClaim(claim, next); err == nil {
		t.Fatal("another provider consumed claim")
	}
}

func TestRecoverySourceRequiresSameHostProfileAndCompleteOriginalTranscript(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	s := testService(t)
	workspace, err := s.rememberWorkspace(Workspace{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	binding := SessionBinding{ID: "old", Name: "old", PID: 1073741824, ProviderID: fixture.CompletionThread, Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory), ProviderHome: home, ProviderHomeProof: sessionDirectoryProof(home), Scope: "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope", Processes: map[int]string{1073741824: "fixture-token"}}
	if !providerStopped(binding) {
		t.Skip("saved scope/proc proof unavailable")
	}
	prior := Spec{Key: "original", Executor: "codex", Persistent: true, Directory: workspace.Directory, Prompt: "original request"}
	dir, _ := s.directory(prior.Key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	result := Result{State: "succeeded", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		t.Fatal(err)
	}
	state := record.Lifecycle{Binding: binding, Executor: "codex", Workspace: &workspace, State: "idle", CompletedKey: prior.Key, TurnID: "original-turn", PromptHash: record.Hash(record.SessionPrompt(dir, prior)), Tools: map[string]bool{}}
	source := providerRecoverySource{Spec: prior, Receipt: Receipt{Session: binding.ID, Workspace: &workspace, Binding: &binding}, Lifecycle: state}
	spec := Spec{Key: "new", Executor: "codex", Persistent: true, SessionID: binding.ID, ResumeFrom: prior.Key, ResumeProvider: fixture.CompletionThread, Prompt: "next"}
	transcript := fixture.SaveCompletionRecords(t, home, fixture.CompletionRecords(binding, state.TurnID, record.SessionPrompt(dir, prior)))
	if got, err := s.providerRecovery(context.Background(), spec, source); err != nil || got != workspace {
		t.Fatalf("owned source: %+v %v", got, err)
	}
	other := source
	foreign := binding
	foreign.HostProof = "another-boot-or-node"
	other.Receipt.Binding = &foreign
	other.Lifecycle.Binding = foreign
	if _, err := s.providerRecovery(context.Background(), spec, other); err == nil || err.Error() != "SESSION_RECOVERY_STOP_UNCONFIRMED" {
		t.Fatalf("foreign host proof: %v", err)
	}
	foreign = binding
	foreign.ProviderHomeProof = "another-profile"
	other.Receipt.Binding = &foreign
	other.Lifecycle.Binding = foreign
	if _, err := s.providerRecovery(context.Background(), spec, other); err == nil || err.Error() != "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("foreign profile proof: %v", err)
	}
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	if _, err := s.providerRecovery(context.Background(), spec, source); err == nil || err.Error() != "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("missing transcript: %v", err)
	}
}

func TestProviderRecoveryUsesBoundPreparedContinuation(t *testing.T) {
	for _, name := range []string{"valid continuation", "unrelated continuation", "pending stop", "changed provider", "changed workspace", "closed origin", "closed model-idle without completed key", "closed with active launch"} {
		t.Run(name, func(t *testing.T) {
			s := testService(t)
			bound := SessionBinding{ID: "session", ProviderID: fixture.CompletionThread, PID: 7, Processes: map[int]string{7: "owner"}, Directory: t.TempDir()}
			prior := Spec{Key: "prepared", Executor: "claude", Persistent: true, Model: "original", ClassifierModel: "classifier"}
			workspace := Workspace{ID: "workspace", Directory: bound.Directory}
			initialReceipt := Receipt{Session: bound.ID, Workspace: &workspace, Binding: &bound, ClassifierModel: prior.ClassifierModel}
			continued := bound
			continued.Processes = map[int]string{7: "owner", 8: "child"}
			later := Spec{Key: "continuation", PreparedFrom: prior.Key, Executor: "claude", Persistent: true, SessionID: bound.ID}
			laterReceipt := Receipt{Session: bound.ID, Workspace: &workspace, Binding: &continued}
			state := record.Lifecycle{
				Binding: continued, Executor: "claude", State: "idle", CompletedKey: later.Key,
				Workspace: &workspace, Model: prior.Model, ClassifierModel: prior.ClassifierModel,
			}
			success := Result{State: "succeeded", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)}
			result := success
			switch name {
			case "unrelated continuation":
				later.PreparedFrom = "someone-else"
			case "pending stop":
				result.InputStopped = boolPointer(false)
			case "changed provider":
				continued.ProviderID = "different-provider"
				state.Binding = continued
			case "changed workspace":
				laterReceipt.Workspace = &Workspace{ID: "other-workspace", Directory: bound.Directory}
			case "closed model-idle without completed key":
				state.State = "unknown"
				state.CompletedKey = ""
			case "closed with active launch":
				state.State = "unknown"
				state.CompletedKey = ""
				state.LaunchKey = "inflight"
			}
			save := func(key, name string, data any) {
				t.Helper()
				dir, _ := s.directory(key)
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := journal.Write(filepath.Join(dir, name), data); err != nil {
					t.Fatal(err)
				}
			}
			save(prior.Key, "result.json", success)
			save(later.Key, "spec.json", later)
			save(later.Key, "receipt.json", laterReceipt)
			save(later.Key, "result.json", result)
			if name == "closed origin" || name == "closed model-idle without completed key" || name == "closed with active launch" {
				save(prior.Key, "closed.json", map[string]bool{"closed": true})
			}
			source := providerRecoverySource{Spec: prior, Receipt: initialReceipt, Lifecycle: state}
			got, err := s.providerRecoveryTerminalSource(source)
			switch name {
			case "valid continuation":
				if err != nil || got.Spec.Key != later.Key || got.Receipt.Binding.PID != bound.PID {
					t.Fatalf("expected bound terminal continuation: %+v %v", got, err)
				}
			case "closed origin", "closed model-idle without completed key":
				if err == nil || err.Error() != "SESSION_RECOVERY_EXPLICITLY_CLOSED" {
					t.Fatalf("closed source was not rejected: %v", err)
				}
			default:
				if err == nil || err.Error() != "SESSION_RECOVERY_SOURCE_CHANGED" {
					t.Fatalf("untrusted continuation was not rejected: %v", err)
				}
			}
		})
	}
}

func TestAutomaticRecoveryMovesOnlyProvenPreinputClaimForEquivalentSource(t *testing.T) {
	s := testService(t)
	bin := filepath.Join(t.TempDir(), "tmux")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s.Runtime.TmuxBin = bin
	binding := SessionBinding{ID: "old", Name: "old", Pane: "%1", ProviderID: fixture.CompletionThread, Directory: t.TempDir(), PID: 17, Processes: map[int]string{17: "fixture"}}
	workspace := Workspace{Directory: binding.Directory}
	prepared := Spec{Key: "prepared", Executor: "codex", Model: "fixture", Persistent: true}
	continuation := Spec{Key: "last", Executor: "codex", SessionID: binding.ID, PreparedFrom: prepared.Key, Persistent: true}
	prior := Spec{Key: "previous-operator-claim", Executor: "codex", SessionID: binding.ID,
		ResumeFrom: continuation.Key, ResumeProvider: binding.ProviderID, Persistent: true,
		Title: "Previous recovery", Model: prepared.Model, Prompt: "Confirm readiness"}
	request := Spec{Key: "native-restore:new", Executor: "codex", SessionID: binding.ID,
		ResumeFrom: prepared.Key, ResumeProvider: binding.ProviderID, Persistent: true, RestoreBinding: true,
		Model: prepared.Model, Title: "Restore team", Prompt: recoveryReadinessPrompt}
	write := func(path string, value any) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := journal.Write(path, value); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []Spec{prepared, continuation} {
		dir, _ := s.directory(source.Key)
		write(filepath.Join(dir, "spec.json"), source)
		write(filepath.Join(dir, "receipt.json"), Receipt{Session: binding.ID, Binding: &binding, Workspace: &workspace})
		write(filepath.Join(dir, "result.json"), Result{State: "succeeded", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)})
	}
	state, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	claim := filepath.Join(filepath.Dir(state), "recovery-claim.json")
	write(claim, prior)
	dir, _ := s.directory(prior.Key)
	write(filepath.Join(dir, "spec.json"), prior)
	write(filepath.Join(dir, "receipt.json"), Receipt{Session: "failed-to-launch"})
	result := Result{State: "failed", ExecutionStarted: boolPointer(false),
		ExitCodeSource: "not_started", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)}
	write(filepath.Join(dir, "result.json"), result)

	advanced, status, err := s.automaticRecoverySpec(request)
	if err != nil || status != nil || advanced.Key != "native-restore:"+record.Hash(prior.Key) || advanced.ResumeFrom != request.ResumeFrom || advanced.Prompt != request.Prompt {
		t.Fatalf("proven preinput claim did not advance: %+v %+v %v", advanced, status, err)
	}
	if saved, err := s.availableRecoveryClaim(claim, advanced); err != nil || saved == nil || *saved != prior {
		t.Fatalf("the locked claim check disagreed with selection: %+v %v", saved, err)
	}
	result.OutcomeKnown = boolPointer(false)
	write(filepath.Join(dir, "result.json"), result)
	if _, _, err := s.automaticRecoverySpec(request); err == nil || err.Error() != "SESSION_RECOVERY_ALREADY_CLAIMED" {
		t.Fatalf("unknown outcome allowed claim replacement: %v", err)
	}
	if _, err := s.availableRecoveryClaim(claim, advanced); err == nil {
		t.Fatal("the locked claim check accepted an unknown outcome")
	}

	write(filepath.Join(dir, "result.json"), Result{State: "failed", ExecutionStarted: boolPointer(false),
		ExitCodeSource: "not_started", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)})
	latest, _ := s.directory(continuation.Key)
	workspace.Directory = t.TempDir()
	write(filepath.Join(latest, "receipt.json"), Receipt{Session: binding.ID, Binding: &binding, Workspace: &workspace})
	if _, _, err := s.automaticRecoverySpec(request); err == nil || err.Error() != "SESSION_RECOVERY_ALREADY_CLAIMED" {
		t.Fatalf("different workspace allowed claim replacement: %v", err)
	}
}
