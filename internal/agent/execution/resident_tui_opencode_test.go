package agentexecution

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/cli/spawn"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	_ "modernc.org/sqlite"
)

func writeFakeOpenCodeForExecTest(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "opencode")
	script := `#!/usr/bin/env python3
import json, os, sys
if sys.argv[1:] == ["--help"]:
    print("FLAGS:\n  --standalone\n  --auto\n  --session string\n  --prompt string")
    sys.exit(0)
payload = {
    "argv": sys.argv[1:],
    "cwd": os.getcwd(),
    "config": json.loads(os.environ.get("OPENCODE_CONFIG_CONTENT", "{}")),
}
marker = os.environ.get("ROAMI_OPENCODE_EXEC_MARKER")
if marker:
    with open(marker, "w") as f:
        json.dump(payload, f)
else:
    print(json.dumps(payload))
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

type openCodeTestMsg struct {
	id      string
	kind    string
	seq     int64
	created int64
	updated int64
	data    any
}

func seedOpenCodeSQLite(t *testing.T, providerHome, sessionID, dir string, timeIdle, timeBusy int64, idleOutcome string, msgs []openCodeTestMsg) {
	t.Helper()
	dbPath := filepath.Join(providerHome, "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS session_v2 (
			id TEXT PRIMARY KEY,
			parent_id TEXT,
			directory TEXT NOT NULL,
			time_created INTEGER NOT NULL,
			time_updated INTEGER NOT NULL,
			time_idle INTEGER,
			idle_outcome TEXT,
			time_busy INTEGER
		);
		CREATE TABLE IF NOT EXISTS session_message (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			type TEXT NOT NULL,
			seq INTEGER NOT NULL,
			time_created INTEGER NOT NULL,
			time_updated INTEGER NOT NULL,
			data TEXT NOT NULL
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(
		`INSERT OR REPLACE INTO session_v2 (id, parent_id, directory, time_created, time_updated, time_idle, idle_outcome, time_busy) VALUES (?, NULL, ?, ?, ?, ?, ?, ?)`,
		sessionID, dir, 1000, 2000, timeIdle, idleOutcome, timeBusy,
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		raw, err := json.Marshal(m.data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(
			`INSERT OR REPLACE INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			m.id, sessionID, m.kind, m.seq, m.created, m.updated, string(raw),
		); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenCodeResidentTUIAdapterRegistrationAndContract(t *testing.T) {
	if !slices.Contains(ResidentTUIAdapterKinds(), "opencode") {
		t.Fatalf("ResidentTUIAdapterKinds()=%v missing opencode", ResidentTUIAdapterKinds())
	}
	adapter, ok := residentTUIAdapter("opencode")
	if !ok || adapter.Kind() != "opencode" || !adapter.SupportsResidentTUI() {
		t.Fatalf("residentTUIAdapter(opencode)=%v,%v", adapter, ok)
	}
	if _, ok := adapter.(EventConversationIDValidator); !ok {
		t.Fatal("opencode adapter must implement EventConversationIDValidator")
	}
	if _, ok := adapter.(ValidatedCommandBuilder); !ok {
		t.Fatal("opencode adapter must implement ValidatedCommandBuilder")
	}
	if _, ok := adapter.(ForeignCompletionExemptor); ok {
		t.Fatal("opencode adapter must never implement ForeignCompletionExemptor")
	}
	envKey, defaultDir := adapter.HomeProfile()
	if envKey != "XDG_DATA_HOME" || defaultDir != filepath.Join(".local", "share") {
		t.Fatalf("HomeProfile=(%q, %q)", envKey, defaultDir)
	}
	if !adapter.StrictInitialBinding() || adapter.AllowsRecoveryModelChange() {
		t.Fatalf("StrictInitialBinding=%v AllowsRecoveryModelChange=%v", adapter.StrictInitialBinding(), adapter.AllowsRecoveryModelChange())
	}

	// HookConfiguration without a prepared DataDir must fail closed instead of emitting a fake npm package name.
	if _, err := HookConfiguration("/usr/local/bin/roami", "opencode"); err == nil || err.Error() != "OPENCODE_SCOPED_PLUGIN_REQUIRES_PREPARE" {
		t.Fatalf("HookConfiguration(opencode) err=%v want OPENCODE_SCOPED_PLUGIN_REQUIRES_PREPARE", err)
	}
}

func TestOpenCodePrepareInteractiveBuildLaunchAndBuildResume(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, ".opencode", "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFakeOpenCodeForExecTest(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	s := testService(t)
	workdir := t.TempDir()
	adapter, ok := residentTUIAdapter("opencode")
	if !ok {
		t.Fatal("opencode adapter missing")
	}

	ac := spawn.DefaultAgentConfig(workdir)
	ac.Kind, ac.Interactive, ac.Permission, ac.Model = "opencode", true, "auto", "provider/model-v2"

	prepared, hasHooks, err := adapter.PrepareInteractive(s.Runtime, ac)
	if err != nil || !hasHooks {
		t.Fatalf("PrepareInteractive: hasHooks=%v err=%v", hasHooks, err)
	}

	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	promptBody := "line one\nliteral $(must-not-exec) and 'quotes'"
	if err := os.WriteFile(promptFile, []byte(promptBody), 0o600); err != nil {
		t.Fatal(err)
	}

	runAndDecode := func(command string) (argv []string, cfg map[string]any) {
		t.Helper()
		if strings.Contains(command, " run ") || strings.Contains(command, "--format json") {
			t.Fatalf("resident TUI command must not use one-shot run mode: %s", command)
		}
		if strings.Contains(command, " --model ") {
			t.Fatalf("root opencode rejects --model CLI flag: %s", command)
		}
		out, err := exec.Command("/bin/sh", "-c", command).CombinedOutput()
		if err != nil {
			t.Fatalf("exec failed: %v\n%s", err, out)
		}
		var parsed struct {
			Argv   []string       `json:"argv"`
			Config map[string]any `json:"config"`
		}
		if err := json.Unmarshal(out, &parsed); err != nil {
			t.Fatalf("decode failed: %v (%s)", err, out)
		}
		return parsed.Argv, parsed.Config
	}

	launchArgv, launchCfg := runAndDecode(adapter.BuildLaunch(prepared, promptFile))
	wantLaunch := []string{"--auto", "--standalone", "--prompt", promptBody}
	if !slices.Equal(launchArgv, wantLaunch) {
		t.Fatalf("BuildLaunch argv=%q want %q", launchArgv, wantLaunch)
	}
	if launchCfg["model"] != "provider/model-v2" || launchCfg["plugins"] == nil {
		t.Fatalf("BuildLaunch OPENCODE_CONFIG_CONTENT=%v", launchCfg)
	}

	resumeArgv, resumeCfg := runAndDecode(adapter.BuildResume(prepared, "ses_resume_01", promptFile))
	wantResume := []string{"--auto", "--standalone", "--session", "ses_resume_01", "--prompt", promptBody}
	if !slices.Equal(resumeArgv, wantResume) {
		t.Fatalf("BuildResume argv=%q want %q", resumeArgv, wantResume)
	}
	if resumeCfg["model"] != "provider/model-v2" || resumeCfg["plugins"] == nil {
		t.Fatalf("BuildResume OPENCODE_CONFIG_CONTENT=%v", resumeCfg)
	}
}

func TestOpenCodeResidentAdapterFailsClosedWhenConfigMissingOrInvalid(t *testing.T) {
	s := testService(t)
	adapter, ok := residentTUIAdapter("opencode")
	if !ok {
		t.Fatal("opencode adapter missing")
	}
	validator := adapter.(ValidatedCommandBuilder)

	// Unprepared AgentConfig must fail closed instead of silently launching without lifecycle hooks.
	unprepared := spawn.DefaultAgentConfig(t.TempDir())
	unprepared.Kind, unprepared.Interactive, unprepared.Model = "opencode", true, "provider/model-x"
	if err := validator.ValidateLaunchConfig(unprepared, ""); err == nil || err.Error() != "OPENCODE_LIFECYCLE_CONFIG_MISSING" {
		t.Fatalf("unprepared ValidateLaunchConfig err=%v", err)
	}
	if cmd := adapter.BuildLaunch(unprepared, "/tmp/p.txt"); cmd != "" {
		t.Fatalf("unprepared BuildLaunch silently returned %q", cmd)
	}
	if cmd := adapter.BuildResume(unprepared, "ses_valid_01", "/tmp/p.txt"); cmd != "" {
		t.Fatalf("unprepared BuildResume silently returned %q", cmd)
	}
	spec := Spec{Key: "fail-closed-opencode", Executor: "opencode", Persistent: true, Model: "provider/model-x"}
	if err := s.validatePersistentCommand(context.Background(), adapter, spec, unprepared, ""); err == nil || err.Error() != "OPENCODE_LIFECYCLE_CONFIG_MISSING" {
		t.Fatalf("validatePersistentCommand(unprepared) err=%v", err)
	}

	// Prepared config with invalid conversation ID must also fail closed on resume.
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, ".opencode", "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFakeOpenCodeForExecTest(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	prepared, hasHooks, err := adapter.PrepareInteractive(s.Runtime, unprepared)
	if err != nil || !hasHooks {
		t.Fatalf("PrepareInteractive: hasHooks=%v err=%v", hasHooks, err)
	}
	if err := validator.ValidateLaunchConfig(prepared, "../bad-id"); err == nil || err.Error() != "INVALID_OPENCODE_CONVERSATION_ID" {
		t.Fatalf("invalid conversation ValidateLaunchConfig err=%v", err)
	}
	if cmd := adapter.BuildResume(prepared, "../bad-id", "/tmp/p.txt"); cmd != "" {
		t.Fatalf("invalid conversation BuildResume returned %q", cmd)
	}
}

func TestOpenCodeNewSessionBindsHookIDNotStaleDBSession(t *testing.T) {
	s, binding := fakePaneService(t)
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)

	// Seed an older OpenCode session in the exact same working directory.
	seedOpenCodeSQLite(t, xdgData, "ses_old_same_dir", binding.Directory, 1600, 1100, "succeeded", []openCodeTestMsg{
		{id: "msg_old_1", kind: "user", seq: 1, created: 1100, updated: 1100, data: map[string]any{"text": "old work", "time": map[string]any{"created": 1100}}},
	})

	meta := sessmeta.New(s.Runtime.HomeDir)
	meta.DataDir = s.Runtime.DataDir
	if err := meta.Put(sessmeta.Row{Session: binding.Name, Label: "new-oc", InitialCwd: binding.Directory}); err != nil {
		t.Fatal(err)
	}
	ac := spawn.DefaultAgentConfig(binding.Directory)
	ac.Kind, ac.Interactive = "opencode", true
	spawn.RecordAgentSession(s.Runtime, binding.Name, ac)

	before, ok := meta.Get(binding.Name)
	if !ok || before.AgentKind != "opencode" || before.AgentUUID != "" {
		t.Fatalf("RecordAgentSession must leave AgentUUID empty before hook: %+v", before)
	}

	const freshID = "ses_fresh_hook_01"
	if err := s.ObserveSessionEvent(context.Background(), "opencode", binding.Pane, SessionEvent{
		Hook: "SessionStart", ProviderID: freshID,
	}); err != nil {
		t.Fatalf("SessionStart: %v", err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "opencode", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: freshID, TurnID: "msg_fresh_1", Prompt: "new task",
	}); err != nil {
		t.Fatalf("UserPromptSubmit: %v", err)
	}

	after, ok := meta.Get(binding.Name)
	if !ok || after.AgentUUID != freshID {
		t.Fatalf("expected hook to bind %q instead of stale DB session, got %+v", freshID, after)
	}
}

func TestOpenCodeObserveEventsConversationIDValidationAndForeignRejection(t *testing.T) {
	s, binding := fakePaneService(t)
	const validID = "ses_01JXOPENCODE99"

	// Malformed and non-ses_ IDs must fail closed.
	for _, bad := range []string{"", "not-a-ses-id", "11111111-2222-3333-4444-555555555555", "ses_../escape", "ses_a/b"} {
		if err := s.ObserveSessionEvent(context.Background(), "opencode", binding.Pane, SessionEvent{
			Hook: "UserPromptSubmit", ProviderID: bad, TurnID: "msg_1", Prompt: "hello",
		}); err == nil || err.Error() != "INVALID_SESSION_EVENT" {
			t.Fatalf("ObserveSessionEvent(%q) err=%v want INVALID_SESSION_EVENT", bad, err)
		}
	}

	// Valid lifecycle sequence: SessionStart -> UserPromptSubmit -> PreToolUse -> PostToolUseFailure -> completion.
	for _, ev := range []SessionEvent{
		{Hook: "SessionStart", ProviderID: validID},
		{Hook: "UserPromptSubmit", ProviderID: validID, TurnID: "msg_turn_1", Prompt: "build adapter"},
		{Hook: "PreToolUse", ProviderID: validID, TurnID: "msg_turn_1", ToolID: "call_1"},
		{Hook: "PostToolUseFailure", ProviderID: validID, TurnID: "msg_turn_1", ToolID: "call_1"},
		{Type: "opencode.execution.succeeded", ProviderID: validID, TurnID: "msg_turn_1", Inputs: []string{"build adapter"}, LastAssistant: "done"},
	} {
		if err := s.ObserveSessionEvent(context.Background(), "opencode", binding.Pane, ev); err != nil {
			t.Fatalf("event %+v: %v", ev, err)
		}
	}

	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.Executor != "opencode" || state.State != "idle" || state.Binding.ProviderID != validID || len(state.Tools) != 0 {
		t.Fatalf("unexpected settled state: %+v", state)
	}

	// Start a second turn, then send a foreign session completion: MUST invalidate (never exempt!).
	if err := s.ObserveSessionEvent(context.Background(), "opencode", binding.Pane, SessionEvent{
		Hook: "UserPromptSubmit", ProviderID: validID, TurnID: "msg_turn_2", Prompt: "root task",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ObserveSessionEvent(context.Background(), "opencode", binding.Pane, SessionEvent{
		Type: "opencode.execution.succeeded", ProviderID: "ses_foreign_999", TurnID: "msg_foreign", Inputs: []string{"root task"}, LastAssistant: "hijack",
	}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.State != "unknown" || state.UnknownReason != "SESSION_PROVIDER_CHANGED" || state.ProviderConflict == nil || state.ProviderConflict.ProviderID != "ses_foreign_999" {
		t.Fatalf("opencode foreign completion must mark SESSION_PROVIDER_CHANGED: %+v", state)
	}
}

func TestOpenCodeStoppedTranscriptTailViaService(t *testing.T) {
	s := testService(t)
	home := t.TempDir()
	dir := t.TempDir()
	const sessionID = "ses_service_tail_01"
	seedOpenCodeSQLite(t, home, sessionID, dir, 2200, 1100, "succeeded", []openCodeTestMsg{
		{id: "msg_asst_1", kind: "assistant", seq: 2, created: 1200, updated: 1500, data: map[string]any{
			"finish": "stop", "content": []any{map[string]any{"type": "text", "text": "Tail excerpt one"}},
		}},
		{id: "msg_asst_2", kind: "assistant", seq: 4, created: 1800, updated: 2100, data: map[string]any{
			"finish": "stop", "content": []any{map[string]any{"type": "text", "text": "Tail excerpt two"}},
		}},
	})
	key := "opencode-tail-key"
	execDir, err := s.directory(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(execDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(execDir, "spec.json"), Spec{Key: key, Executor: "opencode"}); err != nil {
		t.Fatal(err)
	}
	stopped := true
	status := Status{
		Receipt: Receipt{Binding: &SessionBinding{
			ProviderID: sessionID, Directory: dir,
			ProviderHome: home, ProviderHomeProof: sessionDirectoryProof(home),
		}},
		Result: &Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped},
	}
	tail, err := s.StoppedTranscriptTail(key, status)
	if err != nil || tail.Text != "Tail excerpt one\n\nTail excerpt two" || !record.EvidenceDigest.MatchString(tail.SHA256) {
		t.Fatalf("StoppedTranscriptTail=%+v err=%v", tail, err)
	}
}

func TestOpenCodeProviderRecoveryAndPersistentLaunchPlanning(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)
	binDir := filepath.Join(home, ".opencode", "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFakeOpenCodeForExecTest(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	s := testService(t)
	workdir := t.TempDir()
	workspace, err := s.rememberWorkspace(Workspace{Directory: workdir})
	if err != nil {
		t.Fatal(err)
	}
	adapter, _ := residentTUIAdapter("opencode")

	// 1. Initial launch planning through preparePersistentLaunch + buildPersistentCommand.
	initSpec := Spec{Key: "oc-plan-init", Executor: "opencode", Persistent: true, Directory: workdir, Model: "provider/model-a", Permission: "auto", Prompt: "init"}
	ac, _, recoveryModel, err := s.preparePersistentLaunch(context.Background(), t.TempDir(), initSpec, adapter, SessionBinding{Directory: workdir}, workdir)
	if err != nil || !ac.HasLifecycleHooks() {
		t.Fatalf("initial preparePersistentLaunch: hasHooks=%v err=%v", ac.HasLifecycleHooks(), err)
	}
	initCmd := s.buildPersistentCommand(context.Background(), adapter, initSpec, ac, recoveryModel, "/tmp/init.txt")
	if !strings.Contains(initCmd, "OPENCODE_CONFIG_CONTENT=") || !strings.Contains(initCmd, "--auto '--standalone' --prompt") || strings.Contains(initCmd, " --model ") {
		t.Fatalf("unexpected initial command: %s", initCmd)
	}

	// 2. Provider recovery verification backed by real SQLite DB.
	const resumeID = "ses_recover_plan_01"
	explicit := true
	stoppedBinding := SessionBinding{
		ID: "old-oc-plan", Name: "old-oc-plan", PID: 1073741824, ProviderID: resumeID,
		Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
		ProviderHome: xdgData, ProviderHomeProof: sessionDirectoryProof(xdgData), ProviderHomeExplicit: &explicit,
		Scope:     "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope",
		Processes: map[int]string{1073741824: "fixture-token"},
	}
	if !providerStopped(stoppedBinding) {
		t.Skip("saved scope/proc proof unavailable")
	}
	s.Runtime.TmuxBin = filepath.Join(s.Runtime.DataDir, "tmux-missing")
	if err := os.WriteFile(s.Runtime.TmuxBin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	priorSpec := Spec{Key: "oc-plan-prior", Executor: "opencode", Persistent: true, Directory: workspace.Directory, Model: "provider/model-a", Permission: "auto", Prompt: "origin"}
	priorDir, _ := s.directory(priorSpec.Key)
	if err := os.MkdirAll(priorDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stopped := true
	priorReceipt := Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding}
	priorPrompt := record.SessionPrompt(priorDir, priorSpec)
	priorState := record.Lifecycle{
		Binding: stoppedBinding, Executor: "opencode", Model: "provider/model-a", Permission: "auto", Workspace: &workspace,
		State: "idle", CompletedKey: priorSpec.Key, TurnID: "msg_plan_1",
		PromptHash: record.Hash(priorPrompt), Tools: map[string]bool{},
	}
	seedOpenCodeSQLite(t, xdgData, resumeID, workspace.Directory, 3600, 3100, "succeeded", []openCodeTestMsg{
		{id: "msg_plan_1", kind: "user", seq: 1, created: 3100, updated: 3100, data: map[string]any{"text": priorPrompt, "time": map[string]any{"created": 3100}}},
		{id: "msg_plan_asst", kind: "assistant", seq: 2, created: 3200, updated: 3500, data: map[string]any{
			"finish": "stop", "time": map[string]any{"created": 3200, "completed": 3500},
			"content": []any{map[string]any{"type": "text", "text": "Origin done"}},
		}},
		{id: "msg_plan_idle", kind: "idle", seq: 3, created: 3600, updated: 3600, data: map[string]any{"outcome": "succeeded", "time": map[string]any{"created": 3600}}},
	})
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
		Key: "oc-plan-resume", Executor: "opencode", Persistent: true,
		SessionID: stoppedBinding.ID, ResumeFrom: priorSpec.Key, ResumeProvider: resumeID, Prompt: "resume",
	}
	if err := journal.Write(filepath.Join(filepath.Dir(priorLifecycle), "recovery-claim.json"), resumeSpec); err != nil {
		t.Fatal(err)
	}
	resumeDir, _ := s.directory(resumeSpec.Key)
	if err := os.MkdirAll(resumeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(resumeDir, "provider-restore-source.json"), providerRecoverySource{
		Spec: priorSpec, Receipt: priorReceipt, Lifecycle: priorState,
	}); err != nil {
		t.Fatal(err)
	}

	resumedAC, _, resumedModel, err := s.preparePersistentLaunch(context.Background(), resumeDir, resumeSpec, adapter, SessionBinding{Directory: workdir}, workdir)
	if err != nil || !resumedAC.HasLifecycleHooks() {
		t.Fatalf("resume preparePersistentLaunch: hasHooks=%v err=%v", resumedAC.HasLifecycleHooks(), err)
	}
	resumeCmd := s.buildPersistentCommand(context.Background(), adapter, resumeSpec, resumedAC, resumedModel, "/tmp/resume.txt")
	if !strings.Contains(resumeCmd, "--session '"+resumeID+"'") || !strings.Contains(resumeCmd, "OPENCODE_CONFIG_CONTENT=") {
		t.Fatalf("unexpected resume command: %s", resumeCmd)
	}

	// Changing model on recovery must fail closed (AllowsRecoveryModelChange=false).
	changedModel := resumeSpec
	changedModel.Model = "provider/other-model"
	if _, err := s.providerRecovery(context.Background(), changedModel, providerRecoverySource{
		Spec: priorSpec, Receipt: priorReceipt, Lifecycle: priorState,
	}); err == nil || err.Error() != "SESSION_RECOVERY_BINDING_CONFLICT" {
		t.Fatalf("disallowed model change err=%v", err)
	}
}

func TestOpenCodeSQLiteReconciliationStatusAndSession(t *testing.T) {
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	s, binding := sessionFixture(t)
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", home)

	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, scope, scoped, err := process.PaneSnapshot(binding.PID)
	if err != nil {
		t.Fatal(err)
	}
	const (
		sessionID = "ses_reconcile_01"
		turnID    = "msg_turn_reconcile_1"
		launchKey = "opencode-reconcile-key"
	)
	binding.ProviderID = sessionID
	binding.ProviderHome = home
	binding.ProviderHomeProof = sessionDirectoryProof(home)
	binding.Scope, binding.Processes = scope, scoped
	binding.ForeignProcesses = map[int]string{}
	descendants := process.Descendants(snapshot, binding.PID)
	for pid, token := range scoped {
		if descendants[pid] == "" {
			binding.ForeignProcesses[pid] = token
		}
	}

	dir, err := s.directory(launchKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Key: launchKey, Executor: "opencode", Persistent: true, Directory: binding.Directory, Prompt: "verify sqlite stop"}
	receipt := Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding}
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
		t.Fatal(err)
	}
	promptText := record.SessionPrompt(dir, spec)
	promptHash := record.Hash(promptText)

	seedOpenCodeSQLite(t, home, sessionID, binding.Directory, 1600, 1100, "succeeded", []openCodeTestMsg{
		{id: turnID, kind: "user", seq: 1, created: 1100, updated: 1100, data: map[string]any{"text": promptText, "time": map[string]any{"created": 1100}}},
		{id: "msg_asst_1", kind: "assistant", seq: 2, created: 1200, updated: 1500, data: map[string]any{
			"finish": "stop", "time": map[string]any{"created": 1200, "completed": 1500},
			"content": []any{map[string]any{"type": "text", "text": "SQLite verified answer"}},
		}},
		{id: "msg_idle_1", kind: "idle", seq: 3, created: 1600, updated: 1600, data: map[string]any{"outcome": "succeeded", "time": map[string]any{"created": 1600}}},
	})

	lifecyclePath, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(lifecyclePath, record.Lifecycle{
		Binding: binding, Executor: "opencode", State: "busy",
		LaunchKey: launchKey, TurnID: turnID, PromptHash: promptHash,
		Workspace: &workspace, Tools: map[string]bool{},
	}); err != nil {
		t.Fatal(err)
	}

	status, err := s.Status(launchKey)
	if err != nil || status.State != "succeeded" || status.Result == nil || status.Result.Summary != "SQLite verified answer" {
		t.Fatalf("ReconcileStatus via Status: %+v err=%v", status, err)
	}

	mismatchKey := "opencode-mismatch-key"
	mismatchDir, _ := s.directory(mismatchKey)
	if err := os.MkdirAll(mismatchDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mismatchSpec := Spec{Key: mismatchKey, Executor: "opencode", Persistent: true, SessionID: binding.ID, Prompt: "original prompt"}
	mismatchReceipt := Receipt{State: "running", Session: binding.ID, Workspace: &workspace, Binding: &binding}
	if err := journal.Write(filepath.Join(mismatchDir, "spec.json"), mismatchSpec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(mismatchDir, "receipt.json"), mismatchReceipt); err != nil {
		t.Fatal(err)
	}
	root, release, err := s.lockWorkspaceWriter(context.Background(), binding.Directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := recordWorkspaceWriter(root, mismatchKey); err != nil {
		release()
		t.Fatal(err)
	}
	release()

	mismatchPrompt := record.SessionPrompt(mismatchDir, mismatchSpec)
	seedOpenCodeSQLite(t, home, sessionID, binding.Directory, 2800, 2600, "succeeded", []openCodeTestMsg{
		{id: "msg_turn_m", kind: "user", seq: 10, created: 2100, updated: 2100, data: map[string]any{"text": mismatchPrompt, "time": map[string]any{"created": 2100}}},
		{id: "msg_user_extra", kind: "user", seq: 11, created: 2500, updated: 2500, data: map[string]any{"text": "extra manual prompt", "time": map[string]any{"created": 2500}}},
		{id: "msg_idle_m", kind: "idle", seq: 12, created: 2800, updated: 2800, data: map[string]any{"outcome": "succeeded", "time": map[string]any{"created": 2800}}},
	})
	if err := journal.Write(lifecyclePath, record.Lifecycle{
		Binding: binding, Executor: "opencode", State: "unknown", UnknownReason: "SESSION_PROMPT_MISMATCH",
		LaunchKey: mismatchKey, TurnID: "msg_turn_m", PromptHash: record.Hash(mismatchPrompt),
		Workspace: &workspace, Tools: map[string]bool{},
	}); err != nil {
		t.Fatal(err)
	}
	reconciled, err := s.ReconcileSession(context.Background(), mismatchKey)
	if err != nil || reconciled.Result == nil || reconciled.Result.State != "failed" || reconciled.Result.Summary != "SESSION_SCOPE_CHANGED_STOPPED" {
		t.Fatalf("ReconcileSession=%+v err=%v", reconciled, err)
	}
}

func TestOpenCodeServiceRunPersistentInitialAndResumeDispatch(t *testing.T) {
	if _, _, _, err := process.PaneSnapshot(os.Getpid()); err != nil {
		t.Skip("persistent runner dispatch requires pane process snapshot scope")
	}
	if sessionHostProof() == "" {
		t.Skip("host proof requires Linux proc namespaces")
	}
	for _, mode := range []string{"initial", "resume"} {
		t.Run(mode, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "opencode-run-marker.json")
			cmd := exec.Command(os.Args[0], "-test.run=^TestOpenCodePersistentRunHelperProcess$")
			cmd.Env = append(os.Environ(),
				"ROAMI_OPENCODE_PERSISTENT_MODE="+mode,
				"ROAMI_OPENCODE_EXEC_MARKER="+marker,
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
				Argv   []string `json:"argv"`
				Cwd    string   `json:"cwd"`
				Config struct {
					Model   string `json:"model"`
					Plugins []struct {
						Package string `json:"package"`
						Options struct {
							Callback []string `json:"callback"`
						} `json:"options"`
					} `json:"plugins"`
				} `json:"config"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("invalid marker JSON: %v (%s)", err, raw)
			}
			if !slices.Contains(got.Argv, "--standalone") || !slices.Contains(got.Argv, "--auto") || !slices.Contains(got.Argv, "--prompt") {
				t.Fatalf("mode=%s missing resident TUI flags: %q", mode, got.Argv)
			}
			if slices.Contains(got.Argv, "run") || slices.Contains(got.Argv, "--format") || slices.Contains(got.Argv, "--model") {
				t.Fatalf("mode=%s used non-resident flags: %q", mode, got.Argv)
			}
			if got.Config.Model != "provider/model-real" || len(got.Config.Plugins) != 1 || len(got.Config.Plugins[0].Options.Callback) == 0 {
				t.Fatalf("mode=%s invalid OPENCODE_CONFIG_CONTENT: %+v", mode, got.Config)
			}
			callbackJoined := strings.Join(got.Config.Plugins[0].Options.Callback, " ")
			if !strings.Contains(callbackJoined, "agent execution event --executor opencode --file -") {
				t.Fatalf("mode=%s invalid callback: %s", mode, callbackJoined)
			}
			if mode == "resume" {
				idx := slices.Index(got.Argv, "--session")
				if idx < 0 || idx+1 >= len(got.Argv) || got.Argv[idx+1] != "ses_dispatch_resume_01" {
					t.Fatalf("resume mode missing --session ses_dispatch_resume_01: %q", got.Argv)
				}
			} else if slices.Contains(got.Argv, "--session") {
				t.Fatalf("initial mode should not pin --session: %q", got.Argv)
			}
		})
	}
}

func TestOpenCodePersistentRunHelperProcess(t *testing.T) {
	mode := os.Getenv("ROAMI_OPENCODE_PERSISTENT_MODE")
	marker := os.Getenv("ROAMI_OPENCODE_EXEC_MARKER")
	if mode == "" || marker == "" {
		return
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)

	binDir := filepath.Join(home, ".opencode", "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFakeOpenCodeForExecTest(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	s, binding := sessionFixture(t)
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}

	var spec Spec
	if mode == "initial" {
		spec = Spec{
			Key: "oc-run-init", Executor: "opencode", Persistent: true,
			Directory: workspace.Directory, Model: "provider/model-real", Permission: "auto", Prompt: "run opencode initial",
		}
	} else {
		const resumeID = "ses_dispatch_resume_01"
		explicit := true
		stoppedBinding := SessionBinding{
			ID: "old-oc-session", Name: "old-oc-session", PID: 1073741824, ProviderID: resumeID,
			Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
			ProviderHome: xdgData, ProviderHomeProof: sessionDirectoryProof(xdgData), ProviderHomeExplicit: &explicit,
			Scope:     "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope",
			Processes: map[int]string{1073741824: "fixture-token"},
		}
		priorSpec := Spec{
			Key: "oc-run-prior", Executor: "opencode", Persistent: true,
			Directory: workspace.Directory, Model: "provider/model-real", Permission: "auto", Prompt: "prior prompt",
		}
		priorDir, _ := s.directory(priorSpec.Key)
		if err := os.MkdirAll(priorDir, 0o700); err != nil {
			t.Fatal(err)
		}
		stopped := true
		priorReceipt := Receipt{Session: stoppedBinding.ID, Workspace: &workspace, Binding: &stoppedBinding}
		priorPrompt := record.SessionPrompt(priorDir, priorSpec)
		priorState := record.Lifecycle{
			Binding: stoppedBinding, Executor: "opencode", Model: "provider/model-real", Permission: "auto", Workspace: &workspace,
			State: "idle", CompletedKey: priorSpec.Key, TurnID: "msg_prior_1",
			PromptHash: record.Hash(priorPrompt), Tools: map[string]bool{},
		}
		seedOpenCodeSQLite(t, xdgData, resumeID, workspace.Directory, 4600, 4100, "succeeded", []openCodeTestMsg{
			{id: "msg_prior_1", kind: "user", seq: 1, created: 4100, updated: 4100, data: map[string]any{"text": priorPrompt, "time": map[string]any{"created": 4100}}},
			{id: "msg_prior_asst", kind: "assistant", seq: 2, created: 4200, updated: 4500, data: map[string]any{
				"finish": "stop", "time": map[string]any{"created": 4200, "completed": 4500},
				"content": []any{map[string]any{"type": "text", "text": "Prior completed"}},
			}},
			{id: "msg_prior_idle", kind: "idle", seq: 3, created: 4600, updated: 4600, data: map[string]any{"outcome": "succeeded", "time": map[string]any{"created": 4600}}},
		})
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
			Key: "oc-run-resume", Executor: "opencode", Persistent: true,
			SessionID: stoppedBinding.ID, ResumeFrom: priorSpec.Key, ResumeProvider: resumeID, Prompt: "run opencode resume",
		}
		if err := journal.Write(filepath.Join(filepath.Dir(priorLifecycle), "recovery-claim.json"), spec); err != nil {
			t.Fatal(err)
		}
		dir, _ := s.directory(spec.Key)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := journal.Write(filepath.Join(dir, "provider-restore-source.json"), providerRecoverySource{
			Spec: priorSpec, Receipt: priorReceipt, Lifecycle: priorState,
		}); err != nil {
			t.Fatal(err)
		}
	}

	dir, _ := s.directory(spec.Key)
	if err := os.MkdirAll(dir, 0o700); err != nil {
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
