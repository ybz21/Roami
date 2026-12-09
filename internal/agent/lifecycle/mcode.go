package agentlifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/mcode"
	"github.com/ybz21/Roami/internal/fsguard"
)

type mcodePreparer struct{}

func init() { mustRegisterInteractivePreparer(mcodePreparer{}) }

func (mcodePreparer) Kind() string { return "mcode" }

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

func MCodeProfile(dataDir string) string { return filepath.Join(dataDir, "agents", "mcode") }

func (c mcodeConfig) Env(string) (map[string]string, error) {
	raw, err := mcode.ReadPrivateFile(c.home, "hooks.json", 256<<10)
	if err != nil || len(raw) == 0 || string(raw) != string(c.body) {
		return nil, fmt.Errorf("MCODE_LIFECYCLE_CONFIG_MISSING")
	}
	return map[string]string{mcode.DataDirEnv: c.home, "MINIMAX_PROFILE": ""}, nil
}

// Version 0.8.7 was verified with scoped hooks and canonical v2 message records.
var mcodeVersion = regexp.MustCompile(`^0\.([0-9]{1,3})\.([0-9]{1,3})$`)

func supportsMCode(ctx context.Context, bin, dir string) bool {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	probe := func(arg string, limit int) string {
		cmd := exec.CommandContext(ctx, bin, arg)
		cmd.Dir, cmd.WaitDelay = dir, time.Second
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
	minor, _ := strconv.Atoi(version[1])
	patch, _ := strconv.Atoi(version[2])
	if minor < 8 || minor == 8 && patch < 7 {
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
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, nil, err
	}
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() || !fsguard.OwnedByCurrentUser(info) || info.Mode().Perm()&0077 != 0 {
		return nil, nil, fmt.Errorf("INVALID_MCODE_LIFECYCLE_PATH")
	}
	if resolved, err := filepath.EvalSymlinks(home); err != nil || resolved != home {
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
	hooks := map[string]any{}
	for _, event := range []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
		hooks[event] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": 5}}}}
	}
	body, err := json.Marshal(map[string]any{"enabled": true, "hooks": hooks})
	if err != nil {
		return nil, nil, err
	}
	file, err := os.CreateTemp(home, ".hooks-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(body)
	if err := file.Close(); err != nil {
		return nil, nil, err
	}
	if writeErr != nil {
		return nil, nil, writeErr
	}
	if err := os.Rename(file.Name(), filepath.Join(home, "hooks.json")); err != nil {
		return nil, nil, err
	}
	return []string{"--tui-mode", "fullscreen"}, mcodeConfig{home, body}, nil
}
