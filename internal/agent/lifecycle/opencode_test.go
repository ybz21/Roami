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

func writeFakeOpenCodeBinary(t *testing.T, helpText string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "opencode")
	script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then\n  printf '%s\\n' '" + helpText + "'\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenCodeInteractivePreparerRegisteredAndResumeArgs(t *testing.T) {
	if !HasInteractivePreparer("opencode") {
		t.Fatal("opencode InteractivePreparer not registered")
	}
	args, clearUUID, ok := ResumeInteractiveArgs("opencode", "ses_01JXTEST")
	if !ok || !clearUUID || !slices.Equal(args, []string{"--session", "ses_01JXTEST"}) {
		t.Fatalf("ResumeInteractiveArgs=%v clear=%v ok=%v", args, clearUUID, ok)
	}
}

func TestPrepareOpenCodeConfigInstallsScopedPluginAndStableExecutable(t *testing.T) {
	root := t.TempDir()
	releaseBin := filepath.Join(root, "releases", "2026-1209", "bin")
	if err := os.MkdirAll(releaseBin, 0o700); err != nil {
		t.Fatal(err)
	}
	releaseExe := filepath.Join(releaseBin, "roami")
	if err := os.WriteFile(releaseExe, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "releases", "2026-1209"), filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	stableExe := filepath.Join(root, "current", "bin", "roami")

	workdir := t.TempDir()
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	dbDir := t.TempDir()
	fakeBin := writeFakeOpenCodeBinary(t, "FLAGS:\n  --standalone\n  --session string\n  --prompt string\n  --auto")

	prepared, err := PrepareOpenCodeConfig(context.Background(), SessionOptions{
		Binary:      fakeBin,
		Executable:  releaseExe,
		Directory:   workdir,
		DataDir:     dataDir,
		HomeDir:     homeDir,
		DatabaseDir: dbDir,
	})
	if err != nil {
		t.Fatalf("PrepareOpenCodeConfig: %v", err)
	}
	if !slices.Equal(prepared.Args, []string{"--standalone"}) {
		t.Fatalf("Args=%v want [--standalone]", prepared.Args)
	}
	entry := filepath.Join(prepared.PluginDir, "index.js")
	pluginBytes, err := os.ReadFile(entry)
	if err != nil || !strings.Contains(string(pluginBytes), "roami.lifecycle") {
		t.Fatalf("plugin entrypoint missing or malformed: %v", err)
	}
	if len(prepared.Callback) == 0 || prepared.Callback[0] != stableExe {
		t.Fatalf("callback did not use stable executable %q: %v", stableExe, prepared.Callback)
	}
	joined := strings.Join(prepared.Callback, " ")
	for _, want := range []string{"--home " + homeDir, "--data-dir " + dataDir, "--database-dir " + dbDir, "agent execution event --executor opencode --file -"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("callback missing %q: %v", want, prepared.Callback)
		}
	}

	rawConfig, err := prepared.ConfigContent("provider/model-1")
	if err != nil {
		t.Fatalf("ConfigContent: %v", err)
	}
	var parsed struct {
		Model   string `json:"model"`
		Plugins []struct {
			Package string `json:"package"`
			Options struct {
				Callback []string `json:"callback"`
			} `json:"options"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal([]byte(rawConfig), &parsed); err != nil {
		t.Fatalf("invalid config JSON: %v", err)
	}
	if parsed.Model != "provider/model-1" || len(parsed.Plugins) != 1 || parsed.Plugins[0].Package != prepared.PluginDir || !slices.Equal(parsed.Plugins[0].Options.Callback, prepared.Callback) {
		t.Fatalf("unexpected OPENCODE_CONFIG_CONTENT: %+v", parsed)
	}

	// Empty model must be omitted from OPENCODE_CONFIG_CONTENT.
	noModelConfig, err := prepared.ConfigContent("")
	if err != nil || strings.Contains(noModelConfig, `"model"`) {
		t.Fatalf("empty model leaked into config: %s err=%v", noModelConfig, err)
	}

	// Without DataDir, OpenCodeHookConfiguration must fail closed rather than emitting a fake npm package name.
	if _, err := OpenCodeHookConfiguration(releaseExe); err == nil || err.Error() != "OPENCODE_SCOPED_PLUGIN_REQUIRES_PREPARE" {
		t.Fatalf("OpenCodeHookConfiguration err=%v want OPENCODE_SCOPED_PLUGIN_REQUIRES_PREPARE", err)
	}

	// With prepared DataDir, OpenCodeHookConfigurationForDataDir emits the real absolute PluginDir and stable symlink.
	hookCfg, err := OpenCodeHookConfigurationForDataDir(releaseExe, dataDir)
	if err != nil {
		t.Fatalf("OpenCodeHookConfigurationForDataDir: %v", err)
	}
	hookJSON, _ := json.Marshal(hookCfg)
	if !strings.Contains(string(hookJSON), stableExe) || !strings.Contains(string(hookJSON), prepared.PluginDir) {
		t.Fatalf("OpenCodeHookConfigurationForDataDir=%s", hookJSON)
	}
	if _, err := OpenCodeHookConfigurationForDataDir(releaseExe, t.TempDir()); err == nil || err.Error() != "OPENCODE_LIFECYCLE_UNAVAILABLE" {
		t.Fatalf("unprepared DataDir hook config err=%v", err)
	}

	// PrepareInteractiveConfig dispatch through registry must return args and InteractiveEnvBuilder.
	args, envBuilder, supported, err := PrepareInteractiveConfig(context.Background(), "opencode", SessionOptions{
		Binary:     fakeBin,
		Executable: releaseExe,
		Directory:  workdir,
		DataDir:    dataDir,
	})
	if err != nil || !supported || !slices.Equal(args, []string{"--standalone"}) || envBuilder == nil {
		t.Fatalf("PrepareInteractiveConfig=%v env=%v supported=%v err=%v", args, envBuilder, supported, err)
	}
	envMap, err := envBuilder.Env("provider/model-2")
	if err != nil || !strings.Contains(envMap["OPENCODE_CONFIG_CONTENT"], `"provider/model-2"`) || !strings.Contains(envMap["OPENCODE_CONFIG_CONTENT"], prepared.PluginDir) {
		t.Fatalf("envBuilder.Env=%v err=%v", envMap, err)
	}
}

func TestPrepareOpenCodeRejectsInvalidPathsUnsupportedBinaryAndEmptyConfig(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "roami")
	fakeGood := writeFakeOpenCodeBinary(t, "--standalone --session --prompt")
	if _, err := PrepareOpenCode(context.Background(), SessionOptions{
		Binary: fakeGood, Executable: "relative/roami", Directory: dir, DataDir: dir,
	}); err == nil || err.Error() != "INVALID_OPENCODE_LIFECYCLE_PATH" {
		t.Fatalf("relative executable err=%v", err)
	}
	if _, err := PrepareOpenCode(context.Background(), SessionOptions{
		Binary: fakeGood, Executable: exe, Directory: dir, DataDir: dir, HomeDir: "rel-home",
	}); err == nil || err.Error() != "INVALID_OPENCODE_LIFECYCLE_PATH" {
		t.Fatalf("relative home err=%v", err)
	}

	fakeOld := writeFakeOpenCodeBinary(t, "--session --prompt")
	if _, err := PrepareOpenCode(context.Background(), SessionOptions{
		Binary: fakeOld, Executable: exe, Directory: dir, DataDir: dir,
	}); err == nil || err.Error() != "OPENCODE_LIFECYCLE_UNAVAILABLE" {
		t.Fatalf("missing --standalone err=%v", err)
	}

	for _, bad := range []OpenCodePreparedConfig{
		{},
		{PluginDir: "relative/plugin", Callback: []string{exe}},
		{PluginDir: dir, Callback: nil},
		{PluginDir: dir, Callback: []string{exe, ""}},
	} {
		if _, err := bad.ConfigContent("provider/m"); err == nil || err.Error() != "OPENCODE_LIFECYCLE_UNAVAILABLE" {
			t.Fatalf("bad config %+v unexpectedly succeeded: %v", bad, err)
		}
		if _, err := bad.Env("provider/m"); err == nil || err.Error() != "OPENCODE_LIFECYCLE_UNAVAILABLE" {
			t.Fatalf("bad config Env %+v unexpectedly succeeded: %v", bad, err)
		}
	}
}

func TestOpenCodePluginNodeInboxDeliveryCancellationAndChildIsolation(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node binary not available")
	}

	tmp := t.TempDir()
	pluginPath := filepath.Join(tmp, "opencode_plugin.mjs")
	if err := os.WriteFile(pluginPath, openCodeLifecyclePluginJS, 0o600); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(tmp, "events.jsonl")
	callbackScript := filepath.Join(tmp, "sink.mjs")
	sinkCode := `import fs from "node:fs";
const input = fs.readFileSync(0, "utf8");
fs.appendFileSync(process.argv[2], input + "\n");
`
	if err := os.WriteFile(callbackScript, []byte(sinkCode), 0o600); err != nil {
		t.Fatal(err)
	}

	runnerPath := filepath.Join(tmp, "runner.mjs")
	runnerCode := `import { pathToFileURL } from "node:url";
const [pluginPath, nodeBin, sinkPath, outPath] = process.argv.slice(2);
const mod = await import(pathToFileURL(pluginPath).href);
const plugin = mod.default;
if (!plugin || plugin.id !== "roami.lifecycle" || typeof plugin.setup !== "function") {
  throw new Error("invalid plugin export");
}

const events = [
  // Root session created
  { type: "session.created", data: { sessionID: "ses_root_01" } },
  // Turn A enqueued (must NOT emit UserPromptSubmit yet) then delivered
  { type: "session.inbox.enqueued", data: { sessionID: "ses_root_01", inboxID: "msg_turn_A", item: { type: "user", payload: { text: "prompt A" } } } },
  { type: "session.inbox.delivered", data: { sessionID: "ses_root_01", inboxID: "msg_turn_A" } },
  { type: "session.tool.called", data: { sessionID: "ses_root_01", id: "call_A1" } },
  // Turn B queued while Turn A is still in flight: MUST NOT overwrite Turn A
  { type: "session.inbox.enqueued", data: { sessionID: "ses_root_01", inboxID: "msg_turn_B", item: { type: "user", payload: { text: "prompt B" } } } },
  // Child subagent session created & completes during Turn A: MUST be ignored completely
  { type: "session.created", data: { sessionID: "ses_child_01", parentID: "ses_root_01" } },
  { type: "session.inbox.enqueued", data: { sessionID: "ses_child_01", inboxID: "msg_child_1", item: { type: "user", payload: { text: "child work" } } } },
  { type: "session.inbox.delivered", data: { sessionID: "ses_child_01", inboxID: "msg_child_1" } },
  { type: "session.execution.succeeded", data: { sessionID: "ses_child_01" } },
  { type: "session.deleted", data: { sessionID: "ses_child_01" } },
  // Turn A finishes tool, writes answer, and completes with A's identity
  { type: "session.tool.success", data: { sessionID: "ses_root_01", id: "call_A1" } },
  { type: "session.text.ended", data: { sessionID: "ses_root_01", assistantMessageID: "asst_A", text: "answer A" } },
  { type: "session.execution.succeeded", data: { sessionID: "ses_root_01" } },
  // Now Turn B is delivered and completes
  { type: "session.inbox.delivered", data: { sessionID: "ses_root_01", inboxID: "msg_turn_B" } },
  { type: "session.text.ended", data: { sessionID: "ses_root_01", assistantMessageID: "asst_B", text: "answer B" } },
  { type: "session.execution.succeeded", data: { sessionID: "ses_root_01" } },
  // Turn C active while Turn D is enqueued then cancelled before delivery
  { type: "session.inbox.enqueued", data: { sessionID: "ses_root_01", inboxID: "msg_turn_C", item: { type: "user", payload: { text: "prompt C" } } } },
  { type: "session.inbox.delivered", data: { sessionID: "ses_root_01", inboxID: "msg_turn_C" } },
  { type: "session.inbox.enqueued", data: { sessionID: "ses_root_01", inboxID: "msg_turn_D", item: { type: "user", payload: { text: "prompt D cancelled" } } } },
  { type: "session.inbox.cancelled", data: { sessionID: "ses_root_01", inboxID: "msg_turn_D" } },
  // Stray delivery after cancellation must be ignored
  { type: "session.inbox.delivered", data: { sessionID: "ses_root_01", inboxID: "msg_turn_D" } },
  { type: "session.text.ended", data: { sessionID: "ses_root_01", assistantMessageID: "asst_C", text: "answer C" } },
  { type: "session.execution.succeeded", data: { sessionID: "ses_root_01" } },
  { type: "session.deleted", data: { sessionID: "ses_root_01" } },
];

let subscribedTypes = [];
let doneResolve;
const done = new Promise((r) => { doneResolve = r; });

const dispose = plugin.setup({
  options: { callback: [nodeBin, sinkPath, outPath] },
  event: {
    subscribe({ types }) {
      subscribedTypes = types;
      return {
        async *[Symbol.asyncIterator]() {
          for (const ev of events) {
            yield ev;
          }
          doneResolve();
        },
      };
    },
  },
});

await done;
await new Promise((r) => setTimeout(r, 50));
dispose();

if (!subscribedTypes.includes("session.inbox.delivered") || !subscribedTypes.includes("session.inbox.cancelled")) {
  throw new Error("missing inbox subscription types: " + JSON.stringify(subscribedTypes));
}
`
	if err := os.WriteFile(runnerPath, []byte(runnerCode), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(nodeBin, runnerPath, pluginPath, nodeBin, callbackScript, outPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node plugin harness failed: %v\n%s", err, out)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read emitted events: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	type emitted struct {
		Type          string   `json:"type"`
		Hook          string   `json:"hook_event_name"`
		SessionID     string   `json:"session_id"`
		TurnID        string   `json:"turn_id"`
		Prompt        string   `json:"prompt"`
		ToolID        string   `json:"tool_use_id"`
		Inputs        []string `json:"input-messages"`
		LastAssistant string   `json:"last-assistant-message"`
	}
	got := make([]emitted, 0, len(lines))
	for _, line := range lines {
		var ev emitted
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		if ev.SessionID != "ses_root_01" {
			t.Fatalf("child or foreign session leaked into emitted events: %+v", ev)
		}
		got = append(got, ev)
	}

	want := []emitted{
		{Hook: "SessionStart", SessionID: "ses_root_01"},
		{Hook: "UserPromptSubmit", SessionID: "ses_root_01", TurnID: "msg_turn_A", Prompt: "prompt A"},
		{Hook: "PreToolUse", SessionID: "ses_root_01", TurnID: "msg_turn_A", ToolID: "call_A1"},
		{Hook: "PostToolUse", SessionID: "ses_root_01", TurnID: "msg_turn_A", ToolID: "call_A1"},
		{Type: "opencode.execution.succeeded", SessionID: "ses_root_01", TurnID: "msg_turn_A", Inputs: []string{"prompt A"}, LastAssistant: "answer A"},
		{Hook: "UserPromptSubmit", SessionID: "ses_root_01", TurnID: "msg_turn_B", Prompt: "prompt B"},
		{Type: "opencode.execution.succeeded", SessionID: "ses_root_01", TurnID: "msg_turn_B", Inputs: []string{"prompt B"}, LastAssistant: "answer B"},
		{Hook: "UserPromptSubmit", SessionID: "ses_root_01", TurnID: "msg_turn_C", Prompt: "prompt C"},
		{Type: "opencode.execution.succeeded", SessionID: "ses_root_01", TurnID: "msg_turn_C", Inputs: []string{"prompt C"}, LastAssistant: "answer C"},
		{Hook: "SessionEnd", SessionID: "ses_root_01"},
	}
	if len(got) != len(want) {
		t.Fatalf("emitted %d events, want %d:\ngot=%+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Type != want[i].Type ||
			got[i].Hook != want[i].Hook ||
			got[i].SessionID != want[i].SessionID ||
			got[i].TurnID != want[i].TurnID ||
			got[i].Prompt != want[i].Prompt ||
			got[i].ToolID != want[i].ToolID ||
			got[i].LastAssistant != want[i].LastAssistant ||
			!slices.Equal(got[i].Inputs, want[i].Inputs) {
			t.Fatalf("event[%d] mismatch:\n got=%+v\nwant=%+v", i, got[i], want[i])
		}
	}
}
