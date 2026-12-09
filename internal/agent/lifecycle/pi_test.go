package agentlifecycle

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func piFixtureBinary(t *testing.T, helpText, versionText string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pi")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--help\" ]; then\n  printf '%s\\n' " + shellQuote(helpText) + "\n  exit 0\nfi\n" +
		"if [ \"$1\" = \"--version\" ]; then\n  printf '%s\\n' " + shellQuote(versionText) + "\n  exit 0\nfi\n" +
		"exit 0\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPiInteractivePreparerRegisteredAndResumeClearsSessionUUID(t *testing.T) {
	if !HasInteractivePreparer("pi") {
		t.Fatal("pi interactive preparer not registered")
	}
	args, clearUUID, ok := ResumeInteractiveArgs("pi", "01a1192f-ed4a-70f2-a07a-74f2eca63a48")
	if !ok || !clearUUID || !slices.Equal(args, []string{"--session", "01a1192f-ed4a-70f2-a07a-74f2eca63a48"}) {
		t.Fatalf("ResumeInteractiveArgs(pi) = %v, clearUUID=%v, ok=%v", args, clearUUID, ok)
	}
}

func TestPreparePiGeneratesControlledExtensionAndSessionDir(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	piHome := filepath.Join(root, "pi-agent")
	workdir := filepath.Join(root, "work")
	dataDir := filepath.Join(root, "data")
	for _, dir := range []string{home, workdir, dataDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", piHome)

	v1 := filepath.Join(root, "releases", "v1")
	current := filepath.Join(root, "current")
	exe := writeHookExecutable(t, v1)
	linkHookExecutable(t, v1, current)
	stable := filepath.Join(current, "bin", "roami")

	binary := piFixtureBinary(t, "Usage: pi [options]\n  --extension, -e <path>\n  --session-dir <dir>\n", "1.5.2")
	options := SessionOptions{
		Binary:      binary,
		Executable:  exe,
		Directory:   workdir,
		HomeDir:     filepath.Join(root, "roami-home"),
		DataDir:     dataDir,
		DatabaseDir: filepath.Join(dataDir, "database"),
		BackupDir:   filepath.Join(dataDir, "backups"),
	}

	args, supported, err := PrepareInteractive(context.Background(), "pi", options)
	if err != nil || !supported {
		t.Fatalf("PrepareInteractive(pi) = %v, supported=%v, err=%v", args, supported, err)
	}
	if len(args) != 4 || args[0] != "--extension" || args[2] != "--session-dir" {
		t.Fatalf("unexpected pi launch args: %v", args)
	}
	extPath := args[1]
	if !strings.HasPrefix(extPath, filepath.Join(dataDir, "agents", "pi-extensions")+string(filepath.Separator)) {
		t.Fatalf("extension not placed in instance data dir: %s", extPath)
	}
	info, err := os.Lstat(extPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("extension permissions = %v (err=%v), want regular 0600", info, err)
	}
	content, err := os.ReadFile(extPath)
	if err != nil {
		t.Fatal(err)
	}
	source := string(content)
	if strings.Contains(source, piCallbackPlaceholder) {
		t.Fatal("extension template placeholder was not replaced")
	}
	if !strings.Contains(source, stable) || strings.Contains(source, exe) {
		t.Fatalf("extension did not pin stable hook executable %q", stable)
	}
	for _, needle := range []string{`"--executor"`, `"pi"`, `"--file"`, `"-"`, `"roami.settlement"`, `pi.appendEntry`, `parentToolCallId`, `"session_start"`, `"before_agent_start"`, `"tool_call"`, `"tool_execution_end"`, `"agent_settled"`, `"session_shutdown"`} {
		if !strings.Contains(source, needle) {
			t.Fatalf("extension missing expected contract token %s", needle)
		}
	}
	// User global ~/.pi must never be created or polluted by preparation.
	if _, err := os.Stat(filepath.Join(home, ".pi")); !os.IsNotExist(err) {
		t.Fatalf("PreparePi touched ~/.pi: %v", err)
	}
	wantSessionDir, err := piSessionDirectory(workdir)
	if err != nil || args[3] != wantSessionDir || !strings.HasPrefix(args[3], filepath.Join(piHome, "sessions")+string(filepath.Separator)) {
		t.Fatalf("session-dir = %q, want %q", args[3], wantSessionDir)
	}

	// Idempotent reuse of the content-addressed extension file.
	again, err := PreparePi(context.Background(), options)
	if err != nil || !slices.Equal(again, args) {
		t.Fatalf("second PreparePi = %v, %v", again, err)
	}
}

func TestPreparePiRejectsInvalidPathsMissingFlagsOldVersionsAndCancelledContext(t *testing.T) {
	root := t.TempDir()
	valid := SessionOptions{
		Binary:     piFixtureBinary(t, "--extension --session-dir", "1.1.0"),
		Executable: filepath.Join(root, "roami"),
		Directory:  root,
		DataDir:    filepath.Join(root, "data"),
	}

	// 1.1.0 is the minimum supported version (introduces agent_settled.aborted).
	if args, err := PreparePi(context.Background(), valid); err != nil || len(args) != 4 {
		t.Fatalf("Pi 1.1.0 should be accepted: %v %v", args, err)
	}

	for _, oldVersion := range []string{"1.0.9", "1.0.0", "0.9.5", "not-a-version", ""} {
		t.Run("reject-version-"+oldVersion, func(t *testing.T) {
			opt := valid
			opt.Binary = piFixtureBinary(t, "--extension --session-dir", oldVersion)
			if _, err := PreparePi(context.Background(), opt); err == nil || err.Error() != "PI_LIFECYCLE_UNAVAILABLE" {
				t.Fatalf("version %q err=%v, want PI_LIFECYCLE_UNAVAILABLE", oldVersion, err)
			}
		})
	}

	relative := valid
	relative.DataDir = "relative-data"
	if _, err := PreparePi(context.Background(), relative); err == nil || err.Error() != "INVALID_PI_LIFECYCLE_PATH" {
		t.Fatalf("relative DataDir err=%v", err)
	}

	missingFlag := valid
	missingFlag.Binary = piFixtureBinary(t, "--session-dir only", "1.5.2")
	if _, err := PreparePi(context.Background(), missingFlag); err == nil || err.Error() != "PI_LIFECYCLE_UNAVAILABLE" {
		t.Fatalf("missing --extension err=%v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PreparePi(ctx, valid); err == nil || err.Error() != "PI_LIFECYCLE_UNAVAILABLE" {
		t.Fatalf("cancelled PreparePi err=%v", err)
	}
}

func TestPiHookConfigurationUsesStableExecutable(t *testing.T) {
	root := t.TempDir()
	v1 := filepath.Join(root, "releases", "v1")
	current := filepath.Join(root, "current")
	exe := writeHookExecutable(t, v1)
	linkHookExecutable(t, v1, current)
	stable := filepath.Join(current, "bin", "roami")

	cfg, err := PiHookConfiguration(exe)
	if err != nil {
		t.Fatal(err)
	}
	if cfg["executor"] != "pi" || cfg["flag"] != "--extension" {
		t.Fatalf("unexpected PiHookConfiguration: %#v", cfg)
	}
	command, ok := cfg["command"].([]string)
	if !ok || len(command) == 0 || command[0] != stable {
		t.Fatalf("PiHookConfiguration command = %#v, want %q", cfg["command"], stable)
	}
}

// Hermetic Node test driving the generated Pi extension directly without requiring a live Pi binary.
func TestPiLifecycleExtensionContractHermetic(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node required for hermetic Pi extension test: %v", err)
	}
	root := t.TempDir()
	piHome := filepath.Join(root, "pi-home")
	workdir := filepath.Join(root, "work")
	dataDir := filepath.Join(root, "data")
	for _, dir := range []string{piHome, workdir, dataDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PI_CODING_AGENT_DIR", piHome)

	eventsLog := filepath.Join(root, "events.jsonl")
	denyFlag := filepath.Join(root, "deny")
	fakeRoami := filepath.Join(root, "roami-callback")
	callbackScript := `#!/usr/bin/env python3
import json, os, sys
raw = sys.stdin.read()
with open(` + jsonQuote(eventsLog) + `, "a") as f:
    f.write(raw.strip() + "\n")
event = json.loads(raw)
if event.get("hook_event_name") == "PreToolUse" and os.path.exists(` + jsonQuote(denyFlag) + `):
    print(json.dumps({"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": "cancelled by test"}}))
else:
    print("{}")
`
	if err := os.WriteFile(fakeRoami, []byte(callbackScript), 0700); err != nil {
		t.Fatal(err)
	}

	args, err := PreparePi(context.Background(), SessionOptions{
		Binary:     piFixtureBinary(t, "--extension --session-dir", "1.5.2"),
		Executable: fakeRoami,
		Directory:  workdir,
		DataDir:    dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	extPath := args[1]

	harnessPath := filepath.Join(root, "harness.mjs")
	harness := `import fs from "node:fs";
import { pathToFileURL } from "node:url";

const extUrl = pathToFileURL(process.argv[2]).href;
const denyFlag = process.argv[3];
const mod = await import(extUrl);

const handlers = new Map();
const appended = [];
const pi = {
  on(name, fn) {
    if (!handlers.has(name)) handlers.set(name, []);
    handlers.get(name).push(fn);
  },
  appendEntry(customType, data) {
    appended.push({ customType, data });
  },
};
mod.default(pi);

let sessionId = "pi-hermetic-1";
const ctx = { sessionManager: { getSessionId: () => sessionId } };
async function emit(name, event) {
  let out;
  for (const fn of handlers.get(name) || []) {
    out = await fn(event, ctx);
  }
  return out;
}

await emit("session_start", { reason: "startup" });
// Idle input must not duplicate before_agent_start.
await emit("input", { text: "same prompt", source: "interactive" });
await emit("before_agent_start", { messageType: "user", prompt: "same prompt" });
// Top-level and nested tool calls.
const allowTop = await emit("tool_call", { toolCallId: "call-1", toolName: "codemode" });
const allowNested = await emit("tool_call", { toolCallId: "call-1/1", parentToolCallId: "call-1", toolName: "read" });
fs.writeFileSync(denyFlag, "1");
const denyNested = await emit("tool_call", { toolCallId: "call-1/2", parentToolCallId: "call-1", toolName: "bash" });
fs.unlinkSync(denyFlag);
await emit("tool_execution_end", { toolCallId: "call-1/1", parentToolCallId: "call-1" });
await emit("tool_execution_end", { toolCallId: "call-1" });
// Multi-turn continuation: turn 1 ends in toolUse, agent_end fires, turn 2 ends in stop, then agent_settled.
await emit("message_end", { message: { role: "assistant", stopReason: "toolUse", content: [{ type: "text", text: "step 1" }] } });
await emit("turn_end", { message: { role: "assistant", stopReason: "toolUse", content: [{ type: "text", text: "step 1" }] } });
await emit("agent_end", { messages: [] });
await emit("message_end", { message: { role: "assistant", stopReason: "stop", content: [{ type: "text", text: "final answer 1" }] } });
await emit("turn_end", { message: { role: "assistant", stopReason: "stop", content: [{ type: "text", text: "final answer 1" }] } });
await emit("agent_settled", { aborted: false });

// Run 2: same prompt, missing aborted field must fail closed (never aborted=false).
await emit("before_agent_start", { messageType: "user", prompt: "same prompt" });
await emit("message_end", { message: { role: "assistant", stopReason: "stop", content: [{ type: "text", text: "ambiguous" }] } });
await emit("agent_settled", {});

// Run 3: length stopReason.
await emit("before_agent_start", { messageType: "user", prompt: "long prompt" });
await emit("message_end", { message: { role: "assistant", stopReason: "length", content: [{ type: "text", text: "truncated" }] } });
await emit("agent_settled", { aborted: false });

// Run 4: deferred stopReason + mid-stream steer input.
await emit("before_agent_start", { messageType: "user", prompt: "deferred prompt" });
await emit("input", { text: "steer override", streamingBehavior: "steer" });
await emit("message_end", { message: { role: "assistant", stopReason: "deferred", content: [] } });
await emit("agent_settled", { aborted: false });

// Resume/shutdown cycle.
await emit("session_shutdown", { reason: "resume" });
sessionId = "pi-hermetic-resumed";
await emit("session_start", { reason: "resume" });

console.log(JSON.stringify({ allowTop, allowNested, denyNested, appended }));
`
	if err := os.WriteFile(harnessPath, []byte(harness), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(nodeBin, harnessPath, extPath, denyFlag).CombinedOutput()
	if err != nil {
		t.Fatalf("node harness failed: %v\n%s", err, out)
	}
	var summary struct {
		AllowTop    any `json:"allowTop"`
		AllowNested any `json:"allowNested"`
		DenyNested  struct {
			Block  bool   `json:"block"`
			Reason string `json:"reason"`
		} `json:"denyNested"`
		Appended []struct {
			CustomType string `json:"customType"`
			Data       struct {
				Version    int    `json:"version"`
				SessionID  string `json:"sessionId"`
				TurnID     string `json:"turnId"`
				Aborted    *bool  `json:"aborted"`
				StopReason string `json:"stopReason"`
				Outcome    string `json:"outcome"`
			} `json:"data"`
		} `json:"appended"`
	}
	if err := json.Unmarshal(out, &summary); err != nil {
		t.Fatalf("invalid harness output: %v (%s)", err, out)
	}
	if summary.AllowTop != nil || summary.AllowNested != nil {
		t.Fatalf("allowed tool calls were blocked: top=%v nested=%v", summary.AllowTop, summary.AllowNested)
	}
	if !summary.DenyNested.Block || summary.DenyNested.Reason != "cancelled by test" {
		t.Fatalf("nested tool call was not blocked on cancel denial: %+v", summary.DenyNested)
	}
	if len(summary.Appended) != 4 {
		t.Fatalf("expected 4 roami.settlement entries, got %d: %+v", len(summary.Appended), summary.Appended)
	}
	// Run 1: succeeded with explicit aborted=false.
	s0 := summary.Appended[0]
	if s0.CustomType != "roami.settlement" || s0.Data.Version != 1 || s0.Data.SessionID != "pi-hermetic-1" ||
		s0.Data.Aborted == nil || *s0.Data.Aborted || s0.Data.StopReason != "stop" || s0.Data.Outcome != "succeeded" {
		t.Fatalf("unexpected run 1 settlement: %+v", s0)
	}
	// Run 2: same prompt must have distinct turnId and nil aborted (fail closed).
	s1 := summary.Appended[1]
	if s1.Data.TurnID == "" || s1.Data.TurnID == s0.Data.TurnID || s1.Data.Aborted != nil || s1.Data.Outcome != "unknown" {
		t.Fatalf("run 2 missing-aborted / distinct turnId contract violated: %+v (run1=%s)", s1, s0.Data.TurnID)
	}
	// Run 3: length.
	s2 := summary.Appended[2]
	if s2.Data.Aborted == nil || *s2.Data.Aborted || s2.Data.StopReason != "length" || s2.Data.Outcome != "length" {
		t.Fatalf("unexpected run 3 length settlement: %+v", s2)
	}
	// Run 4: deferred.
	s3 := summary.Appended[3]
	if s3.Data.Aborted == nil || *s3.Data.Aborted || s3.Data.StopReason != "deferred" || s3.Data.Outcome != "deferred" {
		t.Fatalf("unexpected run 4 deferred settlement: %+v", s3)
	}

	// Verify emitted Roami callback events.
	rawEvents, err := os.ReadFile(eventsLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawEvents)), "\n")
	var events []map[string]any
	for _, line := range lines {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("invalid event JSON: %v (%s)", err, line)
		}
		events = append(events, ev)
	}
	// Find nested PreToolUse and missing-aborted agent_settled events.
	sawNestedPre, sawMissingAborted, sawSteer, sawResumeStart := false, false, false, false
	for _, ev := range events {
		if ev["hook_event_name"] == "PreToolUse" && ev["tool_use_id"] == "call-1/1" && ev["source"] == "call-1" {
			sawNestedPre = true
		}
		if ev["hook_event_name"] == "agent_settled" && ev["notification_type"] == "missing_aborted" && ev["source"] == "invalid_aborted" {
			sawMissingAborted = true
		}
		if ev["hook_event_name"] == "UserPromptSubmit" && ev["source"] == "steer" && ev["prompt"] == "steer override" {
			sawSteer = true
		}
		if ev["hook_event_name"] == "SessionStart" && ev["source"] == "resume" && ev["session_id"] == "pi-hermetic-resumed" {
			sawResumeStart = true
		}
	}
	if !sawNestedPre || !sawMissingAborted || !sawSteer || !sawResumeStart {
		t.Fatalf("missing expected emitted events: nested=%v missingAborted=%v steer=%v resume=%v", sawNestedPre, sawMissingAborted, sawSteer, sawResumeStart)
	}
}

func jsonQuote(value string) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func TestInstalledPiReadOnlyExtensionAndHelpContract(t *testing.T) {
	binary, err := exec.LookPath("pi")
	if err != nil {
		if candidate := filepath.Join(os.Getenv("HOME"), ".local", "bin", "pi"); candidate != "" {
			if _, statErr := os.Stat(candidate); statErr == nil {
				binary = candidate
			}
		}
	}
	if binary == "" {
		t.Skip("pi binary not installed in environment")
	}

	root := t.TempDir()
	piHome := filepath.Join(root, "pi-home")
	workdir := filepath.Join(root, "work")
	dataDir := filepath.Join(root, "data")
	for _, dir := range []string{piHome, workdir, dataDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PI_CODING_AGENT_DIR", piHome)

	// Fake roami executable that records every stdin event received from the real Pi extension.
	logPath := filepath.Join(root, "events.jsonl")
	fakeRoami := filepath.Join(root, "roami-callback")
	callbackScript := "#!/bin/sh\ncat >> " + shellQuote(logPath) + "\nprintf '\\n' >> " + shellQuote(logPath) + "\nprintf '{}\\n'\n"
	if err := os.WriteFile(fakeRoami, []byte(callbackScript), 0700); err != nil {
		t.Fatal(err)
	}

	args, err := PreparePi(context.Background(), SessionOptions{
		Binary:     binary,
		Executable: fakeRoami,
		Directory:  workdir,
		DataDir:    dataDir,
	})
	if err != nil || len(args) != 4 {
		t.Fatalf("PreparePi against installed pi failed: %v %v", args, err)
	}

	cmdArgs := append([]string{"--mode", "rpc", "--offline", "--no-extensions", "--session-id", "contract-probe-1"}, args...)
	cmd := exec.Command(binary, cmdArgs...)
	cmd.Dir = workdir
	cmd.Env = append(os.Environ(), "PI_CODING_AGENT_DIR="+piHome)
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("real pi failed loading generated extension: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("extension did not emit lifecycle events: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected session_start and session_shutdown events, got: %s", raw)
	}
	var startEvent, endEvent map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &startEvent); err != nil {
		t.Fatalf("invalid start event JSON: %v (%s)", err, lines[0])
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &endEvent); err != nil {
		t.Fatalf("invalid end event JSON: %v (%s)", err, lines[len(lines)-1])
	}
	if startEvent["hook_event_name"] != "SessionStart" || startEvent["session_id"] != "contract-probe-1" {
		t.Fatalf("unexpected start event: %#v", startEvent)
	}
	if endEvent["hook_event_name"] != "SessionEnd" || endEvent["session_id"] != "contract-probe-1" {
		t.Fatalf("unexpected end event: %#v", endEvent)
	}
}
