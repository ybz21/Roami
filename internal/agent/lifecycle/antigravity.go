package agentlifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
)

const antigravityHookDirSegment = "antigravity-hooks"

func init() {
	mustRegisterInteractivePreparer(antigravityInteractivePreparer{})
}

type antigravityInteractivePreparer struct{}

func (antigravityInteractivePreparer) Kind() string { return "antigravity" }

func (antigravityInteractivePreparer) PrepareInteractive(ctx context.Context, options SessionOptions) ([]string, error) {
	return PrepareAntigravity(ctx, options)
}

func (antigravityInteractivePreparer) ResumeArgs(conversation string) ([]string, bool) {
	return []string{"--conversation", conversation}, true
}

// AntigravityLaunchMetadata records the resolved roami executable and lifecycle lock root
// for a prepared Antigravity hook bundle so resident TUI launch/resume can attach --log-file.
type AntigravityLaunchMetadata struct {
	Executable string `json:"executable"`
	LockDir    string `json:"lockDir"`
}

func antigravityHooksConfig(command string) map[string]any {
	flatHandler := func() []any {
		return []any{map[string]any{"type": "command", "command": command, "timeout": 5}}
	}
	groupedHandler := func() []any {
		return []any{map[string]any{
			"matcher": "*",
			"hooks":   []any{map[string]any{"type": "command", "command": command, "timeout": 5}},
		}}
	}
	return map[string]any{
		"roami-lifecycle": map[string]any{
			"SessionStart":  flatHandler(),
			"PreInvocation": flatHandler(),
			"PreToolUse":    groupedHandler(),
			"PostToolUse":   groupedHandler(),
			"Stop":          flatHandler(),
		},
	}
}

// AntigravityHookConfiguration returns the read-only hooks.json structure for Antigravity CLI
// using the stable symlinked roami executable path.
func AntigravityHookConfiguration(executable string) (map[string]any, error) {
	executable = stableHookExecutable(executable)
	if strings.TrimSpace(executable) == "" {
		return nil, fmt.Errorf("INVALID_ANTIGRAVITY_LIFECYCLE_PATH")
	}
	command := shellQuote(executable) + " agent execution event --executor antigravity --file -"
	return antigravityHooksConfig(command), nil
}

// AntigravityHookExecutable resolves the stable roami executable path for Antigravity hooks.
func AntigravityHookExecutable(executable string) string {
	return stableHookExecutable(executable)
}

// ReadAntigravityLaunchMetadata loads the prepared launch metadata stored in a hook bundle.
func ReadAntigravityLaunchMetadata(hookDir string) (AntigravityLaunchMetadata, bool) {
	if !filepath.IsAbs(hookDir) || filepath.Base(filepath.Dir(hookDir)) != antigravityHookDirSegment {
		return AntigravityLaunchMetadata{}, false
	}
	path := filepath.Join(hookDir, "launch.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 16_384 {
		return AntigravityLaunchMetadata{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return AntigravityLaunchMetadata{}, false
	}
	var meta AntigravityLaunchMetadata
	if json.Unmarshal(raw, &meta) != nil || !filepath.IsAbs(meta.Executable) || !filepath.IsAbs(meta.LockDir) {
		return AntigravityLaunchMetadata{}, false
	}
	return meta, true
}

// PrepareAntigravity installs a scoped hooks.json bundle under DataDir and returns
// per-invocation CLI flags without mutating the workspace or user global hooks.
func PrepareAntigravity(ctx context.Context, options SessionOptions) ([]string, error) {
	for _, path := range []string{options.Executable, options.Directory, options.DataDir} {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("INVALID_ANTIGRAVITY_LIFECYCLE_PATH")
		}
	}
	for _, path := range []string{options.HomeDir, options.DatabaseDir, options.BackupDir} {
		if path != "" && !filepath.IsAbs(path) {
			return nil, fmt.Errorf("INVALID_ANTIGRAVITY_LIFECYCLE_PATH")
		}
	}
	probeContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(probeContext, options.Binary, "--help")
	command.Dir = options.Directory
	output := &boundedOutput{limit: 256_000}
	// Go's flag.Usage writes agy --help to stderr; capture both streams.
	command.Stdout, command.Stderr, command.WaitDelay = output, output, time.Second
	if command.Run() != nil ||
		!bytes.Contains(output.data, []byte("--settings")) ||
		!bytes.Contains(output.data, []byte("--add-dir")) ||
		!bytes.Contains(output.data, []byte("--prompt-interactive")) {
		return nil, fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}

	options.Executable = stableHookExecutable(options.Executable)
	callbackArgs := append(callbackArguments(options, "antigravity", "event"), "--file", "-")
	databaseDir := options.DatabaseDir
	if databaseDir == "" {
		databaseDir = filepath.Join(options.DataDir, "database")
	}
	lockDir := filepath.Join(databaseDir, "meta.db.lifecycle-locks")

	hookDir, err := storeAntigravityHookBundle(options.DataDir, callbackArgs, AntigravityLaunchMetadata{
		Executable: options.Executable,
		LockDir:    lockDir,
	})
	if err != nil {
		return nil, err
	}

	settings := map[string]any{
		"trustedWorkspaces": []string{options.Directory, hookDir},
	}
	// Only override modelProvider when routing via GEMINI_API_KEY; preserve OAuth login state otherwise.
	if agent.AntigravityUseAPIKey() {
		settings["modelProvider"] = "gemini"
	}
	encodedSettings, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}
	return []string{"--settings", string(encodedSettings), "--add-dir", options.Directory, "--add-dir", hookDir}, nil
}

func storeAntigravityHookBundle(dataDir string, callbackArgs []string, meta AntigravityLaunchMetadata) (string, error) {
	callbackJSON, err := json.Marshal(callbackArgs)
	if err != nil {
		return "", fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return "", fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}
	bridgeScript := buildAntigravityHookBridge(string(callbackJSON))
	digestInput := append(append([]byte(nil), bridgeScript...), '\n')
	digestInput = append(digestInput, metaJSON...)
	digest := sha256.Sum256(digestInput)

	rootDir := filepath.Join(dataDir, "agents", antigravityHookDirSegment)
	hookDir := filepath.Join(rootDir, hex.EncodeToString(digest[:]))
	agentsDir := filepath.Join(hookDir, ".agents")
	if err := os.MkdirAll(agentsDir, 0700); err != nil {
		return "", fmt.Errorf("ANTIGRAVITY_LIFECYCLE_STORAGE_UNAVAILABLE")
	}
	for _, dir := range []string{hookDir, agentsDir} {
		info, statErr := os.Lstat(dir)
		if statErr != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", fmt.Errorf("ANTIGRAVITY_LIFECYCLE_STORAGE_CONFLICT")
		}
	}
	bridgePath := filepath.Join(hookDir, "roami_hook_bridge.py")
	if err := writePrivateHookFile(bridgePath, []byte(bridgeScript), 0700); err != nil {
		return "", err
	}
	hooksData, err := json.Marshal(antigravityHooksConfig("python3 " + shellQuote(bridgePath)))
	if err != nil {
		return "", fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}
	if err := writePrivateHookFile(filepath.Join(agentsDir, "hooks.json"), hooksData, 0600); err != nil {
		return "", err
	}
	if err := writePrivateHookFile(filepath.Join(hookDir, "launch.json"), metaJSON, 0600); err != nil {
		return "", err
	}
	return hookDir, nil
}

func writePrivateHookFile(path string, data []byte, perm os.FileMode) error {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm() != perm || info.Size() > 256_000 {
			return fmt.Errorf("ANTIGRAVITY_LIFECYCLE_STORAGE_CONFLICT")
		}
		existing, readErr := os.ReadFile(path)
		if readErr != nil || !bytes.Equal(existing, data) {
			return fmt.Errorf("ANTIGRAVITY_LIFECYCLE_STORAGE_CONFLICT")
		}
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agy-hook-")
	if err != nil {
		return fmt.Errorf("ANTIGRAVITY_LIFECYCLE_STORAGE_UNAVAILABLE")
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(perm)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closed := tmp.Close()
	if err == nil {
		err = closed
	}
	if err != nil || os.Rename(tmp.Name(), path) != nil {
		return fmt.Errorf("ANTIGRAVITY_LIFECYCLE_STORAGE_UNAVAILABLE")
	}
	return nil
}

// buildAntigravityHookBridge translates Antigravity's protojson camelCase hook payloads
// into Roami SessionEvent JSON and returns strict protojson responses to agy.
func buildAntigravityHookBridge(callbackArgsJSON string) string {
	return `#!/usr/bin/env python3
import hashlib
import json
import os
import subprocess
import sys

CALLBACK_ARGS = ` + callbackArgsJSON + `


def read_transcript_turn(transcript_path):
    turn_id = ""
    last_assistant = ""
    if not transcript_path or not os.path.isfile(transcript_path):
        return turn_id, last_assistant
    try:
        with open(transcript_path, "r", encoding="utf-8", errors="replace") as fh:
            for raw in fh:
                raw = raw.strip()
                if not raw:
                    continue
                try:
                    step = json.loads(raw)
                except Exception:
                    continue
                step_type = step.get("type")
                status = step.get("status")
                if step_type == "USER_INPUT" and status == "DONE":
                    idx = step.get("step_index")
                    if isinstance(idx, int) and idx >= 0:
                        turn_id = f"step-{idx}"
                    last_assistant = ""
                elif step_type == "PLANNER_RESPONSE" and status == "DONE":
                    tool_calls = step.get("tool_calls")
                    content = step.get("content")
                    if isinstance(tool_calls, list) and len(tool_calls) > 0:
                        last_assistant = ""
                    elif isinstance(content, str) and content.strip():
                        last_assistant = content
    except OSError:
        pass
    return turn_id, last_assistant


def main():
    raw = sys.stdin.read()
    try:
        payload = json.loads(raw) if raw.strip() else {}
    except Exception:
        print("{}")
        return 0
    if not isinstance(payload, dict):
        print("{}")
        return 0

    hook = str(payload.get("hookEventName") or "")
    conv_id = str(payload.get("conversationId") or "")
    root_id = str(payload.get("rootConversationId") or "")
    prompt = str(payload.get("lastUserInput") or "")
    transcript_path = str(payload.get("transcriptPath") or "")

    if hook == "PreInvocation":
        inv = payload.get("invocationNum", 0)
        if isinstance(inv, int) and inv > 0:
            print("{}")
            return 0

    turn_id, last_assistant = read_transcript_turn(transcript_path)
    if hook == "PreInvocation":
        steps = payload.get("initialNumSteps", 0)
        if isinstance(steps, int) and steps > 0:
            turn_id = f"step-{steps - 1}"
    if not turn_id and prompt:
        turn_id = "prompt-" + hashlib.sha256(prompt.encode("utf-8")).hexdigest()[:16]

    event = {
        "hook_event_name": hook,
        "session_id": conv_id,
    }
    if root_id and conv_id and root_id != conv_id:
        event["agent_id"] = conv_id
    if turn_id:
        event["turn_id"] = turn_id

    if hook == "PreInvocation":
        # Emit UserPromptSubmit directly so ReadSessionEvent applies the 8 MiB prompt limit.
        event["hook_event_name"] = "UserPromptSubmit"
        event["prompt"] = prompt
    elif hook in ("PreToolUse", "PostToolUse"):
        tool_call = payload.get("toolCall")
        tool_id = ""
        if isinstance(tool_call, dict):
            tool_id = str(tool_call.get("id") or "")
        if not tool_id:
            step_idx = payload.get("stepIdx")
            if isinstance(step_idx, int):
                tool_id = f"step-{step_idx}"
        event["tool_use_id"] = tool_id
    elif hook == "Stop":
        reason = str(payload.get("terminationReason") or "")
        if reason:
            event["source"] = reason
        if prompt:
            event["input-messages"] = [prompt]
        if last_assistant:
            event["last-assistant-message"] = last_assistant[:32000]
        if payload.get("fullyIdle") is False:
            event["background_tasks"] = [{}]

    try:
        proc = subprocess.run(
            CALLBACK_ARGS,
            input=json.dumps(event),
            text=True,
            capture_output=True,
            timeout=4,
            check=False,
        )
    except Exception:
        print("{}")
        return 0

    if hook == "PreToolUse" and proc.stdout:
        try:
            reply = json.loads(proc.stdout)
            specific = reply.get("hookSpecificOutput") if isinstance(reply, dict) else None
            if isinstance(specific, dict) and specific.get("permissionDecision") == "deny":
                reason = str(specific.get("permissionDecisionReason") or "Cancelled by Roami")
                print(json.dumps({"decision": "deny", "reason": reason}))
                return 0
        except Exception:
            pass

    print("{}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
`
}
