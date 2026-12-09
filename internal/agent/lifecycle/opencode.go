package agentlifecycle

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

//go:embed opencode_plugin.js
var openCodeLifecyclePluginJS []byte

func init() {
	mustRegisterInteractivePreparer(opencodeInteractivePreparer{})
}

type opencodeInteractivePreparer struct{}

func (opencodeInteractivePreparer) Kind() string { return "opencode" }

func (opencodeInteractivePreparer) PrepareInteractive(ctx context.Context, options SessionOptions) ([]string, error) {
	return PrepareOpenCode(ctx, options)
}

func (opencodeInteractivePreparer) ResumeArgs(conversation string) ([]string, bool) {
	return []string{"--session", conversation}, true
}

// OpenCodePreparedConfig carries scoped OpenCode v2 plugin settings without mutating user config.
type OpenCodePreparedConfig struct {
	PluginDir string
	Callback  []string
	Args      []string
}

// ConfigContent encodes OPENCODE_CONFIG_CONTENT JSON for a single private --standalone invocation.
func (c OpenCodePreparedConfig) ConfigContent(model string) (string, error) {
	if c.PluginDir == "" || len(c.Callback) == 0 {
		return "", fmt.Errorf("OPENCODE_LIFECYCLE_UNAVAILABLE")
	}
	payload := map[string]any{
		"plugins": []any{
			map[string]any{
				"package": c.PluginDir,
				"options": map[string]any{
					"callback": c.Callback,
				},
			},
		},
	}
	if model != "" {
		payload["model"] = model
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("OPENCODE_LIFECYCLE_UNAVAILABLE")
	}
	return string(encoded), nil
}

// OpenCodeHookConfiguration returns printable OpenCode v2 plugin configuration using the stable binary symlink.
func OpenCodeHookConfiguration(executable string) (map[string]any, error) {
	executable = stableHookExecutable(executable)
	callback := []string{executable, "agent", "execution", "event", "--executor", "opencode", "--file", "-"}
	return map[string]any{
		"plugins": []any{
			map[string]any{
				"package": "roami-opencode-lifecycle",
				"options": map[string]any{
					"callback": callback,
				},
			},
		},
	}, nil
}

// PrepareOpenCode validates OpenCode v2 standalone support and installs the scoped plugin directory.
func PrepareOpenCode(ctx context.Context, options SessionOptions) ([]string, error) {
	prepared, err := PrepareOpenCodeConfig(ctx, options)
	if err != nil {
		return nil, err
	}
	return prepared.Args, nil
}

// PrepareOpenCodeConfig validates OpenCode v2 flags, writes the embedded plugin, and builds callback options.
func PrepareOpenCodeConfig(ctx context.Context, options SessionOptions) (OpenCodePreparedConfig, error) {
	var empty OpenCodePreparedConfig
	for _, path := range []string{options.Executable, options.Directory, options.DataDir} {
		if !filepath.IsAbs(path) {
			return empty, fmt.Errorf("INVALID_OPENCODE_LIFECYCLE_PATH")
		}
	}
	for _, path := range []string{options.HomeDir, options.DatabaseDir, options.BackupDir} {
		if path != "" && !filepath.IsAbs(path) {
			return empty, fmt.Errorf("INVALID_OPENCODE_LIFECYCLE_PATH")
		}
	}
	probeContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !openCodeSupportsScopedLaunch(probeContext, options.Binary, options.Directory) {
		return empty, fmt.Errorf("OPENCODE_LIFECYCLE_UNAVAILABLE")
	}
	pluginDir, err := ensureOpenCodePluginDir(options.DataDir)
	if err != nil {
		return empty, fmt.Errorf("OPENCODE_LIFECYCLE_UNAVAILABLE")
	}
	return buildOpenCodePreparedConfig(options, pluginDir), nil
}

// OpenCodePreparedConfigFor builds the scoped OPENCODE_CONFIG_CONTENT payload for an already-prepared DataDir.
func OpenCodePreparedConfigFor(options SessionOptions) (OpenCodePreparedConfig, error) {
	var empty OpenCodePreparedConfig
	for _, path := range []string{options.Executable, options.Directory, options.DataDir} {
		if !filepath.IsAbs(path) {
			return empty, fmt.Errorf("INVALID_OPENCODE_LIFECYCLE_PATH")
		}
	}
	for _, path := range []string{options.HomeDir, options.DatabaseDir, options.BackupDir} {
		if path != "" && !filepath.IsAbs(path) {
			return empty, fmt.Errorf("INVALID_OPENCODE_LIFECYCLE_PATH")
		}
	}
	pluginDir := filepath.Join(options.DataDir, "agents", "opencode-lifecycle-plugin")
	if info, err := os.Stat(filepath.Join(pluginDir, "index.js")); err != nil || !info.Mode().IsRegular() {
		return empty, fmt.Errorf("OPENCODE_LIFECYCLE_UNAVAILABLE")
	}
	return buildOpenCodePreparedConfig(options, pluginDir), nil
}

func buildOpenCodePreparedConfig(options SessionOptions, pluginDir string) OpenCodePreparedConfig {
	options.Executable = stableHookExecutable(options.Executable)
	callback := append(callbackArguments(options, "opencode", "event"), "--file", "-")
	return OpenCodePreparedConfig{
		PluginDir: pluginDir,
		Callback:  callback,
		// Leading empty string satisfies opencode's trailing --prompt in spawn.AgentConfig.ResumeInteractive.
		Args: []string{"", "--standalone"},
	}
}

func openCodeSupportsScopedLaunch(ctx context.Context, binary, directory string) bool {
	if binary == "" {
		return false
	}
	probeRoot, err := os.MkdirTemp("", "roami-opencode-probe-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(probeRoot)
	for _, sub := range []string{"config", "data", "cache", "state"} {
		if err := os.MkdirAll(filepath.Join(probeRoot, sub), 0o700); err != nil {
			return false
		}
	}
	cmd := exec.CommandContext(ctx, binary, "--help")
	cmd.Dir = directory
	// OpenCode v2 creates XDG directories on --help; isolate probe paths so read-only user homes do not fail.
	cmd.Env = append(
		os.Environ(),
		"XDG_CONFIG_HOME="+filepath.Join(probeRoot, "config"),
		"XDG_DATA_HOME="+filepath.Join(probeRoot, "data"),
		"XDG_CACHE_HOME="+filepath.Join(probeRoot, "cache"),
		"XDG_STATE_HOME="+filepath.Join(probeRoot, "state"),
	)
	output := &boundedOutput{limit: 256_000}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = output, io.Discard, time.Second
	if cmd.Run() != nil {
		return false
	}
	return bytes.Contains(output.data, []byte("--standalone")) &&
		bytes.Contains(output.data, []byte("--session")) &&
		bytes.Contains(output.data, []byte("--prompt"))
}

func ensureOpenCodePluginDir(dataDir string) (string, error) {
	pluginDir := filepath.Join(dataDir, "agents", "opencode-lifecycle-plugin")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		return "", err
	}
	entry := filepath.Join(pluginDir, "index.js")
	if existing, err := os.ReadFile(entry); err == nil && bytes.Equal(existing, openCodeLifecyclePluginJS) {
		return pluginDir, nil
	}
	tmp, err := os.CreateTemp(pluginDir, "index-*.js")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(openCodeLifecyclePluginJS); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, entry); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return pluginDir, nil
}
