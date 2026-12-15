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
	"time"
)

func antigravityFixtureOptions(t *testing.T) (SessionOptions, string) {
	t.Helper()
	root := t.TempDir()
	releaseBin := filepath.Join(root, "releases", "2026-1209", "bin")
	if err := os.MkdirAll(releaseBin, 0700); err != nil {
		t.Fatal(err)
	}
	releaseExe := filepath.Join(releaseBin, "roami")
	if err := os.WriteFile(releaseExe, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "releases", "2026-1209"), filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	stableExe := filepath.Join(root, "current", "bin", "roami")

	agyBin := filepath.Join(root, "agy")
	script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then\n  printf '%s\\n' '--settings' '--add-dir' '--prompt-interactive' '--conversation' '--log-file' >&2\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(agyBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	workdir := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workdir, 0700); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "data")
	return SessionOptions{
		Binary:      agyBin,
		Executable:  releaseExe,
		Directory:   workdir,
		HomeDir:     filepath.Join(root, "home"),
		DataDir:     dataDir,
		DatabaseDir: filepath.Join(dataDir, "database"),
	}, stableExe
}

func TestAntigravityInteractivePreparerRegistrationAndResume(t *testing.T) {
	if !HasInteractivePreparer("antigravity") {
		t.Fatal("antigravity InteractivePreparer not registered")
	}
	if err := RegisterInteractivePreparer(&stubInteractivePreparer{kind: "antigravity"}); err == nil || !strings.Contains(err.Error(), "INTERACTIVE_PREPARER_ALREADY_REGISTERED") {
		t.Fatalf("duplicate antigravity registration err=%v", err)
	}
	var typedNil *antigravityInteractivePreparer
	if err := RegisterInteractivePreparer(typedNil); err == nil || err.Error() != "INVALID_INTERACTIVE_PREPARER" {
		t.Fatalf("typed-nil registration err=%v", err)
	}
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	args, clearUUID, ok := ResumeInteractiveArgs("antigravity", convID)
	if !ok || !clearUUID || len(args) != 2 || args[0] != "--conversation" || args[1] != convID {
		t.Fatalf("ResumeInteractiveArgs=%v clear=%v ok=%v", args, clearUUID, ok)
	}
}

func TestPrepareAntigravityScopesHooksAndRespectsOAuthVsAPIKey(t *testing.T) {
	t.Run("oauth mode omits modelProvider override", func(t *testing.T) {
		t.Setenv("GEMINI_API_KEY", "")
		options, stableExe := antigravityFixtureOptions(t)
		args, err := PrepareAntigravity(context.Background(), options)
		if err != nil {
			t.Fatalf("PrepareAntigravity: %v", err)
		}
		if len(args) != 6 || args[0] != "--settings" || args[2] != "--add-dir" || args[3] != options.Directory || args[4] != "--add-dir" {
			t.Fatalf("unexpected args: %q", args)
		}
		var settings map[string]any
		if err := json.Unmarshal([]byte(args[1]), &settings); err != nil {
			t.Fatal(err)
		}
		if _, hasProvider := settings["modelProvider"]; hasProvider {
			t.Fatalf("OAuth mode must not inject modelProvider: %s", args[1])
		}
		if _, hasAltScreen := settings["altScreenMode"]; hasAltScreen {
			t.Fatalf("PrepareAntigravity should persist altScreenMode to settings.json instead of overriding via --settings: %s", args[1])
		}
		persistedRaw, err := os.ReadFile(filepath.Join(options.HomeDir, ".gemini", "antigravity-cli", "settings.json"))
		if err != nil {
			t.Fatalf("expected settings.json to be written: %v", err)
		}
		var persisted map[string]any
		if err := json.Unmarshal(persistedRaw, &persisted); err != nil {
			t.Fatal(err)
		}
		if persisted["altScreenMode"] != "always" {
			t.Fatalf("persisted altScreenMode = %v, want always", persisted["altScreenMode"])
		}
		hookDir := args[5]
		meta, ok := ReadAntigravityLaunchMetadata(hookDir)
		if !ok || meta.Executable != stableExe || meta.LockDir != filepath.Join(options.DatabaseDir, "meta.db.lifecycle-locks") {
			t.Fatalf("unexpected launch metadata: %+v ok=%v", meta, ok)
		}
		hooksRaw, err := os.ReadFile(filepath.Join(hookDir, ".agents", "hooks.json"))
		if err != nil {
			t.Fatal(err)
		}
		var hooks map[string]map[string][]map[string]any
		if err := json.Unmarshal(hooksRaw, &hooks); err != nil {
			t.Fatal(err)
		}
		spec := hooks["roami-lifecycle"]
		if len(spec) != 5 {
			t.Fatalf("expected 5 hook events, got %+v", spec)
		}
		for _, flat := range []string{"SessionStart", "PreInvocation", "Stop"} {
			if len(spec[flat]) != 1 || spec[flat][0]["type"] != "command" || !strings.Contains(spec[flat][0]["command"].(string), "roami_hook_bridge.py") {
				t.Fatalf("invalid flat hook %s: %+v", flat, spec[flat])
			}
		}
		for _, grouped := range []string{"PreToolUse", "PostToolUse"} {
			if len(spec[grouped]) != 1 || spec[grouped][0]["matcher"] != "*" {
				t.Fatalf("invalid grouped hook %s: %+v", grouped, spec[grouped])
			}
			inner := spec[grouped][0]["hooks"].([]any)
			if len(inner) != 1 || !strings.Contains(inner[0].(map[string]any)["command"].(string), "roami_hook_bridge.py") {
				t.Fatalf("invalid grouped hook handler %s: %+v", grouped, spec[grouped])
			}
		}
		bridgeRaw, err := os.ReadFile(filepath.Join(hookDir, "roami_hook_bridge.py"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(bridgeRaw), stableExe) || !strings.Contains(string(bridgeRaw), `"--executor","antigravity"`) {
			t.Fatalf("bridge missing stable executable or executor flag: %s", bridgeRaw)
		}
	})

	t.Run("api key mode sets gemini modelProvider", func(t *testing.T) {
		t.Setenv("GEMINI_API_KEY", "test-api-key")
		options, _ := antigravityFixtureOptions(t)
		args, err := PrepareAntigravity(context.Background(), options)
		if err != nil {
			t.Fatalf("PrepareAntigravity: %v", err)
		}
		var settings map[string]any
		if err := json.Unmarshal([]byte(args[1]), &settings); err != nil {
			t.Fatal(err)
		}
		if settings["modelProvider"] != "gemini" {
			t.Fatalf("API key mode missing modelProvider=gemini: %s", args[1])
		}
	})

	t.Run("preserves explicit never in settings.json", func(t *testing.T) {
		t.Setenv("GEMINI_API_KEY", "")
		options, _ := antigravityFixtureOptions(t)
		agyDir := filepath.Join(options.HomeDir, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(agyDir, 0700); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(agyDir, "settings.json")
		if err := os.WriteFile(settingsPath, []byte(`{"altScreenMode":"never","theme":"dark"}`), 0600); err != nil {
			t.Fatal(err)
		}
		args, err := PrepareAntigravity(context.Background(), options)
		if err != nil {
			t.Fatalf("PrepareAntigravity: %v", err)
		}
		var cliSettings map[string]any
		if err := json.Unmarshal([]byte(args[1]), &cliSettings); err != nil {
			t.Fatal(err)
		}
		if _, hasAltScreen := cliSettings["altScreenMode"]; hasAltScreen {
			t.Fatalf("CLI --settings must not override explicit settings.json altScreenMode=never: %s", args[1])
		}
		raw, err := os.ReadFile(settingsPath)
		if err != nil {
			t.Fatal(err)
		}
		var persisted map[string]any
		if err := json.Unmarshal(raw, &persisted); err != nil {
			t.Fatal(err)
		}
		if persisted["altScreenMode"] != "never" || persisted["theme"] != "dark" {
			t.Fatalf("explicit settings.json was clobbered: %s", raw)
		}
	})
}

func TestAntigravityHookConfigurationUsesBridgeAndStableSymlink(t *testing.T) {
	options, stableExe := antigravityFixtureOptions(t)
	cfg, err := AntigravityHookConfiguration(options.Executable)
	if err != nil {
		t.Fatal(err)
	}
	spec := cfg["roami-lifecycle"].(map[string]any)
	command := spec["Stop"].([]any)[0].(map[string]any)["command"].(string)
	if !strings.Contains(command, stableExe) || !strings.Contains(command, `"--executor","antigravity"`) {
		t.Fatalf("hook config did not preserve stable symlink or bridge callback: %s", command)
	}

	// Execute the emitted hook-config command against a mock roami to prove camelCase -> SessionEvent translation.
	captureFile := filepath.Join(t.TempDir(), "captured.json")
	mockRoami := filepath.Join(t.TempDir(), "roami")
	mockScript := `#!/usr/bin/env python3
import sys
with open(` + jsonStringLiteral(captureFile) + `, "w", encoding="utf-8") as fh:
    fh.write(sys.stdin.read())
print("{}")
`
	if err := os.WriteFile(mockRoami, []byte(mockScript), 0700); err != nil {
		t.Fatal(err)
	}
	manualCfg, err := AntigravityHookConfiguration(mockRoami)
	if err != nil {
		t.Fatal(err)
	}
	manualSpec := manualCfg["roami-lifecycle"].(map[string]any)
	stopCmd := manualSpec["Stop"].([]any)[0].(map[string]any)["command"].(string)

	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	payload, _ := json.Marshal(map[string]any{
		"hookEventName":      "Stop",
		"conversationId":     convID,
		"rootConversationId": convID,
		"lastUserInput":      "hello manual hook",
		"terminationReason":  "NO_TOOL_CALL",
		"fullyIdle":          true,
	})
	cmd := exec.Command("/bin/sh", "-c", stopCmd)
	cmd.Stdin = strings.NewReader(string(payload))
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "{}" {
		t.Fatalf("manual hook command failed: %v (%s)", err, out)
	}
	capturedRaw, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(capturedRaw, &got); err != nil {
		t.Fatal(err)
	}
	if got["hook_event_name"] != "Stop" || got["session_id"] != convID || got["source"] != "NO_TOOL_CALL" || got["notification_type"] != "fully_idle" {
		t.Fatalf("manual hook did not translate camelCase payload: %+v", got)
	}
}

func TestAntigravityHookBridgeTranslatesEventsStrictStopAndLargeTranscript(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	options, _ := antigravityFixtureOptions(t)
	captureFile := filepath.Join(t.TempDir(), "captured.json")
	mockRoami := filepath.Join(t.TempDir(), "roami")
	mockScript := `#!/usr/bin/env python3
import json, os, sys
data = sys.stdin.read()
with open(` + jsonStringLiteral(captureFile) + `, "w", encoding="utf-8") as fh:
    fh.write(data)
if os.environ.get("ROAMI_MOCK_DENY") == "1":
    print(json.dumps({"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": "cancelled"}}))
else:
    print("{}")
`
	if err := os.WriteFile(mockRoami, []byte(mockScript), 0700); err != nil {
		t.Fatal(err)
	}
	options.Executable = mockRoami
	args, err := PrepareAntigravity(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	bridgePath := filepath.Join(args[5], "roami_hook_bridge.py")

	// Build a large (> 4 MiB) transcript so any full-file scan on tool/start hooks would be exposed,
	// and verify Stop extracts the final answer via bounded reverse tail read.
	largeTranscript := filepath.Join(t.TempDir(), "transcript_full.jsonl")
	var b strings.Builder
	filler := strings.Repeat("x", 4096)
	for i := 0; i < 1100; i++ {
		b.WriteString(`{"step_index":0,"type":"GENERIC","status":"DONE","content":"` + filler + `"}` + "\n")
	}
	b.WriteString(`{"step_index":4,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nfix bug\n</USER_REQUEST>"}` + "\n")
	b.WriteString(`{"step_index":5,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command"}]}` + "\n")
	b.WriteString(`{"step_index":6,"type":"GENERIC","status":"DONE","content":"ok"}` + "\n")
	b.WriteString(`{"step_index":7,"type":"PLANNER_RESPONSE","status":"DONE","content":"Fixed cleanly."}` + "\n")
	if err := os.WriteFile(largeTranscript, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}

	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	runBridge := func(payload map[string]any, env ...string) (string, map[string]any, time.Duration) {
		t.Helper()
		_ = os.Remove(captureFile)
		raw, _ := json.Marshal(payload)
		start := time.Now()
		cmd := exec.Command("python3", bridgePath)
		cmd.Stdin = strings.NewReader(string(raw))
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("bridge failed: %v (%s)", err, out)
		}
		var captured map[string]any
		if rawCap, readErr := os.ReadFile(captureFile); readErr == nil {
			_ = json.Unmarshal(rawCap, &captured)
		}
		return strings.TrimSpace(string(out)), captured, elapsed
	}

	// SessionStart never touches transcriptPath (use nonexistent path to prove it).
	out, got, _ := runBridge(map[string]any{
		"hookEventName":      "SessionStart",
		"conversationId":     convID,
		"rootConversationId": convID,
		"transcriptPath":     "/nonexistent/should/not/be/opened.jsonl",
	})
	if out != "{}" || got["hook_event_name"] != "SessionStart" || got["session_id"] != convID {
		t.Fatalf("SessionStart out=%q captured=%+v", out, got)
	}

	// PreInvocation invocationNum=0 maps to UserPromptSubmit and persists turn_id=step-4 in O(1).
	out, got, _ = runBridge(map[string]any{
		"hookEventName":      "PreInvocation",
		"conversationId":     convID,
		"rootConversationId": convID,
		"invocationNum":      0,
		"initialNumSteps":    5,
		"lastUserInput":      "fix bug",
		"transcriptPath":     "/nonexistent/should/not/be/opened.jsonl",
	})
	if out != "{}" || got["hook_event_name"] != "UserPromptSubmit" || got["session_id"] != convID || got["turn_id"] != "step-4" || got["prompt"] != "fix bug" {
		t.Fatalf("PreInvocation inv=0 out=%q captured=%+v", out, got)
	}

	// Follow-up PreInvocation (invocationNum=1) is a no-op.
	out, got, _ = runBridge(map[string]any{
		"hookEventName":  "PreInvocation",
		"conversationId": convID,
		"invocationNum":  1,
		"lastUserInput":  "fix bug",
	})
	if out != "{}" || got != nil {
		t.Fatalf("PreInvocation inv=1 should be ignored: out=%q captured=%+v", out, got)
	}

	// PreToolUse cancel-deny reads turn_id from O(1) turn state without opening transcriptPath.
	for i := 0; i < 5; i++ {
		out, got, elapsed := runBridge(map[string]any{
			"hookEventName":      "PreToolUse",
			"conversationId":     convID,
			"rootConversationId": convID,
			"toolCall":           map[string]any{"id": "toolu_42", "name": "run_command"},
			"transcriptPath":     largeTranscript,
		}, "ROAMI_MOCK_DENY=1")
		var deny map[string]any
		if json.Unmarshal([]byte(out), &deny) != nil || deny["decision"] != "deny" || got["tool_use_id"] != "toolu_42" || got["turn_id"] != "step-4" {
			t.Fatalf("PreToolUse deny #%d out=%q captured=%+v", i, out, got)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("PreToolUse cancel-deny too slow (%v), likely scanning transcript", elapsed)
		}
	}

	// PostToolUse also reuses persisted turn_id without scanning transcriptPath.
	out, got, _ = runBridge(map[string]any{
		"hookEventName":      "PostToolUse",
		"conversationId":     convID,
		"rootConversationId": convID,
		"toolCall":           map[string]any{"id": "toolu_42", "name": "run_command"},
		"transcriptPath":     "/nonexistent/should/not/be/opened.jsonl",
	})
	if out != "{}" || got["hook_event_name"] != "PostToolUse" || got["turn_id"] != "step-4" || got["tool_use_id"] != "toolu_42" {
		t.Fatalf("PostToolUse out=%q captured=%+v", out, got)
	}

	// Stop extracts final assistant response from >4 MiB transcript via bounded tail read and sets explicit fully_idle.
	out, got, elapsed := runBridge(map[string]any{
		"hookEventName":      "Stop",
		"conversationId":     convID,
		"rootConversationId": convID,
		"lastUserInput":      "fix bug",
		"terminationReason":  "NO_TOOL_CALL",
		"fullyIdle":          true,
		"transcriptPath":     largeTranscript,
	})
	if out != "{}" || got["hook_event_name"] != "Stop" || got["turn_id"] != "step-4" || got["source"] != "NO_TOOL_CALL" || got["notification_type"] != "fully_idle" || got["last-assistant-message"] != "Fixed cleanly." {
		t.Fatalf("Stop out=%q captured=%+v", out, got)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Stop bounded tail read too slow: %v", elapsed)
	}

	// Missing terminationReason, missing fullyIdle, non-bool fullyIdle, and fullyIdle=false all fail closed.
	_, missingReason, _ := runBridge(map[string]any{
		"hookEventName":      "Stop",
		"conversationId":     convID,
		"rootConversationId": convID,
		"lastUserInput":      "fix bug",
		"fullyIdle":          true,
	})
	if missingReason["source"] != "MISSING_TERMINATION_REASON" {
		t.Fatalf("missing terminationReason=%+v", missingReason)
	}

	_, missingIdle, _ := runBridge(map[string]any{
		"hookEventName":      "Stop",
		"conversationId":     convID,
		"rootConversationId": convID,
		"lastUserInput":      "fix bug",
		"terminationReason":  "NO_TOOL_CALL",
	})
	if missingIdle["notification_type"] != "missing_fully_idle" {
		t.Fatalf("missing fullyIdle=%+v", missingIdle)
	}

	_, nonBoolIdle, _ := runBridge(map[string]any{
		"hookEventName":      "Stop",
		"conversationId":     convID,
		"rootConversationId": convID,
		"lastUserInput":      "fix bug",
		"terminationReason":  "NO_TOOL_CALL",
		"fullyIdle":          "true",
	})
	if nonBoolIdle["notification_type"] != "missing_fully_idle" {
		t.Fatalf("non-bool fullyIdle=%+v", nonBoolIdle)
	}

	_, falseIdle, _ := runBridge(map[string]any{
		"hookEventName":      "Stop",
		"conversationId":     convID,
		"rootConversationId": convID,
		"lastUserInput":      "fix bug",
		"terminationReason":  "NO_TOOL_CALL",
		"fullyIdle":          false,
	})
	if falseIdle["notification_type"] != "not_fully_idle" || falseIdle["background_tasks"] == nil {
		t.Fatalf("fullyIdle=false=%+v", falseIdle)
	}

	// Subagent event sets agent_id so root turn ignores it.
	const childID = "b1b2c3d4-1234-5678-9abc-0123456789ab"
	out, got, _ = runBridge(map[string]any{
		"hookEventName":      "Stop",
		"conversationId":     childID,
		"rootConversationId": convID,
		"lastUserInput":      "subtask",
	})
	if out != "{}" || got["agent_id"] != childID {
		t.Fatalf("subagent event missing agent_id: %+v", got)
	}
}

func TestPrepareAntigravityRejectsInvalidPathsAndUnavailableCLI(t *testing.T) {
	options, _ := antigravityFixtureOptions(t)

	badPath := options
	badPath.Directory = "relative/dir"
	if _, err := PrepareAntigravity(context.Background(), badPath); err == nil || err.Error() != "INVALID_ANTIGRAVITY_LIFECYCLE_PATH" {
		t.Fatalf("relative path err=%v", err)
	}

	badBin := options
	badBin.Binary = "/bin/false"
	if _, err := PrepareAntigravity(context.Background(), badBin); err == nil || err.Error() != "ANTIGRAVITY_LIFECYCLE_UNAVAILABLE" {
		t.Fatalf("missing flags err=%v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if args, err := PrepareAntigravity(ctx, options); err == nil || len(args) != 0 {
		t.Fatalf("cancelled prepare returned %v %v", args, err)
	}
}

func TestAntigravityTrustedWorkspaceArgs(t *testing.T) {
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0700); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(localBin, "agy")
	script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then printf '%s\\n' '--settings' >&2; exit 1; fi\nexit 2\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "workspace-link")
	if err := os.Symlink(workspace, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GEMINI_API_KEY", "fixture-key")

	args, err := AntigravityTrustedWorkspaceArgs(context.Background(), "agy", link)
	if err != nil || len(args) != 2 || args[0] != "--settings" {
		t.Fatalf("trusted workspace args = %q, %v", args, err)
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args[1]), &settings); err != nil {
		t.Fatal(err)
	}
	if _, exists := settings["modelProvider"]; exists {
		t.Fatalf("interactive settings changed the model provider: %s", args[1])
	}
	var trusted []string
	if err := json.Unmarshal(settings["trustedWorkspaces"], &trusted); err != nil {
		t.Fatal(err)
	}
	if want := []string{link, workspace}; !slices.Equal(trusted, want) {
		t.Fatalf("trustedWorkspaces = %q, want %q", trusted, want)
	}
}

func TestAntigravityTrustedWorkspaceArgsRequiresSettingsFlag(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "agy")
	script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then printf '%s\\n' '--add-dir'; exit 0; fi\nexit 1\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if args, err := AntigravityTrustedWorkspaceArgs(context.Background(), binary, root); err == nil || len(args) != 0 {
		t.Fatalf("unsupported settings returned %q, %v", args, err)
	}
}

func TestMergeAntigravityTrustedWorkspaceArgs(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(t.TempDir(), "workspace-link")
	if err := os.Symlink(root, workspace); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "settings.json")
	fileSettings := `{"theme":"dark","trustedWorkspaces":["existing",` + jsonStringLiteral(workspace) + `,"existing"],"limits":{"count":9007199254740993}}`
	if err := os.WriteFile(file, []byte(fileSettings), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		args  []string
		index int
		trust []string
		other map[string]string
	}{
		{"inline", []string{"--settings", ` {"modelProvider":"gemini"}`}, 1,
			[]string{workspace, root}, map[string]string{"modelProvider": `"gemini"`}},
		{"last inline with equals", []string{"--settings", `{ignored`, "--settings=" + `{"theme":"dark"}`, "-i", "--settings={ignored", "--", "--settings={ignored"}, 2,
			[]string{workspace, root}, map[string]string{"theme": `"dark"`}},
		{"absolute file", []string{"--settings", file}, 1,
			[]string{"existing", workspace, root}, map[string]string{"theme": `"dark"`, "limits": `{"count":9007199254740993}`}},
		{"workspace-relative file", []string{"--settings=" + filepath.Base(file)}, 0,
			[]string{"existing", workspace, root}, map[string]string{"theme": `"dark"`, "limits": `{"count":9007199254740993}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := slices.Clone(tc.args)
			merged, err := MergeAntigravityTrustedWorkspaceArgs(context.Background(), "unused", workspace, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(tc.args, original) {
				t.Fatalf("caller args changed: %q", tc.args)
			}
			if len(merged) != len(original) || !slices.Equal(merged[:tc.index], original[:tc.index]) ||
				!slices.Equal(merged[tc.index+1:], original[tc.index+1:]) {
				t.Fatalf("args outside the effective settings value changed: %q", merged)
			}
			value := merged[tc.index]
			if strings.HasPrefix(original[tc.index], "--settings=") {
				var ok bool
				value, ok = strings.CutPrefix(value, "--settings=")
				if !ok {
					t.Fatalf("settings flag form changed: %q", merged)
				}
			}
			var settings map[string]json.RawMessage
			if err := json.Unmarshal([]byte(value), &settings); err != nil {
				t.Fatal(err)
			}
			var trusted []string
			if err := json.Unmarshal(settings["trustedWorkspaces"], &trusted); err != nil || !slices.Equal(trusted, tc.trust) {
				t.Fatalf("trustedWorkspaces = %q (%v), want %q", trusted, err, tc.trust)
			}
			for key, want := range tc.other {
				if got := string(settings[key]); got != want {
					t.Errorf("settings[%q] = %s, want %s", key, got, want)
				}
			}
		})
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != fileSettings {
		t.Fatalf("settings file changed: %q (%v)", got, err)
	}
}

func TestMergeAntigravityTrustedWorkspaceArgsPrependsBeforeUserArgs(t *testing.T) {
	options, _ := antigravityFixtureOptions(t)
	args := []string{
		"--add-dir", "--settings", "--agent", "--settings", "--conversation", "--settings",
		"--conversation-id", "--settings", "--effort", "--settings", "-i", "--settings",
		"--input-format", "--settings", "--json-schema", "--settings", "--log-file", "--settings",
		"--mode", "--settings", "--model", "--settings", "--output-format", "--settings",
		"-p", "--settings", "--print", "--settings", "--print-timeout", "--settings",
		"--project", "--settings", "--prompt", "--settings", "--prompt-interactive", "--settings",
		"-r", "--settings", "--resume", "--settings", "--", "--settings={ignored",
	}
	original := slices.Clone(args)
	merged, err := MergeAntigravityTrustedWorkspaceArgs(context.Background(), options.Binary, options.Directory, args)
	if err != nil || len(merged) != len(args)+2 || merged[0] != "--settings" || !slices.Equal(merged[2:], original) {
		t.Fatalf("settings were not prepended: %q (%v)", merged, err)
	}
	if !slices.Equal(args, original) {
		t.Fatalf("caller args changed: %q", args)
	}
}

func TestMergeAntigravityTrustedWorkspaceArgsRejectsInvalidSettings(t *testing.T) {
	workspace := t.TempDir()
	oversize := filepath.Join(workspace, "oversize.json")
	if err := os.WriteFile(oversize, []byte("{}"+strings.Repeat(" ", 1<<20)), 0600); err != nil {
		t.Fatal(err)
	}
	invalidFile := filepath.Join(workspace, "invalid.json")
	if err := os.WriteFile(invalidFile, []byte(`null`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--settings"}, {"--settings", "{invalid"}, {"--settings", invalidFile}, {"--settings", oversize},
		{`--settings={"trustedWorkspaces":"existing"}`}, {`--settings={"trustedWorkspaces":null}`},
		{`--settings={"trustedWorkspaces":["existing",null]}`}, {`--settings={"trustedWorkspaces":[42]}`},
	} {
		original := slices.Clone(args)
		if merged, err := MergeAntigravityTrustedWorkspaceArgs(context.Background(), "unused", workspace, args); err == nil || merged != nil {
			t.Errorf("invalid args %q returned %q (%v)", args, merged, err)
		}
		if !slices.Equal(args, original) {
			t.Errorf("caller args changed: %q, want %q", args, original)
		}
	}
}

func TestInstalledAntigravityReadOnlyHelpContract(t *testing.T) {
	if os.Getenv("ROAMI_TEST_INSTALLED_ANTIGRAVITY") != "1" {
		t.Skip("explicit opt-in for installed Antigravity CLI help inspection")
	}
	binary, err := exec.LookPath("agy")
	if err != nil {
		t.Fatal(err)
	}
	executable, _ := os.Executable()
	args, err := PrepareAntigravity(context.Background(), SessionOptions{
		Binary:     binary,
		Executable: executable,
		Directory:  t.TempDir(),
		DataDir:    filepath.Join(t.TempDir(), "data"),
	})
	if err != nil || len(args) != 6 {
		t.Fatalf("installed agy rejected help contract: %v %v", args, err)
	}
}

func jsonStringLiteral(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
