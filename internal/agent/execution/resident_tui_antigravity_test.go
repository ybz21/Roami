package agentexecution

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/runtime"
)

func makePrivateAntigravityHome(t *testing.T) (userHome, providerHome string) {
	t.Helper()
	userHome = t.TempDir()
	if err := os.Chmod(userHome, 0700); err != nil {
		t.Fatal(err)
	}
	providerHome = filepath.Join(userHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(providerHome, 0700); err != nil {
		t.Fatal(err)
	}
	return userHome, providerHome
}

func writeAntigravityExecutionTranscript(t *testing.T, providerHome, convID string, lines []string) string {
	t.Helper()
	dir := filepath.Join(providerHome, "brain", convID, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeAntigravityBinary(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "agy")
	script := `#!/usr/bin/env python3
import json, os, sys
if sys.argv[1:] == ["--help"]:
    print("--settings --add-dir --conversation --log-file --prompt-interactive", file=sys.stderr)
    sys.exit(0)
marker = os.environ.get("ROAMI_AGY_EXEC_MARKER")
if marker:
    with open(marker, "w", encoding="utf-8") as fh:
        json.dump({"argv": sys.argv[1:], "cwd": os.getcwd()}, fh)
else:
    print(json.dumps(sys.argv[1:]))
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestAntigravityResidentTUIAdapterRegistryAndCapabilities(t *testing.T) {
	kinds := ResidentTUIAdapterKinds()
	if !slices.Contains(kinds, "antigravity") {
		t.Fatalf("ResidentTUIAdapterKinds()=%v missing antigravity", kinds)
	}
	adapter, ok := residentTUIAdapter("antigravity")
	if !ok || adapter.Kind() != "antigravity" || !adapter.SupportsResidentTUI() {
		t.Fatalf("residentTUIAdapter(antigravity)=%v,%v", adapter, ok)
	}
	if envKey, fallback := adapter.HomeProfile(); envKey != "" || fallback != filepath.Join(".gemini", "antigravity-cli") {
		t.Fatalf("HomeProfile()=%q,%q want empty envKey and .gemini/antigravity-cli", envKey, fallback)
	}
	if _, ok := adapter.(EventConversationIDValidator); !ok {
		t.Fatal("antigravity adapter must implement EventConversationIDValidator")
	}
	if _, ok := adapter.(ForeignCompletionExemptor); ok {
		t.Fatal("antigravity adapter must never enable Codex ForeignCompletionExemptor")
	}
	if err := RegisterResidentTUIAdapter(&stubResidentTUIAdapter{kind: "antigravity", supported: true}); err == nil || !strings.Contains(err.Error(), "RESIDENT_TUI_ADAPTER_ALREADY_REGISTERED") {
		t.Fatalf("duplicate antigravity adapter registration err=%v", err)
	}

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
	cfg, err := HookConfiguration(releaseExe, "antigravity")
	if err != nil {
		t.Fatalf("HookConfiguration(antigravity): %v", err)
	}
	if !strings.Contains(fmt.Sprint(cfg), stableExe) {
		t.Fatalf("antigravity hook config did not resolve stable symlink %q: %v", stableExe, cfg)
	}
}

func TestAntigravityCanonicalProviderHomeContract(t *testing.T) {
	realHome, wantProviderHome := makePrivateAntigravityHome(t)
	linkHome := filepath.Join(t.TempDir(), "home-symlink")
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", linkHome)

	if got := providerHome("antigravity"); got != wantProviderHome {
		t.Fatalf("providerHome(antigravity)=%q want %q", got, wantProviderHome)
	}
	if got := agent.AntigravityHomeDir(); got != wantProviderHome {
		t.Fatalf("AntigravityHomeDir()=%q want %q", got, wantProviderHome)
	}
	if err := restoreProviderHome("antigravity", SessionBinding{ProviderHome: wantProviderHome}); err != nil {
		t.Fatalf("restoreProviderHome(matching canonical home): %v", err)
	}

	_, otherProviderHome := makePrivateAntigravityHome(t)
	if err := restoreProviderHome("antigravity", SessionBinding{ProviderHome: otherProviderHome}); err == nil || err.Error() != "SESSION_RECOVERY_PROFILE_CHANGED" {
		t.Fatalf("restoreProviderHome(mismatched home) err=%v", err)
	}
}

func TestAntigravityPrepareBuildLaunchResumeAndRelayContract(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	fakeAntigravityBinary(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	workdir := filepath.Join(root, "work 'quoted'")
	if err := os.MkdirAll(workdir, 0700); err != nil {
		t.Fatal(err)
	}
	promptFile := filepath.Join(root, "prompt.txt")
	const promptText = "Line 1\nLiteral $(echo nope) 'quoted'"
	if err := os.WriteFile(promptFile, []byte(promptText), 0600); err != nil {
		t.Fatal(err)
	}

	adapter, _ := residentTUIAdapter("antigravity")
	rt := runtime.Runtime{HomeDir: root, DataDir: root}
	ac := spawn.AgentConfig{Kind: "antigravity", Interactive: true, Workdir: workdir, Model: "gemini-4-neon-high", Permission: "auto"}
	prepared, hasHooks, err := adapter.PrepareInteractive(rt, ac)
	if err != nil || !hasHooks {
		t.Fatalf("PrepareInteractive: hasHooks=%v err=%v", hasHooks, err)
	}

	launchCmd := adapter.BuildLaunch(prepared, promptFile)
	out, err := exec.Command("/bin/sh", "-c", launchCmd).CombinedOutput()
	if err != nil {
		t.Fatalf("BuildLaunch execution failed: %v (%s)\ncmd=%s", err, out, launchCmd)
	}
	var launchArgs []string
	if err := json.Unmarshal(out, &launchArgs); err != nil {
		t.Fatalf("invalid launch argv JSON: %v (%s)", err, out)
	}
	if len(launchArgs) < 8 || launchArgs[len(launchArgs)-2] != "--prompt-interactive" || launchArgs[len(launchArgs)-1] != promptText {
		t.Fatalf("prompt flag ordering broken: %q", launchArgs)
	}
	if slices.Contains(launchArgs, "stream-json") {
		t.Fatalf("resident TUI launch must not use stream-json: %q", launchArgs)
	}
	if !slices.Contains(launchArgs, "--settings") || !slices.Contains(launchArgs, "--add-dir") {
		t.Fatalf("missing lifecycle flags: %q", launchArgs)
	}

	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	resumeCmd := adapter.BuildResume(prepared, convID, promptFile)
	out, err = exec.Command("/bin/sh", "-c", resumeCmd).CombinedOutput()
	if err != nil {
		t.Fatalf("BuildResume execution failed: %v (%s)\ncmd=%s", err, out, resumeCmd)
	}
	var resumeArgs []string
	if err := json.Unmarshal(out, &resumeArgs); err != nil {
		t.Fatalf("invalid resume argv JSON: %v (%s)", err, out)
	}
	if len(resumeArgs) < 10 ||
		resumeArgs[len(resumeArgs)-4] != "--conversation" || resumeArgs[len(resumeArgs)-3] != convID ||
		resumeArgs[len(resumeArgs)-2] != "--prompt-interactive" || resumeArgs[len(resumeArgs)-1] != promptText {
		t.Fatalf("resume flag ordering broken: %q", resumeArgs)
	}

	// Verify _antigravity-start relay arguments, 32-hex attempt ID (FIFO stem), private 0700 dir, and future deadline.
	hookDir := resumeArgs[slices.Index(resumeArgs, "--add-dir")+3]
	metaFile := filepath.Join(hookDir, "launch.json")
	roamiBin := filepath.Join(root, "roami")
	lockDir := filepath.Join(root, "database", "meta.db.lifecycle-locks")
	metaBytes, _ := json.Marshal(map[string]string{"executable": roamiBin, "lockDir": lockDir})
	if err := os.WriteFile(metaFile, metaBytes, 0600); err != nil {
		t.Fatal(err)
	}
	wrappedCmd := adapter.BuildResume(prepared, convID, promptFile)
	thenPart, _, found := strings.Cut(wrappedCmd, "; else exec ")
	if !found {
		t.Fatalf("expected TTY relay branch, got: %s", wrappedCmd)
	}
	_, relayCmd, found := strings.Cut(thenPart, "if [ -t 0 ]; then exec ")
	if !found {
		t.Fatalf("missing relay exec prefix: %s", wrappedCmd)
	}
	if !strings.HasPrefix(relayCmd, quote(roamiBin)+" "+agentstartup.CommandName+" ") {
		t.Fatalf("relay exec mismatch: %s", relayCmd)
	}
	rest := strings.TrimPrefix(relayCmd, quote(roamiBin)+" "+agentstartup.CommandName+" ")
	quotedOutcome, afterOutcome, ok := strings.Cut(rest, " ")
	if !ok {
		t.Fatalf("missing outcome path in relay command: %s", relayCmd)
	}
	outcomePath := strings.Trim(quotedOutcome, "'")
	wantDir := filepath.Join(lockDir, "antigravity")
	if filepath.Dir(outcomePath) != wantDir {
		t.Fatalf("outcome dir=%q want %q", filepath.Dir(outcomePath), wantDir)
	}
	attemptID := filepath.Base(outcomePath)
	if len(attemptID) != 32 {
		t.Fatalf("attempt ID len=%d want 32 (%q)", len(attemptID), attemptID)
	}
	if _, err := hex.DecodeString(attemptID); err != nil {
		t.Fatalf("attempt ID not hex (%q): %v", attemptID, err)
	}
	if info, err := os.Lstat(wantDir); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("antigravity lock dir must be private 0700: %v %v", info, err)
	}
	deadlineWord, _, _ := strings.Cut(afterOutcome, " ")
	deadlineMS, err := strconv.ParseInt(deadlineWord, 10, 64)
	if err != nil || time.Until(time.UnixMilli(deadlineMS)) <= 0 {
		t.Fatalf("invalid relay deadline %q (%v)", deadlineWord, err)
	}
}

func TestAntigravityNormalizeEventStrictStopAndForeignCompletionRejection(t *testing.T) {
	adapter, _ := residentTUIAdapter("antigravity")
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	const foreignID = "b1b2c3d4-1234-5678-9abc-0123456789ab"

	if ev, completed, ignore := adapter.NormalizeEvent(SessionEvent{Hook: "PreInvocation", ProviderID: convID, TurnID: "step-0", Prompt: "hi"}); completed || ignore || ev.Hook != "UserPromptSubmit" {
		t.Fatalf("PreInvocation normalize=%+v completed=%v ignore=%v", ev, completed, ignore)
	}
	if _, _, ignore := adapter.NormalizeEvent(SessionEvent{Hook: "PreInvocation", Source: "invocation_followup", ProviderID: convID, TurnID: "step-0"}); !ignore {
		t.Fatal("follow-up PreInvocation must be ignored")
	}
	if _, _, ignore := adapter.NormalizeEvent(SessionEvent{Hook: "PostInvocation", ProviderID: convID, TurnID: "step-0"}); !ignore {
		t.Fatal("PostInvocation must be ignored")
	}
	if _, _, ignore := adapter.NormalizeEvent(SessionEvent{Hook: "Stop", ProviderID: convID, AgentID: foreignID}); !ignore {
		t.Fatal("subagent event with AgentID must be ignored")
	}
	// Only explicit NO_TOOL_CALL + explicit fully_idle may complete.
	if ev, completed, ignore := adapter.NormalizeEvent(SessionEvent{
		Hook: "Stop", Source: "NO_TOOL_CALL", NotificationType: "fully_idle",
		ProviderID: convID, TurnID: "step-0", Prompt: "hi", StopAssistant: "done",
	}); !completed || ignore || len(ev.Inputs) != 1 || ev.Inputs[0] != "hi" || ev.LastAssistant != "done" {
		t.Fatalf("normal Stop normalize=%+v completed=%v ignore=%v", ev, completed, ignore)
	}
	// Missing terminationReason, unknown terminationReason, and abnormal reasons all fail closed.
	for _, reason := range []string{"", "MISSING_TERMINATION_REASON", "UNKNOWN_REASON", "ERROR", "USER_CANCELED", "MAX_INVOCATIONS", "TERMINAL_CUSTOM_HOOK"} {
		ev, completed, ignore := adapter.NormalizeEvent(SessionEvent{
			Hook: "Stop", Source: reason, NotificationType: "fully_idle",
			ProviderID: convID, TurnID: "step-0", Prompt: "hi",
		})
		if completed || ignore || ev.Hook != "Interrupt" {
			t.Fatalf("Stop(reason=%q) must fail closed to Interrupt: %+v completed=%v ignore=%v", reason, ev, completed, ignore)
		}
	}
	// Missing or non-bool fullyIdle fails closed to Interrupt.
	for _, nt := range []string{"", "missing_fully_idle", "unknown"} {
		ev, completed, ignore := adapter.NormalizeEvent(SessionEvent{
			Hook: "Stop", Source: "NO_TOOL_CALL", NotificationType: nt,
			ProviderID: convID, TurnID: "step-0", Prompt: "hi",
		})
		if completed || ignore || ev.Hook != "Interrupt" {
			t.Fatalf("Stop(notification_type=%q) must fail closed to Interrupt: %+v completed=%v ignore=%v", nt, ev, completed, ignore)
		}
	}
	// Explicit fullyIdle=false / running background tasks must not complete.
	if _, completed, ignore := adapter.NormalizeEvent(SessionEvent{
		Hook: "Stop", Source: "NO_TOOL_CALL", NotificationType: "not_fully_idle",
		ProviderID: convID, TurnID: "step-0", BackgroundTasks: []json.RawMessage{json.RawMessage(`{}`)},
	}); completed || !ignore {
		t.Fatal("Stop with fullyIdle=false / background tasks must not complete")
	}

	// End-to-end ObserveSessionEvent negative tests: missing terminationReason, missing fullyIdle, fullyIdle=false.
	for _, tc := range []struct {
		name      string
		stopEvent SessionEvent
		wantState string
	}{
		{
			name:      "missing terminationReason",
			stopEvent: SessionEvent{Hook: "Stop", Source: "", NotificationType: "fully_idle", ProviderID: convID, TurnID: "step-0", Inputs: []string{"root work"}, LastAssistant: "nope"},
			wantState: "unknown",
		},
		{
			name:      "missing fullyIdle",
			stopEvent: SessionEvent{Hook: "Stop", Source: "NO_TOOL_CALL", NotificationType: "", ProviderID: convID, TurnID: "step-0", Inputs: []string{"root work"}, LastAssistant: "nope"},
			wantState: "unknown",
		},
		{
			name:      "fullyIdle false",
			stopEvent: SessionEvent{Hook: "Stop", Source: "NO_TOOL_CALL", NotificationType: "not_fully_idle", BackgroundTasks: []json.RawMessage{json.RawMessage(`{}`)}, ProviderID: convID, TurnID: "step-0", Inputs: []string{"root work"}, LastAssistant: "nope"},
			wantState: "busy",
		},
	} {
		t.Run("e2e_"+tc.name, func(t *testing.T) {
			s, binding := fakePaneService(t)
			if err := s.ObserveSessionEvent(context.Background(), "antigravity", binding.Pane, SessionEvent{
				Hook: "UserPromptSubmit", ProviderID: convID, TurnID: "step-0", Prompt: "root work",
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.ObserveSessionEvent(context.Background(), "antigravity", binding.Pane, tc.stopEvent); err != nil {
				t.Fatal(err)
			}
			path, _ := s.lifecycleFile(binding)
			var state record.Lifecycle
			if err := journal.Read(path, &state); err != nil {
				t.Fatal(err)
			}
			if state.State != tc.wantState {
				t.Fatalf("%s: state=%q want %q (%+v)", tc.name, state.State, tc.wantState, state)
			}
		})
	}

	// End-to-end ObserveSessionEvent: UUID check, turn lifecycle, and foreign completion rejection.
	s, binding := fakePaneService(t)
	if err := s.ObserveSessionEvent(context.Background(), "antigravity", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: "not-a-uuid", TurnID: "step-0", Prompt: "work",
	}); err == nil || err.Error() != "INVALID_SESSION_EVENT" {
		t.Fatalf("non-UUID event err=%v", err)
	}

	if err := s.ObserveSessionEvent(context.Background(), "antigravity", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: convID, TurnID: "step-0", Prompt: "root work",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "antigravity", binding.Pane, SessionEvent{
		Hook: "PreToolUse", ProviderID: convID, TurnID: "step-0", ToolID: "tool-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "antigravity", binding.Pane, SessionEvent{
		Hook: "PostToolUse", ProviderID: convID, TurnID: "step-0", ToolID: "tool-1",
	}); err != nil {
		t.Fatal(err)
	}
	// Foreign Stop must record ProviderConflict and transition to unknown (SESSION_PROVIDER_CHANGED).
	if err := s.ObserveSessionEvent(context.Background(), "antigravity", binding.Pane, SessionEvent{
		Hook: "Stop", Source: "NO_TOOL_CALL", NotificationType: "fully_idle",
		ProviderID: foreignID, TurnID: "step-0", Inputs: []string{"root work"}, LastAssistant: "hijack",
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
	if state.State != "unknown" || state.UnknownReason != "SESSION_PROVIDER_CHANGED" || state.ProviderConflict == nil || state.ProviderConflict.ProviderID != foreignID {
		t.Fatalf("foreign completion must invalidate antigravity turn: %+v", state)
	}
}

func TestAntigravityStoppedTranscriptTailAndProviderRecovery(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	s := testService(t)
	workdir := t.TempDir()
	workspace, err := s.rememberWorkspace(Workspace{Directory: workdir})
	if err != nil {
		t.Fatal(err)
	}
	userHome, providerHome := makePrivateAntigravityHome(t)
	t.Setenv("HOME", userHome)
	t.Setenv("GEMINI_API_KEY", "")

	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	key := "agy-recovery-origin"
	dir, err := s.directory(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	priorSpec := Spec{Key: key, Executor: "antigravity", Persistent: true, Directory: workspace.Directory, Model: "gemini-4-neon-high", Prompt: "origin prompt"}
	priorPrompt := record.SessionPrompt(dir, priorSpec)
	if err := journal.Write(filepath.Join(dir, "spec.json"), priorSpec); err != nil {
		t.Fatal(err)
	}
	stopped := true
	priorResult := Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped}
	if err := journal.Write(filepath.Join(dir, "result.json"), priorResult); err != nil {
		t.Fatal(err)
	}
	writeAntigravityExecutionTranscript(t, providerHome, convID, []string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONContent(priorPrompt) + `\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:30:05Z","content":"Origin answer ready."}`,
	})

	stoppedBinding := SessionBinding{
		ID: "old-agy", Name: "old-agy", PID: 1073741824, ProviderID: convID,
		Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
		ProviderHome: providerHome, ProviderHomeProof: sessionDirectoryProof(providerHome),
		Scope:     "/sys/fs/cgroup/roami-disposable-proof/roami-native-pane-00000000-0000-4000-8000-000000000009.scope",
		Processes: map[int]string{1073741824: "fixture-token"},
	}

	tailStatus := Status{
		Receipt: Receipt{Binding: &stoppedBinding},
		Result:  &priorResult,
	}
	tail, err := s.StoppedTranscriptTail(key, tailStatus)
	if err != nil || tail.Text != "Origin answer ready." {
		t.Fatalf("StoppedTranscriptTail(antigravity)=%+v %v", tail, err)
	}

	if !providerStopped(stoppedBinding) {
		t.Skip("saved scope/proc proof unavailable")
	}
	source := providerRecoverySource{
		Spec:    priorSpec,
		Receipt: Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding},
		Lifecycle: record.Lifecycle{
			Binding: stoppedBinding, Executor: "antigravity", Model: "gemini-4-neon-high", Workspace: &workspace,
			State: "idle", CompletedKey: key, TurnID: "step-0", PromptHash: record.Hash(priorPrompt), Tools: map[string]bool{},
		},
	}
	resumeSpec := Spec{
		Key: "agy-recover-next", Executor: "antigravity", Persistent: true,
		SessionID: stoppedBinding.ID, ResumeFrom: key, ResumeProvider: convID, Prompt: "continue",
	}
	if got, err := s.providerRecovery(context.Background(), resumeSpec, source); err != nil || got != workspace {
		t.Fatalf("providerRecovery(antigravity valid): %+v %v", got, err)
	}

	changedModel := resumeSpec
	changedModel.Model = "other-model"
	if _, err := s.providerRecovery(context.Background(), changedModel, source); err == nil || err.Error() != "SESSION_RECOVERY_BINDING_CONFLICT" {
		t.Fatalf("antigravity disallowed model change err=%v", err)
	}

	// Corrupt transcript into an unfinished turn -> recovery must fail closed.
	writeAntigravityExecutionTranscript(t, providerHome, convID, []string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONContent(priorPrompt) + `\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"RUNNING","content":"incomplete"}`,
	})
	if _, err := s.providerRecovery(context.Background(), resumeSpec, source); err == nil || err.Error() != "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("incomplete recovery transcript err=%v", err)
	}
}

func TestAntigravityTranscriptTailReconcileAndRecovery(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	s, binding := sessionFixture(t)
	snapshot, scope, scoped, err := process.PaneSnapshot(binding.PID)
	if err != nil {
		t.Skip("pane snapshot unavailable")
	}
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	userHome, providerHome := makePrivateAntigravityHome(t)
	t.Setenv("HOME", userHome)

	binding.ProviderID = convID
	binding.ProviderHome = providerHome
	binding.ProviderHomeProof = sessionDirectoryProof(providerHome)
	binding.Scope, binding.Processes = scope, scoped
	binding.ForeignProcesses = map[int]string{}
	descendants := process.Descendants(snapshot, binding.PID)
	for pid, token := range scoped {
		if descendants[pid] == "" {
			binding.ForeignProcesses[pid] = token
		}
	}

	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}

	key := "agy-reconcile-key"
	dir, err := s.directory(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Key: key, Executor: "antigravity", Persistent: true, Directory: workspace.Directory, Prompt: "verify reconciliation"}
	prompt := record.SessionPrompt(dir, spec)
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	receipt := Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding}
	if err := s.writeExecutionReceipt(dir, receipt); err != nil {
		t.Fatal(err)
	}

	// Incomplete transcript must fail closed in Status (keeps running).
	writeAntigravityExecutionTranscript(t, providerHome, convID, []string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n` + escapeJSONContent(prompt) + `\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"RUNNING","content":"working"}`,
	})
	statePath, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	state := record.Lifecycle{
		Binding: binding, Executor: "antigravity", Workspace: &workspace, State: "busy",
		LaunchKey: key, TurnID: "step-0", PromptHash: record.Hash(prompt), Tools: map[string]bool{},
		UpdatedMS: time.Now().UnixMilli(),
	}
	if err := journal.Write(statePath, state); err != nil {
		t.Fatal(err)
	}
	status, err := s.Status(key)
	if err != nil || status.State != "running" || status.Result != nil {
		t.Fatalf("incomplete transcript must stay running: %+v %v", status, err)
	}

	// Settled transcript reconciles lost Stop callback via ReconcileStatus.
	writeAntigravityExecutionTranscript(t, providerHome, convID, []string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONContent(prompt) + `\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:30:02Z","content":"Reconciled answer."}`,
	})
	status, err = s.Status(key)
	if err != nil || status.State != "succeeded" || status.Result == nil || status.Result.Summary != "Reconciled answer." || status.Result.InputStopped == nil || !*status.Result.InputStopped {
		t.Fatalf("ReconcileStatus failed: %+v %v", status, err)
	}

	// StoppedTranscriptTail reads assistant excerpt from transcript.jsonl.
	tail, err := s.StoppedTranscriptTail(key, status)
	if err != nil || tail.Text != "Reconciled answer." {
		t.Fatalf("StoppedTranscriptTail: %+v %v", tail, err)
	}

	// Explicit ReconcileSession settles an unknown execution when writer ownership and transcript hold.
	reconcileKey := "agy-explicit-reconcile"
	reconcileDir, err := s.directory(reconcileKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(reconcileDir, 0700); err != nil {
		t.Fatal(err)
	}
	reconcileSpec := Spec{Key: reconcileKey, Executor: "antigravity", Persistent: true, Directory: workspace.Directory, Prompt: "explicit reconcile"}
	reconcilePrompt := record.SessionPrompt(reconcileDir, reconcileSpec)
	if err := journal.Write(filepath.Join(reconcileDir, "spec.json"), reconcileSpec); err != nil {
		t.Fatal(err)
	}
	if err := s.writeExecutionReceipt(reconcileDir, Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding}); err != nil {
		t.Fatal(err)
	}
	writerRoot, unlockWriter, err := s.lockWorkspaceWriter(context.Background(), workspace.Directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := recordWorkspaceWriter(writerRoot, reconcileKey); err != nil {
		unlockWriter()
		t.Fatal(err)
	}
	unlockWriter()
	writeAntigravityExecutionTranscript(t, providerHome, convID, []string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONContent(prompt) + `\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:30:02Z","content":"Reconciled answer."}`,
		`{"step_index":2,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:31:00Z","content":"<USER_REQUEST>\n` + escapeJSONContent(reconcilePrompt) + `\n</USER_REQUEST>"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:31:02Z","content":"Explicitly reconciled."}`,
	})
	unknownState := record.Lifecycle{
		Binding: binding, Executor: "antigravity", Workspace: &workspace, State: "unknown",
		UnknownReason: "SESSION_INTERRUPTED", LaunchKey: reconcileKey, TurnID: "step-2",
		PromptHash: record.Hash(reconcilePrompt), Tools: map[string]bool{}, UpdatedMS: time.Now().UnixMilli(),
	}
	if err := journal.Write(statePath, unknownState); err != nil {
		t.Fatal(err)
	}
	reconciled, err := s.ReconcileSession(context.Background(), reconcileKey)
	if err != nil || reconciled.State != "succeeded" || reconciled.Result == nil || reconciled.Result.Summary != "Explicitly reconciled." {
		t.Fatalf("ReconcileSession failed: %+v %v", reconciled, err)
	}

	// VerifyRecoveryTranscript passes providerRecovery for a stopped prior session.
	stoppedBinding := SessionBinding{
		ID: "old-agy", Name: "old-agy", PID: 1073741824, ProviderID: convID,
		Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
		ProviderHome: providerHome, ProviderHomeProof: sessionDirectoryProof(providerHome),
		Scope:     "/sys/fs/cgroup/roami-disposable-proof/roami-native-pane-00000000-0000-4000-8000-000000000009.scope",
		Processes: map[int]string{1073741824: "fixture-token"},
	}
	if !providerStopped(stoppedBinding) {
		t.Skip("saved scope/proc proof unavailable")
	}
	stopped := true
	priorResult := Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped}
	if err := journal.Write(filepath.Join(reconcileDir, "result.json"), priorResult); err != nil {
		t.Fatal(err)
	}
	source := providerRecoverySource{
		Spec:    reconcileSpec,
		Receipt: Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding},
		Lifecycle: record.Lifecycle{
			Binding: stoppedBinding, Executor: "antigravity", Workspace: &workspace, State: "idle",
			CompletedKey: reconcileKey, TurnID: "step-2", PromptHash: record.Hash(reconcilePrompt), Tools: map[string]bool{},
		},
	}
	resumeSpec := Spec{
		Key: "agy-recover-next", Executor: "antigravity", Persistent: true,
		SessionID: stoppedBinding.ID, ResumeFrom: reconcileKey, ResumeProvider: convID, Prompt: "continue",
	}
	if got, err := s.providerRecovery(context.Background(), resumeSpec, source); err != nil || got != workspace {
		t.Fatalf("providerRecovery(antigravity): %+v %v", got, err)
	}
}

func TestAntigravityServiceRunPersistentDispatch(t *testing.T) {
	if _, _, _, err := process.PaneSnapshot(os.Getpid()); err != nil {
		t.Skip("persistent runner dispatch requires pane process snapshot scope")
	}
	for _, mode := range []string{"initial", "resume"} {
		t.Run(mode, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "agy-exec-marker.json")
			cmd := persistentHelperCmd(t, "TestAntigravityPersistentRunHelperProcess")
			cmd.Env = append(os.Environ(),
				"ROAMI_AGY_PERSISTENT_MODE="+mode,
				"ROAMI_AGY_EXEC_MARKER="+marker,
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
				Argv []string `json:"argv"`
				Cwd  string   `json:"cwd"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("invalid marker JSON: %v (%s)", err, raw)
			}
			if slices.Contains(got.Argv, "stream-json") || !slices.Contains(got.Argv, "--settings") || !slices.Contains(got.Argv, "--add-dir") {
				t.Fatalf("unexpected resident TUI argv (%s): %q", mode, got.Argv)
			}
			if len(got.Argv) < 2 || got.Argv[len(got.Argv)-2] != "--prompt-interactive" || !strings.Contains(got.Argv[len(got.Argv)-1], "run "+mode) {
				t.Fatalf("missing --prompt-interactive prompt (%s): %q", mode, got.Argv)
			}
			if mode == "resume" {
				idx := slices.Index(got.Argv, "--conversation")
				if idx < 0 || idx+1 >= len(got.Argv) || got.Argv[idx+1] != "a1b2c3d4-1234-5678-9abc-0123456789ab" {
					t.Fatalf("resume missing --conversation: %q", got.Argv)
				}
			}
		})
	}
}

func TestAntigravityPersistentRunHelperProcess(t *testing.T) {
	mode := os.Getenv("ROAMI_AGY_PERSISTENT_MODE")
	marker := os.Getenv("ROAMI_AGY_EXEC_MARKER")
	if mode == "" || marker == "" {
		return
	}
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	s, binding := sessionFixture(t)
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	userHome, providerHome := makePrivateAntigravityHome(t)
	t.Setenv("HOME", userHome)
	t.Setenv("GEMINI_API_KEY", "")
	if err := os.WriteFile(filepath.Join(providerHome, "antigravity-oauth-token"), []byte("oauth-ready"), 0600); err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	fakeAntigravityBinary(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var spec Spec
	if mode == "initial" {
		spec = Spec{Key: "agy-exec-init", Executor: "antigravity", Persistent: true, Directory: workspace.Directory, Model: "gemini-4-neon-high", Permission: "auto", Prompt: "run initial"}
	} else {
		stoppedBinding := SessionBinding{
			ID: "old-agy-session", Name: "old-agy-session", PID: 1073741824, ProviderID: convID,
			Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
			ProviderHome: providerHome, ProviderHomeProof: sessionDirectoryProof(providerHome),
			Scope:     "/sys/fs/cgroup/roami-disposable-proof/roami-native-pane-00000000-0000-4000-8000-000000000010.scope",
			Processes: map[int]string{1073741824: "fixture-token"},
		}
		priorSpec := Spec{Key: "agy-exec-prior", Executor: "antigravity", Persistent: true, Directory: workspace.Directory, Model: "gemini-4-neon-high", Permission: "auto", Prompt: "prior prompt"}
		priorDir, _ := s.directory(priorSpec.Key)
		if err := os.MkdirAll(priorDir, 0700); err != nil {
			t.Fatal(err)
		}
		priorPrompt := record.SessionPrompt(priorDir, priorSpec)
		writeAntigravityExecutionTranscript(t, providerHome, convID, []string{
			`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONContent(priorPrompt) + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:30:05Z","content":"prior done"}`,
		})
		stopped := true
		priorReceipt := Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding}
		priorState := record.Lifecycle{
			Binding: stoppedBinding, Executor: "antigravity", Model: "gemini-4-neon-high", Permission: "auto",
			Workspace: &workspace, State: "idle", CompletedKey: priorSpec.Key, TurnID: "step-0",
			PromptHash: record.Hash(priorPrompt), Tools: map[string]bool{},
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
			Key: "agy-exec-resume", Executor: "antigravity", Persistent: true,
			SessionID: stoppedBinding.ID, ResumeFrom: priorSpec.Key, ResumeProvider: convID, Prompt: "run resume",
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

func TestAntigravityConcurrentCancelNeverOverwrittenBySucceeded(t *testing.T) {
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	s, binding := sessionFixture(t)
	snapshot, scope, scoped, err := process.PaneSnapshot(binding.PID)
	if err != nil {
		t.Skipf("pane process snapshot unavailable in environment: %v", err)
	}
	_, providerHome := makePrivateAntigravityHome(t)
	binding.ProviderID = convID
	binding.HostProof = sessionHostProof()
	binding.DirectoryProof = sessionDirectoryProof(binding.Directory)
	binding.ProviderHome = providerHome
	binding.ProviderHomeProof = sessionDirectoryProof(providerHome)
	binding.Scope = scope
	binding.Processes = scoped
	binding.ForeignProcesses = map[int]string{}
	descendants := process.Descendants(snapshot, binding.PID)
	for pid, token := range scoped {
		if descendants[pid] == "" {
			binding.ForeignProcesses[pid] = token
		}
	}
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	statePath, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}

	for _, mode := range []string{"busy", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			for round := range 20 {
				key := fmt.Sprintf("agy-race-%s-%d", mode, round)
				dir, err := s.directory(key)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				spec := Spec{Key: key, Executor: "antigravity", Persistent: true, Directory: workspace.Directory, Prompt: fmt.Sprintf("race %s %d", mode, round)}
				prompt := record.SessionPrompt(dir, spec)
				if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
					t.Fatal(err)
				}
				receipt := Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding}
				if err := s.writeExecutionReceipt(dir, receipt); err != nil {
					t.Fatal(err)
				}
				writeAntigravityExecutionTranscript(t, providerHome, convID, []string{
					`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONContent(prompt) + `\n</USER_REQUEST>"}`,
					`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:30:02Z","content":"Finished answer."}`,
				})
				if mode == "unknown" {
					writerRoot, unlockWriter, err := s.lockWorkspaceWriter(context.Background(), workspace.Directory)
					if err != nil {
						t.Fatal(err)
					}
					if err := recordWorkspaceWriter(writerRoot, key); err != nil {
						unlockWriter()
						t.Fatal(err)
					}
					unlockWriter()
				}
				state := record.Lifecycle{
					Binding: binding, Executor: "antigravity", Workspace: &workspace, State: mode,
					LaunchKey: key, TurnID: "step-0", PromptHash: record.Hash(prompt), Tools: map[string]bool{},
					UpdatedMS: time.Now().UnixMilli(),
				}
				if mode == "unknown" {
					state.UnknownReason = "SESSION_INTERRUPTED"
				}
				if err := journal.Write(statePath, state); err != nil {
					t.Fatal(err)
				}

				start := make(chan struct{})
				var wg sync.WaitGroup
				var cancelStatus Status
				var cancelErr error
				var reconcileErr error

				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					if mode == "busy" {
						_, reconcileErr = s.Status(key)
					} else {
						_, reconcileErr = s.ReconcileSession(context.Background(), key)
					}
				}()
				go func() {
					defer wg.Done()
					<-start
					initial := Status{Receipt: receipt}
					if mode == "busy" {
						initial.State = "running"
					} else {
						initial.State = "unknown"
					}
					cancelStatus, cancelErr = s.cancelSession(key, initial)
				}()
				close(start)
				wg.Wait()

				if cancelErr != nil {
					t.Fatalf("round %d cancelSession err=%v", round, cancelErr)
				}
				if reconcileErr != nil && reconcileErr.Error() != "SESSION_RECONCILIATION_EVIDENCE_CHANGED" {
					t.Fatalf("round %d unexpected reconcile err=%v", round, reconcileErr)
				}
				_, cancelStatErr := os.Stat(filepath.Join(dir, "cancel.json"))
				hasCancel := cancelStatErr == nil
				var res Result
				hasResult := journal.Read(filepath.Join(dir, "result.json"), &res) == nil

				if hasCancel && hasResult && res.State == "succeeded" {
					t.Fatalf("round %d (%s): succeeded result overwrote concurrent cancel.json", round, mode)
				}
				if hasResult && res.State == "succeeded" {
					if hasCancel {
						t.Fatalf("round %d (%s): cancel.json coexists with succeeded result", round, mode)
					}
					if cancelStatus.Result == nil || cancelStatus.Result.State != "succeeded" {
						t.Fatalf("round %d (%s): cancelSession after settled result returned %+v", round, mode, cancelStatus)
					}
				}
				if hasCancel && !hasResult {
					// Subsequent settle must observe cancel.json and settle as cancelled.
					var settled Status
					var err error
					if mode == "busy" {
						settled, err = s.Status(key)
					} else {
						settled, err = s.ReconcileSession(context.Background(), key)
					}
					if err != nil || settled.Result == nil || settled.Result.State != "cancelled" {
						t.Fatalf("round %d (%s): follow-up settle after cancel=%+v err=%v", round, mode, settled, err)
					}
				}
			}
		})
	}
}

func escapeJSONContent(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}
