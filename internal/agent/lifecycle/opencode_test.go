package agentlifecycle

import (
	"context"
	"encoding/json"
	"os"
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
	if !slices.Equal(prepared.Args, []string{"", "--standalone"}) {
		t.Fatalf("Args=%v", prepared.Args)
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

	// HookConfiguration must also preserve the stable symlink.
	hookCfg, err := OpenCodeHookConfiguration(releaseExe)
	if err != nil {
		t.Fatalf("OpenCodeHookConfiguration: %v", err)
	}
	hookJSON, _ := json.Marshal(hookCfg)
	if !strings.Contains(string(hookJSON), stableExe) || !strings.Contains(string(hookJSON), "--executor") {
		t.Fatalf("OpenCodeHookConfiguration=%s", hookJSON)
	}

	// PrepareInteractive dispatch through registry must return the same args.
	args, supported, err := PrepareInteractive(context.Background(), "opencode", SessionOptions{
		Binary:     fakeBin,
		Executable: releaseExe,
		Directory:  workdir,
		DataDir:    dataDir,
	})
	if err != nil || !supported || !slices.Equal(args, []string{"", "--standalone"}) {
		t.Fatalf("PrepareInteractive=%v supported=%v err=%v", args, supported, err)
	}
}

func TestPrepareOpenCodeRejectsInvalidPathsAndUnsupportedBinary(t *testing.T) {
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
}
