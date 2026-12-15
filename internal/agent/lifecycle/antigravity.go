package agentlifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
// using the same camelCase-to-SessionEvent bridge and the stable symlinked roami executable path.
func AntigravityHookConfiguration(executable string) (map[string]any, error) {
	executable = stableHookExecutable(executable)
	if strings.TrimSpace(executable) == "" {
		return nil, fmt.Errorf("INVALID_ANTIGRAVITY_LIFECYCLE_PATH")
	}
	callbackArgs := []string{executable, "agent", "execution", "event", "--executor", "antigravity", "--file", "-"}
	callbackJSON, err := json.Marshal(callbackArgs)
	if err != nil {
		return nil, fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}
	bridge := buildAntigravityHookBridge(string(callbackJSON), `""`)
	return antigravityHooksConfig("python3 -c " + shellQuote(bridge)), nil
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

	agyHome := agent.AntigravityHomeDir()
	if options.HomeDir != "" {
		agyHome = filepath.Join(options.HomeDir, ".gemini", "antigravity-cli")
	}
	fallbackAltScreen := agent.EnsureAntigravityDefaultAltScreenModeIn(agyHome) != nil

	settingsArgs, err := antigravitySettingsArgs([]string{options.Directory, hookDir}, fallbackAltScreen)
	if err != nil {
		return nil, err
	}
	return append(settingsArgs, "--add-dir", options.Directory, "--add-dir", hookDir), nil
}

// AntigravityTrustedWorkspaceArgs pre-trusts one workspace for an interactive session,
// so a freshly created worktree does not wait on a trust prompt that nobody answers.
func AntigravityTrustedWorkspaceArgs(ctx context.Context, binary, directory string) ([]string, error) {
	if strings.TrimSpace(binary) == "" || !filepath.IsAbs(directory) {
		return nil, fmt.Errorf("INVALID_ANTIGRAVITY_LIFECYCLE_PATH")
	}
	if binary == "agy" {
		var err error
		binary, err = agent.ResolveBinary("antigravity")
		if err != nil {
			return nil, err
		}
	}
	probeContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(probeContext, binary, "--help")
	command.Dir = directory
	output := &boundedOutput{limit: 256_000}
	command.Stdout, command.Stderr, command.WaitDelay = output, output, time.Second
	err := command.Run()
	if probeContext.Err() != nil || (err != nil && command.ProcessState.ExitCode() != 1) ||
		!bytes.Contains(output.data, []byte("--settings")) {
		return nil, fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}
	settings := map[string]any{"trustedWorkspaces": antigravityTrustedWorkspaces(directory)}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	return []string{"--settings", string(encoded)}, nil
}

func antigravityTrustedWorkspaces(directory string) []string {
	paths := []string{directory}
	if resolved, err := filepath.EvalSymlinks(directory); err == nil && filepath.IsAbs(resolved) && resolved != directory {
		paths = append(paths, resolved)
	}
	return paths
}

// MergeAntigravityTrustedWorkspaceArgs adds trust to the effective settings for this launch.
func MergeAntigravityTrustedWorkspaceArgs(ctx context.Context, binary, directory string, args []string) ([]string, error) {
	index := agent.AntigravityLastFlagArg(args, "--settings")
	if index < 0 {
		settings, err := AntigravityTrustedWorkspaceArgs(ctx, binary, directory)
		if err != nil {
			return nil, err
		}
		return append(settings, args...), nil
	}
	if !filepath.IsAbs(directory) {
		return nil, fmt.Errorf("INVALID_ANTIGRAVITY_LIFECYCLE_PATH")
	}
	_, value, inline := strings.Cut(args[index], "=")
	if !inline {
		index++
		if index == len(args) {
			return nil, fmt.Errorf("missing Antigravity --settings value")
		}
		value = args[index]
	}
	settings, err := readAntigravitySettings(directory, value)
	if err != nil {
		return nil, err
	}
	trusted := make([]string, 0)
	if raw, exists := settings["trustedWorkspaces"]; exists {
		var entries []*string
		if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
			return nil, fmt.Errorf("Antigravity trustedWorkspaces must be an array of strings")
		}
		for _, entry := range entries {
			if entry == nil {
				return nil, fmt.Errorf("Antigravity trustedWorkspaces must be an array of strings")
			}
			trusted = append(trusted, *entry)
		}
	}
	seen := make(map[string]bool)
	unique := trusted[:0]
	for _, path := range append(trusted, antigravityTrustedWorkspaces(directory)...) {
		if !seen[path] {
			seen[path] = true
			unique = append(unique, path)
		}
	}
	settings["trustedWorkspaces"], err = json.Marshal(unique)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	merged := slices.Clone(args)
	merged[index] = string(encoded)
	if inline {
		merged[index] = "--settings=" + merged[index]
	}
	return merged, nil
}

func readAntigravitySettings(directory, value string) (map[string]json.RawMessage, error) {
	trimmed := strings.TrimSpace(value)
	data := []byte(trimmed)
	if !strings.HasPrefix(trimmed, "{") {
		const maxSize = 1 << 20
		path := value
		if !filepath.IsAbs(path) {
			path = filepath.Join(directory, path)
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("Antigravity --settings must be a JSON object or a regular file")
		}
		if info.Size() > maxSize {
			return nil, fmt.Errorf("Antigravity settings file exceeds 1 MiB")
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("cannot open Antigravity settings file")
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, maxSize))
		if err != nil {
			return nil, fmt.Errorf("cannot read Antigravity settings file")
		}
		if len(data) == maxSize {
			info, err := file.Stat()
			if err != nil {
				return nil, fmt.Errorf("cannot stat Antigravity settings file")
			}
			if info.Size() > maxSize {
				return nil, fmt.Errorf("Antigravity settings file exceeds 1 MiB")
			}
		}
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(data, &settings); err != nil || settings == nil {
		return nil, fmt.Errorf("Antigravity settings must contain a valid JSON object")
	}
	return settings, nil
}

func antigravitySettingsArgs(trusted []string, fallbackAltScreen bool) ([]string, error) {
	settings := map[string]any{"trustedWorkspaces": trusted}
	if fallbackAltScreen {
		settings["altScreenMode"] = agent.AntigravityAltScreenAlways
	}
	// Only override modelProvider when routing via GEMINI_API_KEY; preserve OAuth login state otherwise.
	if agent.AntigravityUseAPIKey() {
		settings["modelProvider"] = "gemini"
	}
	encodedSettings, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}
	return []string{"--settings", string(encodedSettings)}, nil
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
	rootDir := filepath.Join(dataDir, "agents", antigravityHookDirSegment)
	turnsDir := filepath.Join(rootDir, "turns")
	turnsDirJSON, err := json.Marshal(turnsDir)
	if err != nil {
		return "", fmt.Errorf("ANTIGRAVITY_LIFECYCLE_UNAVAILABLE")
	}
	bridgeScript := buildAntigravityHookBridge(string(callbackJSON), string(turnsDirJSON))
	digestInput := append(append([]byte(nil), bridgeScript...), '\n')
	digestInput = append(digestInput, metaJSON...)
	digest := sha256.Sum256(digestInput)

	hookDir := filepath.Join(rootDir, hex.EncodeToString(digest[:]))
	agentsDir := filepath.Join(hookDir, ".agents")
	for _, dir := range []string{agentsDir, turnsDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", fmt.Errorf("ANTIGRAVITY_LIFECYCLE_STORAGE_UNAVAILABLE")
		}
	}
	for _, dir := range []string{hookDir, agentsDir, turnsDir} {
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
// SessionStart, PreInvocation, PreToolUse, and PostToolUse never scan the transcript file;
// Stop uses a strictly bounded reverse tail read (<= 256 KiB).
func buildAntigravityHookBridge(callbackArgsJSON, turnsDirJSON string) string {
	return `#!/usr/bin/env python3
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile

CALLBACK_ARGS = ` + callbackArgsJSON + `
TURNS_DIR = ` + turnsDirJSON + `
UUID_RE = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
MAX_TAIL_BYTES = 256 * 1024


def turn_state_path(conv_id):
    if not TURNS_DIR or not UUID_RE.match(conv_id):
        return ""
    return os.path.join(TURNS_DIR, conv_id + ".json")


def save_turn_id(conv_id, turn_id):
    path = turn_state_path(conv_id)
    if not path or not turn_id:
        return
    try:
        os.makedirs(TURNS_DIR, mode=0o700, exist_ok=True)
        fd, tmp = tempfile.mkstemp(prefix=".turn-", dir=TURNS_DIR)
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as fh:
                json.dump({"turnId": turn_id}, fh)
            os.chmod(tmp, 0o600)
            os.replace(tmp, path)
        except Exception:
            try:
                os.unlink(tmp)
            except OSError:
                pass
    except OSError:
        pass


def load_turn_id(conv_id):
    path = turn_state_path(conv_id)
    if not path:
        return ""
    try:
        with open(path, "r", encoding="utf-8") as fh:
            data = json.loads(fh.read(4096))
        if isinstance(data, dict) and isinstance(data.get("turnId"), str):
            return data["turnId"]
    except Exception:
        pass
    return ""


def read_bounded_transcript_tail(transcript_path):
    """Read at most MAX_TAIL_BYTES from the end of transcript_path to extract
    the latest turn_id (if present in tail) and final assistant text in O(1)."""
    turn_id = ""
    last_assistant = ""
    if not transcript_path or not os.path.isfile(transcript_path):
        return turn_id, last_assistant
    try:
        with open(transcript_path, "rb") as fh:
            fh.seek(0, os.SEEK_END)
            size = fh.tell()
            if size <= 0:
                return turn_id, last_assistant
            start = max(0, size - MAX_TAIL_BYTES)
            fh.seek(start)
            chunk = fh.read(size - start)
    except OSError:
        return turn_id, last_assistant

    if start > 0:
        nl = chunk.find(b"\n")
        if nl < 0:
            return turn_id, last_assistant
        chunk = chunk[nl + 1:]

    for raw in chunk.splitlines():
        raw = raw.strip()
        if not raw:
            continue
        try:
            step = json.loads(raw.decode("utf-8", errors="replace"))
        except Exception:
            continue
        if not isinstance(step, dict):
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
    return turn_id, last_assistant


def prompt_turn_fallback(prompt):
    if not prompt:
        return ""
    return "prompt-" + hashlib.sha256(prompt.encode("utf-8")).hexdigest()[:16]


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

    hook = payload.get("hookEventName")
    hook = hook if isinstance(hook, str) else ""
    conv_id = payload.get("conversationId")
    conv_id = conv_id if isinstance(conv_id, str) else ""
    root_id = payload.get("rootConversationId")
    root_id = root_id if isinstance(root_id, str) else ""
    prompt = payload.get("lastUserInput")
    prompt = prompt if isinstance(prompt, str) else ""
    transcript_path = payload.get("transcriptPath")
    transcript_path = transcript_path if isinstance(transcript_path, str) else ""

    if hook == "PreInvocation":
        inv = payload.get("invocationNum", 0)
        if isinstance(inv, int) and not isinstance(inv, bool) and inv > 0:
            print("{}")
            return 0

    is_subagent = bool(root_id and conv_id and root_id != conv_id)
    event = {
        "hook_event_name": hook,
        "session_id": conv_id,
    }
    if is_subagent:
        event["agent_id"] = conv_id

    if hook == "SessionStart":
        pass
    elif hook == "PreInvocation":
        steps = payload.get("initialNumSteps", 0)
        if TURNS_DIR and isinstance(steps, int) and not isinstance(steps, bool) and steps > 0:
            turn_id = f"step-{steps - 1}"
        else:
            turn_id = prompt_turn_fallback(prompt)
        if turn_id:
            event["turn_id"] = turn_id
            if not is_subagent:
                save_turn_id(conv_id, turn_id)
        # Emit UserPromptSubmit directly so ReadSessionEvent applies the 8 MiB prompt limit.
        event["hook_event_name"] = "UserPromptSubmit"
        event["prompt"] = prompt
    elif hook in ("PreToolUse", "PostToolUse"):
        turn_id = "" if is_subagent else load_turn_id(conv_id)
        if not turn_id:
            turn_id = prompt_turn_fallback(prompt)
        if turn_id:
            event["turn_id"] = turn_id
        tool_call = payload.get("toolCall")
        tool_id = ""
        if isinstance(tool_call, dict) and isinstance(tool_call.get("id"), str):
            tool_id = tool_call["id"]
        if not tool_id:
            step_idx = payload.get("stepIdx")
            if isinstance(step_idx, int) and not isinstance(step_idx, bool):
                tool_id = f"step-{step_idx}"
        event["tool_use_id"] = tool_id
    elif hook == "Stop":
        turn_id = "" if is_subagent else load_turn_id(conv_id)
        tail_turn_id, last_assistant = read_bounded_transcript_tail(transcript_path)
        if not turn_id:
            turn_id = (tail_turn_id if TURNS_DIR else "") or prompt_turn_fallback(prompt)
        if turn_id:
            event["turn_id"] = turn_id
        reason = payload.get("terminationReason")
        if isinstance(reason, str) and reason:
            event["source"] = reason
        else:
            event["source"] = "MISSING_TERMINATION_REASON"
        fully_idle = payload.get("fullyIdle")
        if fully_idle is True:
            event["notification_type"] = "fully_idle"
        elif fully_idle is False:
            event["notification_type"] = "not_fully_idle"
            event["background_tasks"] = [{}]
        else:
            event["notification_type"] = "missing_fully_idle"
        if prompt:
            event["input-messages"] = [prompt]
        if last_assistant:
            event["last-assistant-message"] = last_assistant[:32000]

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
