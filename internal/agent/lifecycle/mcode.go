package agentlifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/mcode"
)

type mcodePreparer struct{}

func init() { mustRegisterInteractivePreparer(mcodePreparer{}) }

func (mcodePreparer) Kind() string               { return "mcode" }
func (mcodePreparer) RequiresScopedLaunch() bool { return true }

func (mcodePreparer) PrepareInteractive(ctx context.Context, opt SessionOptions) ([]string, error) {
	args, _, err := mcodePreparer{}.PrepareInteractiveConfig(ctx, opt)
	return args, err
}

func (mcodePreparer) ResumeArgs(id string) ([]string, bool) {
	if !mcode.ValidConversationID(id) {
		return nil, true
	}
	return []string{"--session", id}, true
}

type mcodeConfig struct {
	home string
	body []byte
}

// MCodeProfile resolves MiniMax Code's global data directory ($MINIMAX_DATA_DIR or ~/.minimax).
func MCodeProfile(_ string) string {
	if raw := os.Getenv(mcode.DataDirEnv); raw != "" {
		if !filepath.IsAbs(raw) {
			return ""
		}
		return filepath.Clean(raw)
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		return filepath.Join(filepath.Clean(home), ".minimax")
	}
	return ""
}

func (c mcodeConfig) Env(string) (map[string]string, error) {
	raw, err := mcode.ReadPrivateFile(c.home, "hooks.json", 256<<10)
	if err != nil || len(raw) == 0 || string(raw) != string(c.body) {
		return nil, fmt.Errorf("MCODE_LIFECYCLE_CONFIG_MISSING")
	}
	return map[string]string{mcode.DataDirEnv: c.home, "MINIMAX_PROFILE": ""}, nil
}

// Version 0.8.7 was verified with scoped hooks and canonical v2 message records.
var mcodeVersion = regexp.MustCompile(`^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$`)

func supportsMCode(ctx context.Context, bin, dir string) bool {
	probeHome, err := os.MkdirTemp("", "roami-mcode-probe-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(probeHome)
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	probe := func(arg string, limit int) string {
		cmd := exec.CommandContext(ctx, bin, arg)
		cmd.Dir, cmd.WaitDelay = dir, time.Second
		// Isolate probe HOME and data dir so --version/--help can never mutate user profiles.
		cmd.Env = append(os.Environ(), "HOME="+probeHome, mcode.DataDirEnv+"="+filepath.Join(probeHome, "data"), "MINIMAX_PROFILE=")
		out := &boundedOutput{limit: limit}
		cmd.Stdout = out
		if cmd.Run() != nil {
			return ""
		}
		return strings.TrimSpace(string(out.data))
	}
	version := mcodeVersion.FindStringSubmatch(probe("--version", 128))
	if version == nil {
		return false
	}
	major, _ := strconv.Atoi(version[1])
	minor, _ := strconv.Atoi(version[2])
	patch, _ := strconv.Atoi(version[3])
	if major == 0 && (minor < 8 || minor == 8 && patch < 7) {
		return false
	}
	help := probe("--help", 32<<10)
	return strings.Contains(help, "--session [id]") && strings.Contains(help, "--tui-mode <mode>")
}

func (mcodePreparer) PrepareInteractiveConfig(ctx context.Context, opt SessionOptions) ([]string, InteractiveEnvBuilder, error) {
	for _, path := range []string{opt.Executable, opt.DataDir, opt.Directory, opt.HomeDir, opt.DatabaseDir, opt.BackupDir} {
		if path == "" || filepath.IsAbs(path) && !strings.ContainsAny(path, "\r\n\x00$") {
			continue
		}
		return nil, nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH")
	}
	if opt.DataDir == "" || opt.Directory == "" || opt.Executable == "" || !supportsMCode(ctx, opt.Binary, opt.Directory) {
		return nil, nil, fmt.Errorf("MCODE_LIFECYCLE_UNAVAILABLE")
	}
	home := MCodeProfile(opt.DataDir)
	if home == "" || strings.ContainsAny(home, "\r\n\x00$") {
		return nil, nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH")
	}
	opt.Executable = stableHookExecutable(opt.Executable)
	if strings.ContainsAny(opt.Executable, "\r\n\x00$") {
		return nil, nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH")
	}
	argv := append(callbackArguments(opt, "mcode", "event"), "--file", "-")
	command := mcode.DataDirEnv + "=" + shellQuote(home) + " exec"
	for _, arg := range argv {
		command += " " + shellQuote(arg)
	}
	body, err := mergeMCodeHooks(home, command)
	if err != nil {
		return nil, nil, err
	}
	if err := mcode.WriteProfileHooks(home, body); err != nil {
		return nil, nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH: %w", err)
	}
	return []string{"--tui-mode", "fullscreen"}, mcodeConfig{home, body}, nil
}

func mergeMCodeHooks(home, command string) ([]byte, error) {
	const maxHooksSize = 256 << 10
	doc := map[string]any{}
	if f, err := mcode.OpenProfileHooks(home); err == nil {
		raw, readErr := io.ReadAll(io.LimitReader(f, maxHooksSize+1))
		_ = f.Close()
		if readErr != nil || len(raw) > maxHooksSize {
			return nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH")
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
				return nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH")
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH: %w", err)
	}
	hooks, ok := doc["hooks"].(map[string]any)
	if !ok {
		if _, exists := doc["hooks"]; exists {
			return nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH")
		}
		hooks = map[string]any{}
	}
	roamiGroup := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": 5}}}
	for _, event := range []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
		var kept []any
		if existing, ok := hooks[event].([]any); ok {
			for _, item := range existing {
				if !isRoamiMCodeHookGroup(item) {
					kept = append(kept, item)
				}
			}
		}
		hooks[event] = append(kept, roamiGroup)
	}
	doc["enabled"] = true
	doc["hooks"] = hooks
	body, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if len(body) > maxHooksSize {
		return nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH")
	}
	return body, nil
}

func isRoamiMCodeHookGroup(item any) bool {
	group, ok := item.(map[string]any)
	if !ok {
		return false
	}
	entries, ok := group["hooks"].([]any)
	if !ok || len(entries) == 0 {
		return false
	}
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			return false
		}
		cmd, _ := entry["command"].(string)
		if !strings.Contains(cmd, "'agent' 'execution' 'event' '--executor' 'mcode'") &&
			!strings.Contains(cmd, "agent execution event --executor mcode") {
			return false
		}
	}
	return true
}
