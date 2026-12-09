package agentexecution

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/pi"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func fakePiBinary(t *testing.T, markerPath string) string {
	t.Helper()
	binDir := t.TempDir()
	path := filepath.Join(binDir, "pi")
	script := `#!/usr/bin/env python3
import json, os, sys
if sys.argv[1:] == ["--help"]:
    print("Usage: pi [options]\n  --extension, -e <path>\n  --session-dir <dir>")
    sys.exit(0)
if sys.argv[1:] == ["--version"]:
    print("1.5.2")
    sys.exit(0)
marker = os.environ.get("ROAMI_PI_EXEC_MARKER", ` + jsonString(markerPath) + `)
if marker:
    with open(marker, "w") as f:
        json.dump({"argv": sys.argv[1:], "cwd": os.getcwd(), "pi_dir": os.environ.get("PI_CODING_AGENT_DIR", "")}, f)
sys.exit(0)
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func jsonString(value string) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func writePiTranscriptEntries(t *testing.T, piHome, workdir, convID string, entries []any) string {
	t.Helper()
	canonicalDir, err := record.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	encoded := "--" + strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(strings.TrimLeft(canonicalDir, "/\\")) + "--"
	dir := filepath.Join(piHome, "sessions", encoded)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, item := range entries {
		raw, _ := json.Marshal(item)
		out.Write(raw)
		out.WriteByte('\n')
	}
	path := filepath.Join(dir, "2026-12-09T10-00-00-000Z_"+convID+".jsonl")
	if err := os.WriteFile(path, []byte(out.String()), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writePiTranscriptFixture(t *testing.T, piHome, workdir, convID, turnID, prompt, reply string) string {
	t.Helper()
	canonicalDir, err := record.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	return writePiTranscriptEntries(t, piHome, workdir, convID, []any{
		map[string]any{"type": "session", "version": 3, "id": convID, "timestamp": "2026-12-09T10:00:00.000Z", "cwd": canonicalDir},
		map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt}},
		map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": []map[string]any{{"type": "text", "text": reply}}}},
		map[string]any{"type": "custom", "customType": pi.SettlementEntryType, "id": "s1", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "data": map[string]any{
			"version": 1, "sessionId": convID, "turnId": turnID, "aborted": false, "stopReason": "stop", "outcome": "succeeded",
		}},
	})
}

func TestPiResidentTUIAdapterRegistrationAndCapabilities(t *testing.T) {
	if !slices.Contains(ResidentTUIAdapterKinds(), "pi") {
		t.Fatalf("ResidentTUIAdapterKinds()=%v missing pi", ResidentTUIAdapterKinds())
	}
	adapter, ok := residentTUIAdapter("pi")
	if !ok || adapter.Kind() != "pi" || !adapter.SupportsResidentTUI() {
		t.Fatalf("residentTUIAdapter(pi) = %v, %v", adapter, ok)
	}
	if _, exempt := adapter.(ForeignCompletionExemptor); exempt {
		t.Fatal("pi adapter must never implement ForeignCompletionExemptor")
	}
	if _, ok := adapter.(EventConversationIDValidator); !ok {
		t.Fatal("pi adapter must implement EventConversationIDValidator")
	}
	envKey, fallback := adapter.HomeProfile()
	if envKey != "PI_CODING_AGENT_DIR" || fallback != filepath.Join(".pi", "agent") {
		t.Fatalf("HomeProfile() = %q, %q", envKey, fallback)
	}
	cfg, err := HookConfiguration("/usr/local/bin/roami", "pi")
	if err != nil || cfg["executor"] != "pi" || cfg["flag"] != "--extension" {
		t.Fatalf("HookConfiguration(pi) = %#v, %v", cfg, err)
	}
}

func TestPiAdapterPrepareInteractiveBuildLaunchAndResume(t *testing.T) {
	root := t.TempDir()
	piHome := filepath.Join(root, "pi-home")
	workdir := filepath.Join(root, "work")
	if err := os.MkdirAll(workdir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", piHome)

	marker := filepath.Join(root, "args.json")
	bin := fakePiBinary(t, marker)
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))

	adapter, _ := residentTUIAdapter("pi")
	ac := spawn.DefaultAgentConfig(workdir)
	ac.Kind, ac.Interactive, ac.Model, ac.SessionUUID = "pi", true, "anthropic/claude-sonnet-4-5", "pi-session-123"
	rt := runtime.Runtime{HomeDir: root, DataDir: root}

	prepared, hasHooks, err := adapter.PrepareInteractive(rt, ac)
	if err != nil || !hasHooks {
		t.Fatalf("PrepareInteractive = hooks:%v err:%v", hasHooks, err)
	}

	promptFile := filepath.Join(root, "prompt.txt")
	dashPrompt := "--starts-with-dash\nsecond line $(must-not-run)"
	if err := os.WriteFile(promptFile, []byte(dashPrompt), 0600); err != nil {
		t.Fatal(err)
	}

	launchCmd := adapter.BuildLaunch(prepared, promptFile)
	if strings.Contains(launchCmd, "--print") {
		t.Fatalf("interactive Pi launch passed --print: %s", launchCmd)
	}
	if out, err := exec.Command("/bin/sh", "-c", launchCmd).CombinedOutput(); err != nil {
		t.Fatalf("launch exec failed: %v %s", err, out)
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	var launched struct {
		Argv []string `json:"argv"`
	}
	if err := json.Unmarshal(raw, &launched); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(launched.Argv, "--model") || !slices.Contains(launched.Argv, "anthropic/claude-sonnet-4-5") ||
		!slices.Contains(launched.Argv, "--session-id") || !slices.Contains(launched.Argv, "pi-session-123") ||
		!slices.Contains(launched.Argv, "--extension") || !slices.Contains(launched.Argv, "--session-dir") ||
		launched.Argv[len(launched.Argv)-2] != "--" || launched.Argv[len(launched.Argv)-1] != dashPrompt {
		t.Fatalf("unexpected Pi launch argv: %q", launched.Argv)
	}

	resumeCmd := adapter.BuildResume(prepared, "pi-session-resumed", promptFile)
	if strings.Contains(resumeCmd, "--print") || strings.Contains(resumeCmd, "--session-id") {
		t.Fatalf("Pi resume included --print or --session-id: %s", resumeCmd)
	}
	if out, err := exec.Command("/bin/sh", "-c", resumeCmd).CombinedOutput(); err != nil {
		t.Fatalf("resume exec failed: %v %s", err, out)
	}
	raw, err = os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &launched); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(launched.Argv, "--session-id") || !slices.Contains(launched.Argv, "--session") ||
		!slices.Contains(launched.Argv, "pi-session-resumed") || !slices.Contains(launched.Argv, "--extension") ||
		!slices.Contains(launched.Argv, "--session-dir") ||
		launched.Argv[len(launched.Argv)-2] != "--" || launched.Argv[len(launched.Argv)-1] != dashPrompt {
		t.Fatalf("unexpected Pi resume argv: %q", launched.Argv)
	}
}

func TestPiAdapterNormalizeEventsNestedToolsCancelDenialAndForeignCompletion(t *testing.T) {
	s, binding := fakePaneService(t)
	adapter, _ := residentTUIAdapter("pi")

	// Reject unsafe/traversal conversation IDs at event observation boundary.
	for _, badID := range []string{"", "../etc/passwd", "foo/bar", "a..b", "-bad"} {
		if adapter.ValidConversationID(badID) {
			t.Fatalf("ValidConversationID(%q) = true", badID)
		}
		if err := s.ObserveSessionEvent(context.Background(), "pi", binding.Pane, SessionEvent{
			Type: "session_start", ProviderID: badID,
		}); err == nil || err.Error() != "INVALID_SESSION_EVENT" {
			t.Fatalf("ObserveSessionEvent(%q) err=%v", badID, err)
		}
	}

	// Non-terminal events are ignored.
	for _, nonTerminal := range []string{"turn_start", "turn_end", "agent_start", "agent_end"} {
		_, completed, ignore := adapter.NormalizeEvent(SessionEvent{Type: nonTerminal, ProviderID: "pi-1", TurnID: "t1"})
		if completed || !ignore {
			t.Fatalf("NormalizeEvent(%s) = completed:%v ignore:%v", nonTerminal, completed, ignore)
		}
	}

	// Aborted/error/length/deferred/missing-aborted agent_settled becomes Interrupt, never completed.
	for _, tc := range []struct{ source, notif string }{
		{"aborted", "aborted"},
		{"error", "failed"},
		{"length", "length"},
		{"deferred", "deferred"},
		{"invalid_aborted", "missing_aborted"},
		{"stop", "missing_aborted"},
		{"", ""},
	} {
		norm, completed, ignore := adapter.NormalizeEvent(SessionEvent{
			Type: "agent_settled", Source: tc.source, NotificationType: tc.notif,
			ProviderID: "pi-1", TurnID: "t1",
		})
		if completed || ignore || norm.Hook != "Interrupt" {
			t.Fatalf("NormalizeEvent(agent_settled %+v) = hook:%q completed:%v ignore:%v", tc, norm.Hook, completed, ignore)
		}
	}

	// Only explicit stop + succeeded completes.
	if _, completed, ignore := adapter.NormalizeEvent(SessionEvent{
		Type: "agent_settled", Source: "stop", NotificationType: "succeeded",
		ProviderID: "pi-1", TurnID: "t1",
	}); !completed || ignore {
		t.Fatal("explicit non-aborted stop did not complete")
	}

	// Full lifecycle with nested tool tracking + cancel denial + foreign completion rejection.
	key := "pi-nested-cancel"
	dir, _ := s.directory(key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Key: key, Executor: "pi", Persistent: true, Directory: binding.Directory, Prompt: "hello pi"}
	prompt := record.SessionPrompt(dir, spec)
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}

	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(path, record.Lifecycle{
		Binding: binding, Executor: "pi", State: "submitting", LaunchKey: key, Tools: map[string]bool{},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "pi", binding.Pane, SessionEvent{
		Type: "before_agent_start", ProviderID: "pi-root-1", TurnID: "turn-1", Prompt: prompt,
	}); err != nil {
		t.Fatal(err)
	}
	// Top-level tool and nested child tool.
	if err := s.ObserveSessionEvent(context.Background(), "pi", binding.Pane, SessionEvent{
		Type: "tool_call", ProviderID: "pi-root-1", TurnID: "turn-1", ToolID: "call-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "pi", binding.Pane, SessionEvent{
		Type: "tool_call", Source: "call-1", ProviderID: "pi-root-1", TurnID: "turn-1", ToolID: "call-1/1",
	}); err != nil {
		t.Fatal(err)
	}
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if !state.Tools["call-1"] || !state.Tools["nested:call-1:call-1/1"] {
		t.Fatalf("nested tool ID not tracked with parent scope: %+v", state.Tools)
	}

	// Cancel request must deny a new nested tool call with SESSION_TASK_CANCEL_REQUESTED.
	if err := journal.Write(filepath.Join(dir, "cancel.json"), map[string]bool{"cancel": true}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "pi", binding.Pane, SessionEvent{
		Type: "tool_call", Source: "call-1", ProviderID: "pi-root-1", TurnID: "turn-1", ToolID: "call-1/2",
	}); err == nil || err.Error() != "SESSION_TASK_CANCEL_REQUESTED" {
		t.Fatalf("nested tool call was not denied on cancel: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "cancel.json"))

	if err := s.ObserveSessionEvent(context.Background(), "pi", binding.Pane, SessionEvent{
		Type: "tool_execution_end", Source: "call-1", ProviderID: "pi-root-1", TurnID: "turn-1", ToolID: "call-1/1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "pi", binding.Pane, SessionEvent{
		Type: "tool_execution_end", ProviderID: "pi-root-1", TurnID: "turn-1", ToolID: "call-1",
	}); err != nil {
		t.Fatal(err)
	}

	// Foreign completion must invalidate session with SESSION_PROVIDER_CHANGED (not exempted).
	if err := s.ObserveSessionEvent(context.Background(), "pi", binding.Pane, SessionEvent{
		Type: "agent_settled", Source: "stop", NotificationType: "succeeded",
		ProviderID: "pi-foreign-2", TurnID: "turn-9",
		Inputs: []string{prompt}, LastAssistant: "spoofed",
	}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.State != "unknown" || state.UnknownReason != "SESSION_PROVIDER_CHANGED" || state.ProviderConflict == nil || state.ProviderConflict.ProviderID != "pi-foreign-2" {
		t.Fatalf("foreign Pi completion was not rejected: %+v", state)
	}
}

func TestPiAdapterStatusAndSessionReconciliationAndTail(t *testing.T) {
	if _, _, _, err := process.PaneSnapshot(os.Getpid()); err != nil {
		t.Skip("process snapshot scope required")
	}
	s, binding := sessionFixture(t)
	piHome := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piHome)

	snapshot, scope, scoped, err := process.PaneSnapshot(binding.PID)
	if err != nil {
		t.Fatal(err)
	}
	binding.Scope, binding.Processes = scope, scoped
	binding.ForeignProcesses = map[int]string{}
	descendants := process.Descendants(snapshot, binding.PID)
	for pid, token := range scoped {
		if descendants[pid] == "" {
			binding.ForeignProcesses[pid] = token
		}
	}
	binding.ProviderID = "pi-reconcile-1"
	binding.ProviderHome = piHome
	binding.ProviderHomeProof = sessionDirectoryProof(piHome)

	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	canonicalDir, _ := record.CanonicalDirectory(binding.Directory)

	// Case 1 (P0-1): busy state with assistant stopReason="stop" but NO roami.settlement marker must stay running.
	keyBusy := "pi-busy-no-marker"
	specBusy := Spec{Key: keyBusy, Executor: "pi", Persistent: true, Directory: binding.Directory, Prompt: "Wait for settle"}
	dirBusy, _ := s.directory(keyBusy)
	if err := os.MkdirAll(dirBusy, 0700); err != nil {
		t.Fatal(err)
	}
	promptBusy := record.SessionPrompt(dirBusy, specBusy)
	writePiTranscriptEntries(t, piHome, binding.Directory, binding.ProviderID, []any{
		map[string]any{"type": "session", "version": 3, "id": binding.ProviderID, "cwd": canonicalDir},
		map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": promptBusy}},
		map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "Not settled yet"}},
	})
	receiptBusy := Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding}
	_ = journal.Write(filepath.Join(dirBusy, "spec.json"), specBusy)
	_ = journal.Write(filepath.Join(dirBusy, "receipt.json"), receiptBusy)
	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	_ = journal.Write(path, record.Lifecycle{
		Binding: binding, Executor: "pi", Workspace: &workspace,
		State: "busy", LaunchKey: keyBusy, TurnID: "turn-busy", PromptHash: record.Hash(promptBusy),
		Tools: map[string]bool{},
	})
	stBusy, err := s.Status(keyBusy)
	if err != nil || stBusy.State != "running" || stBusy.Result != nil {
		t.Fatalf("busy run settled before roami.settlement marker: %+v err=%v", stBusy, err)
	}

	// Case 2 (P1-1): lost nested PostToolUse reconciles cleanly once parent toolResult + roami.settlement exist.
	key := "pi-reconcile-key"
	spec := Spec{Key: key, Executor: "pi", Persistent: true, Directory: binding.Directory, Prompt: "Fix bug"}
	dir, _ := s.directory(key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	prompt := record.SessionPrompt(dir, spec)
	writePiTranscriptEntries(t, piHome, binding.Directory, binding.ProviderID, []any{
		map[string]any{"type": "session", "version": 3, "id": binding.ProviderID, "cwd": canonicalDir},
		map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt}},
		map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []map[string]any{{"type": "toolCall", "id": "call-1", "name": "codemode"}}}},
		map[string]any{"type": "message", "id": "r1", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "message": map[string]any{
			"role": "toolResult", "toolCallId": "call-1", "content": "ok",
			"nestedCalls": map[string]any{"complete": true, "calls": []map[string]any{{"id": "call-1/1", "status": "ok"}}},
		}},
		map[string]any{"type": "message", "id": "a2", "parentId": "r1", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": []map[string]any{{"type": "text", "text": "Bug fixed cleanly"}}}},
		map[string]any{"type": "custom", "customType": pi.SettlementEntryType, "id": "s1", "parentId": "a2", "timestamp": "2026-12-09T10:00:05.000Z", "data": map[string]any{
			"version": 1, "sessionId": binding.ProviderID, "turnId": "turn-1", "aborted": false, "stopReason": "stop", "outcome": "succeeded",
		}},
	})

	receipt := Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding}
	_ = journal.Write(filepath.Join(dir, "spec.json"), spec)
	_ = journal.Write(filepath.Join(dir, "receipt.json"), receipt)
	state := record.Lifecycle{
		Binding: binding, Executor: "pi", Workspace: &workspace,
		State: "unknown", UnknownReason: "SESSION_COMPLETION_MISMATCH",
		LaunchKey: key, TurnID: "turn-1", PromptHash: record.Hash(prompt),
		Tools: map[string]bool{"nested:call-1:call-1/1": true},
	}
	_ = journal.Write(path, state)

	status, err := s.Status(key)
	if err != nil || status.State != "succeeded" || status.Result == nil || status.Result.Summary != "Bug fixed cleanly" {
		t.Fatalf("Status reconciliation (lost nested PostToolUse) = %+v err=%v", status, err)
	}
	if status.Result.InputStopped == nil || !*status.Result.InputStopped || status.Result.OutcomeKnown == nil || !*status.Result.OutcomeKnown {
		t.Fatalf("missing stop proofs: %+v", status.Result)
	}

	tail, err := s.StoppedTranscriptTail(key, status)
	if err != nil || !strings.Contains(tail.Text, "Bug fixed cleanly") {
		t.Fatalf("StoppedTranscriptTail = %+v err=%v", tail, err)
	}

	// Case 2b (Round-2 P1-1): nestedCalls.complete == false with dropped child and lost PostToolUse
	// must fail closed and never settle as succeeded.
	keyTrunc := "pi-nested-incomplete-key"
	specTrunc := Spec{Key: keyTrunc, Executor: "pi", Persistent: true, Directory: binding.Directory, Prompt: "Run large codemode batch"}
	dirTrunc, _ := s.directory(keyTrunc)
	if err := os.MkdirAll(dirTrunc, 0700); err != nil {
		t.Fatal(err)
	}
	promptTrunc := record.SessionPrompt(dirTrunc, specTrunc)
	bindingTrunc := binding
	bindingTrunc.ProviderID = "pi-reconcile-nested-incomplete"
	writePiTranscriptEntries(t, piHome, binding.Directory, bindingTrunc.ProviderID, []any{
		map[string]any{"type": "session", "version": 3, "id": bindingTrunc.ProviderID, "cwd": canonicalDir},
		map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": promptTrunc}},
		map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []map[string]any{{"type": "toolCall", "id": "call-1", "name": "codemode"}}}},
		map[string]any{"type": "message", "id": "r1", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "message": map[string]any{
			"role": "toolResult", "toolCallId": "call-1", "content": "ok",
			"nestedCalls": map[string]any{"complete": false, "calls": []map[string]any{{"id": "call-1/1", "status": "ok"}}},
		}},
		map[string]any{"type": "message", "id": "a2", "parentId": "r1", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": []map[string]any{{"type": "text", "text": "All done"}}}},
		map[string]any{"type": "custom", "customType": pi.SettlementEntryType, "id": "s1", "parentId": "a2", "timestamp": "2026-12-09T10:00:05.000Z", "data": map[string]any{
			"version": 1, "sessionId": bindingTrunc.ProviderID, "turnId": "turn-trunc", "aborted": false, "stopReason": "stop", "outcome": "succeeded",
		}},
	})
	_ = journal.Write(filepath.Join(dirTrunc, "spec.json"), specTrunc)
	_ = journal.Write(filepath.Join(dirTrunc, "receipt.json"), Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &bindingTrunc})
	_ = journal.Write(path, record.Lifecycle{
		Binding: bindingTrunc, Executor: "pi", Workspace: &workspace,
		State: "unknown", UnknownReason: "SESSION_COMPLETION_MISMATCH",
		LaunchKey: keyTrunc, TurnID: "turn-trunc", PromptHash: record.Hash(promptTrunc),
		Tools: map[string]bool{"nested:call-1:call-1/257": true},
	})
	stTrunc, err := s.Status(keyTrunc)
	if err != nil || stTrunc.State != "unknown" || stTrunc.Result != nil {
		t.Fatalf("incomplete nestedCalls settled pending dropped child as succeeded: %+v err=%v", stTrunc, err)
	}

	// Case 3 (P1-2): length stopReason settles cleanly via Status() with PI_OUTPUT_LIMIT_REACHED.
	keyLen := "pi-length-key"
	specLen := Spec{Key: keyLen, Executor: "pi", Persistent: true, Directory: binding.Directory, Prompt: "Write essay"}
	dirLen, _ := s.directory(keyLen)
	if err := os.MkdirAll(dirLen, 0700); err != nil {
		t.Fatal(err)
	}
	promptLen := record.SessionPrompt(dirLen, specLen)
	bindingLen := binding
	bindingLen.ProviderID = "pi-reconcile-length"
	writePiTranscriptEntries(t, piHome, binding.Directory, bindingLen.ProviderID, []any{
		map[string]any{"type": "session", "version": 3, "id": bindingLen.ProviderID, "cwd": canonicalDir},
		map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": promptLen}},
		map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "length", "content": "partial essay"}},
		map[string]any{"type": "custom", "customType": pi.SettlementEntryType, "id": "s1", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "data": map[string]any{
			"version": 1, "sessionId": bindingLen.ProviderID, "turnId": "turn-len", "aborted": false, "stopReason": "length", "outcome": "length",
		}},
	})
	_ = journal.Write(filepath.Join(dirLen, "spec.json"), specLen)
	_ = journal.Write(filepath.Join(dirLen, "receipt.json"), Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &bindingLen})
	_ = journal.Write(path, record.Lifecycle{
		Binding: bindingLen, Executor: "pi", Workspace: &workspace,
		State: "unknown", UnknownReason: "SESSION_INTERRUPTED",
		LaunchKey: keyLen, TurnID: "turn-len", PromptHash: record.Hash(promptLen),
		Tools: map[string]bool{},
	})
	stLen, err := s.Status(keyLen)
	if err != nil || stLen.State != "failed" || stLen.Result == nil || stLen.Result.ErrorCode != "PI_OUTPUT_LIMIT_REACHED" {
		t.Fatalf("length reconciliation = %+v err=%v", stLen, err)
	}

	// Case 3b (P1-2): deferred stopReason settles cleanly via ReconcileSession with PI_RESPONSE_DEFERRED.
	keyDef := "pi-deferred-key"
	specDef := Spec{Key: keyDef, Executor: "pi", Persistent: true, Directory: binding.Directory, Prompt: "Run async batch"}
	dirDef, _ := s.directory(keyDef)
	if err := os.MkdirAll(dirDef, 0700); err != nil {
		t.Fatal(err)
	}
	promptDef := record.SessionPrompt(dirDef, specDef)
	bindingDef := binding
	bindingDef.ProviderID = "pi-reconcile-deferred"
	writePiTranscriptEntries(t, piHome, binding.Directory, bindingDef.ProviderID, []any{
		map[string]any{"type": "session", "version": 3, "id": bindingDef.ProviderID, "cwd": canonicalDir},
		map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": promptDef}},
		map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "deferred", "content": []any{}}},
		map[string]any{"type": "custom", "customType": pi.SettlementEntryType, "id": "s1", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "data": map[string]any{
			"version": 1, "sessionId": bindingDef.ProviderID, "turnId": "turn-def", "aborted": false, "stopReason": "deferred", "outcome": "deferred",
		}},
	})
	leaseDef, err := s.claimWorkspace(context.Background(), binding.Directory, keyDef)
	if err != nil {
		t.Fatal(err)
	}
	leaseDef()
	_ = journal.Write(filepath.Join(dirDef, "spec.json"), specDef)
	_ = journal.Write(filepath.Join(dirDef, "receipt.json"), Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &bindingDef})
	_ = journal.Write(path, record.Lifecycle{
		Binding: bindingDef, Executor: "pi", Workspace: &workspace,
		State: "unknown", UnknownReason: "SESSION_INTERRUPTED",
		LaunchKey: keyDef, TurnID: "turn-def", PromptHash: record.Hash(promptDef),
		Tools: map[string]bool{},
	})
	stDef, err := s.ReconcileSession(context.Background(), keyDef)
	if err != nil || stDef.Result == nil || stDef.Result.State != "failed" || stDef.Result.ErrorCode != "PI_RESPONSE_DEFERRED" {
		t.Fatalf("deferred ReconcileSession = %+v err=%v", stDef, err)
	}

	// Case 3c (P0-2): original turn-1 aborted, later same prompt turn-2 succeeded; Status(key1) must NOT settle as succeeded.
	keyDup := "pi-same-prompt-dup"
	specDup := Spec{Key: keyDup, Executor: "pi", Persistent: true, Directory: binding.Directory, Prompt: "Repeated command"}
	dirDup, _ := s.directory(keyDup)
	if err := os.MkdirAll(dirDup, 0700); err != nil {
		t.Fatal(err)
	}
	promptDup := record.SessionPrompt(dirDup, specDup)
	bindingDup := binding
	bindingDup.ProviderID = "pi-reconcile-dup"
	writePiTranscriptEntries(t, piHome, binding.Directory, bindingDup.ProviderID, []any{
		map[string]any{"type": "session", "version": 3, "id": bindingDup.ProviderID, "cwd": canonicalDir},
		map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": promptDup}},
		map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "aborted", "content": []any{}}},
		map[string]any{"type": "custom", "customType": pi.SettlementEntryType, "id": "s1", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "data": map[string]any{
			"version": 1, "sessionId": bindingDup.ProviderID, "turnId": "turn-orig", "aborted": true, "stopReason": "aborted", "outcome": "aborted",
		}},
		map[string]any{"type": "message", "id": "u2", "parentId": "s1", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "user", "content": promptDup}},
		map[string]any{"type": "message", "id": "a2", "parentId": "u2", "timestamp": "2026-12-09T10:00:05.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "Retry succeeded"}},
		map[string]any{"type": "custom", "customType": pi.SettlementEntryType, "id": "s2", "parentId": "a2", "timestamp": "2026-12-09T10:00:06.000Z", "data": map[string]any{
			"version": 1, "sessionId": bindingDup.ProviderID, "turnId": "turn-retry", "aborted": false, "stopReason": "stop", "outcome": "succeeded",
		}},
	})
	_ = journal.Write(filepath.Join(dirDup, "spec.json"), specDup)
	_ = journal.Write(filepath.Join(dirDup, "receipt.json"), Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &bindingDup})
	_ = journal.Write(path, record.Lifecycle{
		Binding: bindingDup, Executor: "pi", Workspace: &workspace,
		State: "unknown", UnknownReason: "SESSION_INTERRUPTED",
		LaunchKey: keyDup, TurnID: "turn-orig", PromptHash: record.Hash(promptDup),
		Tools: map[string]bool{},
	})
	stDup, err := s.Status(keyDup)
	if err != nil || stDup.State != "unknown" || stDup.Result != nil {
		t.Fatalf("original aborted turn wrongly settled from later identical prompt: %+v err=%v", stDup, err)
	}

	// Case 4: explicit ReconcileSession after SESSION_PROMPT_MISMATCH settles as SESSION_SCOPE_CHANGED_STOPPED.
	key2 := "pi-scope-reconcile"
	spec2 := Spec{Key: key2, Executor: "pi", Persistent: true, Directory: binding.Directory, Prompt: "Original task"}
	dir2, _ := s.directory(key2)
	if err := os.MkdirAll(dir2, 0700); err != nil {
		t.Fatal(err)
	}
	prompt2 := record.SessionPrompt(dir2, spec2)
	binding2 := binding
	binding2.ProviderID = "pi-reconcile-2"

	writePiTranscriptEntries(t, piHome, binding.Directory, binding2.ProviderID, []any{
		map[string]any{"type": "session", "version": 3, "id": binding2.ProviderID, "cwd": canonicalDir},
		map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt2}},
		map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "partial"}},
		map[string]any{"type": "message", "id": "u2", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "message": map[string]any{"role": "user", "content": "user override"}},
		map[string]any{"type": "message", "id": "a2", "parentId": "u2", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "done override"}},
		map[string]any{"type": "custom", "customType": pi.SettlementEntryType, "id": "s1", "parentId": "a2", "timestamp": "2026-12-09T10:00:05.000Z", "data": map[string]any{
			"version": 1, "sessionId": binding2.ProviderID, "turnId": "turn-2", "aborted": false, "stopReason": "stop", "outcome": "succeeded",
		}},
	})
	lease, err := s.claimWorkspace(context.Background(), binding.Directory, key2)
	if err != nil {
		t.Fatal(err)
	}
	lease()
	receipt2 := Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding2}
	_ = journal.Write(filepath.Join(dir2, "spec.json"), spec2)
	_ = journal.Write(filepath.Join(dir2, "receipt.json"), receipt2)
	_ = journal.Write(path, record.Lifecycle{
		Binding: binding2, Executor: "pi", Workspace: &workspace,
		State: "unknown", UnknownReason: "SESSION_PROMPT_MISMATCH",
		LaunchKey: key2, TurnID: "turn-2", PromptHash: record.Hash(prompt2),
		Tools: map[string]bool{},
	})
	reconciled, err := s.ReconcileSession(context.Background(), key2)
	if err != nil || reconciled.Result == nil || reconciled.Result.State != "failed" || reconciled.Result.Summary != "SESSION_SCOPE_CHANGED_STOPPED" {
		t.Fatalf("ReconcileSession = %+v err=%v", reconciled, err)
	}
}

func TestPiAdapterPersistentLaunchPlanningAndRecovery(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	s := testService(t)
	workdir := t.TempDir()
	workspace, err := s.rememberWorkspace(Workspace{Directory: workdir})
	if err != nil {
		t.Fatal(err)
	}
	piHome := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piHome)

	bin := fakePiBinary(t, "")
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	adapter, ok := residentTUIAdapter("pi")
	if !ok {
		t.Fatal("pi adapter missing")
	}

	initSpec := Spec{Key: "pi-plan-init", Executor: "pi", Persistent: true, Directory: workspace.Directory, Model: "pi-m1", Prompt: "hello"}
	ac, _, recoveryModel, err := s.preparePersistentLaunch(context.Background(), t.TempDir(), initSpec, adapter, SessionBinding{Directory: workspace.Directory}, workspace.Directory)
	if err != nil || recoveryModel != "" || !ac.HasLifecycleHooks() {
		t.Fatalf("initial preparePersistentLaunch: recoveryModel=%q hooks=%v err=%v", recoveryModel, ac.HasLifecycleHooks(), err)
	}
	initCmd := s.buildPersistentCommand(context.Background(), adapter, initSpec, ac, recoveryModel, "/tmp/init.txt")
	if strings.Contains(initCmd, "--print") || !strings.Contains(initCmd, "--extension") || !strings.Contains(initCmd, "--session-dir") || !strings.Contains(initCmd, "--session-id") {
		t.Fatalf("unexpected initial command: %s", initCmd)
	}

	const convID = "pi-recovery-conv-1"
	stoppedBinding := SessionBinding{
		ID: "old-pi-plan", Name: "old-pi-plan", PID: 1073741824, ProviderID: convID,
		Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
		ProviderHome: piHome, ProviderHomeProof: sessionDirectoryProof(piHome),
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
	priorSpec := Spec{Key: "pi-plan-prior", Executor: "pi", Persistent: true, Directory: workspace.Directory, Model: "pi-m1", Prompt: "origin"}
	priorDir, _ := s.directory(priorSpec.Key)
	if err := os.MkdirAll(priorDir, 0700); err != nil {
		t.Fatal(err)
	}
	priorPrompt := record.SessionPrompt(priorDir, priorSpec)
	stopped := true
	priorReceipt := Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding}
	priorState := record.Lifecycle{
		Binding: stoppedBinding, Executor: "pi", Model: "pi-m1", Workspace: &workspace,
		State: "idle", CompletedKey: priorSpec.Key, TurnID: "turn-1",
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
	resumeSpec := Spec{
		Key: "pi-plan-resume", Executor: "pi", Persistent: true,
		SessionID: stoppedBinding.ID, ResumeFrom: priorSpec.Key, ResumeProvider: convID, Prompt: "resume",
	}
	source := providerRecoverySource{Spec: priorSpec, Receipt: priorReceipt, Lifecycle: priorState}

	// Missing transcript must fail closed.
	if _, err := s.providerRecovery(context.Background(), resumeSpec, source); err == nil || err.Error() != "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("missing Pi transcript err=%v", err)
	}

	// Write valid settled transcript -> recovery passes; changing model still fails closed.
	writePiTranscriptFixture(t, piHome, workspace.Directory, convID, "turn-1", priorPrompt, "settled prior reply")
	if got, err := s.providerRecovery(context.Background(), resumeSpec, source); err != nil || got != workspace {
		t.Fatalf("valid Pi recovery: %+v %v", got, err)
	}
	changedModel := resumeSpec
	changedModel.Model = "pi-m2"
	if _, err := s.providerRecovery(context.Background(), changedModel, source); err == nil || err.Error() != "SESSION_RECOVERY_BINDING_CONFLICT" {
		t.Fatalf("disallowed Pi model change err=%v", err)
	}

	if err := journal.Write(filepath.Join(filepath.Dir(priorLifecycle), "recovery-claim.json"), resumeSpec); err != nil {
		t.Fatal(err)
	}
	resumeDir, _ := s.directory(resumeSpec.Key)
	if err := os.MkdirAll(resumeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(resumeDir, "provider-restore-source.json"), source); err != nil {
		t.Fatal(err)
	}
	resumedAC, _, resumedModel, err := s.preparePersistentLaunch(context.Background(), resumeDir, resumeSpec, adapter, SessionBinding{Directory: workspace.Directory}, workspace.Directory)
	if err != nil || !resumedAC.HasLifecycleHooks() {
		t.Fatalf("resume preparePersistentLaunch: hooks=%v err=%v", resumedAC.HasLifecycleHooks(), err)
	}
	resumeCmd := s.buildPersistentCommand(context.Background(), adapter, resumeSpec, resumedAC, resumedModel, "/tmp/resume.txt")
	if strings.Contains(resumeCmd, "--print") || strings.Contains(resumeCmd, "--session-id") || !strings.Contains(resumeCmd, "--session '"+convID+"'") || !strings.Contains(resumeCmd, "--extension") || !strings.Contains(resumeCmd, "--session-dir") {
		t.Fatalf("unexpected resume command: %s", resumeCmd)
	}
}

func TestPiResidentTUIServiceRunPersistentDispatch(t *testing.T) {
	if _, _, _, err := process.PaneSnapshot(os.Getpid()); err != nil {
		t.Skip("persistent runner dispatch requires pane process snapshot scope")
	}
	for _, mode := range []string{"initial", "resume"} {
		t.Run(mode, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "pi-exec-marker.json")
			cmd := exec.Command(os.Args[0], "-test.run=^TestPiPersistentRunHelperProcess$")
			cmd.Env = append(os.Environ(),
				"ROAMI_PI_PERSISTENT_MODE="+mode,
				"ROAMI_PI_PERSISTENT_MARKER="+marker,
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("subprocess Service.Run(pi, %s) failed: %v\n%s", mode, err, out)
			}
			raw, err := os.ReadFile(marker)
			if err != nil {
				t.Fatalf("marker missing (%s): %v", mode, err)
			}
			var got struct {
				Argv  []string `json:"argv"`
				Cwd   string   `json:"cwd"`
				PiDir string   `json:"pi_dir"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("invalid marker JSON: %v (%s)", err, raw)
			}
			if slices.Contains(got.Argv, "--print") {
				t.Fatalf("persistent Pi dispatch passed --print: %q", got.Argv)
			}
			if !slices.Contains(got.Argv, "--extension") || !slices.Contains(got.Argv, "--session-dir") {
				t.Fatalf("persistent Pi dispatch missing --extension/--session-dir: %q", got.Argv)
			}
			if !slices.Contains(got.Argv, "--model") || !slices.Contains(got.Argv, "pi-model-1") {
				t.Fatalf("persistent Pi dispatch lost model: %q", got.Argv)
			}
			if mode == "initial" {
				if !slices.Contains(got.Argv, "--session-id") || slices.Contains(got.Argv, "--session") {
					t.Fatalf("initial Pi dispatch wrong session flags: %q", got.Argv)
				}
			} else {
				if slices.Contains(got.Argv, "--session-id") || !slices.Contains(got.Argv, "--session") || !slices.Contains(got.Argv, "pi-prior-conv-1") {
					t.Fatalf("resume Pi dispatch wrong session flags: %q", got.Argv)
				}
			}
			if got.Argv[len(got.Argv)-2] != "--" || !strings.Contains(got.Argv[len(got.Argv)-1], "run "+mode) {
				t.Fatalf("persistent Pi dispatch lost prompt: %q", got.Argv)
			}
		})
	}
}

func TestPiPersistentRunHelperProcess(t *testing.T) {
	mode := os.Getenv("ROAMI_PI_PERSISTENT_MODE")
	marker := os.Getenv("ROAMI_PI_PERSISTENT_MARKER")
	if mode == "" || marker == "" {
		return
	}
	s, binding := sessionFixture(t)
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	piHome := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piHome)
	t.Setenv("ROAMI_PI_EXEC_MARKER", marker)

	bin := fakePiBinary(t, marker)
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))

	var spec Spec
	if mode == "initial" {
		spec = Spec{Key: "pi-exec-init", Executor: "pi", Persistent: true, Directory: workspace.Directory, Model: "pi-model-1", Prompt: "run initial"}
	} else {
		const priorConv = "pi-prior-conv-1"
		stoppedBinding := SessionBinding{
			ID: "old-pi-session", Name: "old-pi-session", PID: 1073741824, ProviderID: priorConv,
			Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
			ProviderHome: piHome, ProviderHomeProof: sessionDirectoryProof(piHome),
			Scope:     "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope",
			Processes: map[int]string{1073741824: "fixture-token"},
		}
		priorSpec := Spec{Key: "pi-exec-prior", Executor: "pi", Persistent: true, Directory: workspace.Directory, Model: "pi-model-1", Prompt: "prior prompt"}
		priorDir, _ := s.directory(priorSpec.Key)
		if err := os.MkdirAll(priorDir, 0700); err != nil {
			t.Fatal(err)
		}
		priorPrompt := record.SessionPrompt(priorDir, priorSpec)
		writePiTranscriptFixture(t, piHome, workspace.Directory, priorConv, "turn-1", priorPrompt, "prior settled")

		stopped := true
		priorReceipt := Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding}
		priorState := record.Lifecycle{
			Binding: stoppedBinding, Executor: "pi", Model: "pi-model-1", Workspace: &workspace,
			State: "idle", CompletedKey: priorSpec.Key, TurnID: "turn-1",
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
			Key: "pi-exec-resume", Executor: "pi", Persistent: true,
			SessionID: stoppedBinding.ID, ResumeFrom: priorSpec.Key, ResumeProvider: priorConv, Prompt: "run resume",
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
		t.Fatalf("Service.Run(pi, %s): %v", mode, err)
	}
}
