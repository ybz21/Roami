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

func piFixtureBinary(t *testing.T, helpText string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pi")
	script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then\n  printf '%s\\n' " + shellQuote(helpText) + "\n  exit 0\nfi\nexit 0\n"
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

	binary := piFixtureBinary(t, "Usage: pi [options]\n  --extension, -e <path>\n  --session-dir <dir>\n")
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
	for _, needle := range []string{`"--executor"`, `"pi"`, `"--file"`, `"-"`, `"session_start"`, `"before_agent_start"`, `"tool_call"`, `"tool_execution_end"`, `"agent_settled"`, `"session_shutdown"`} {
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

func TestPreparePiRejectsInvalidPathsMissingFlagsAndCancelledContext(t *testing.T) {
	root := t.TempDir()
	valid := SessionOptions{
		Binary:     piFixtureBinary(t, "--extension --session-dir"),
		Executable: filepath.Join(root, "roami"),
		Directory:  root,
		DataDir:    filepath.Join(root, "data"),
	}

	relative := valid
	relative.DataDir = "relative-data"
	if _, err := PreparePi(context.Background(), relative); err == nil || err.Error() != "INVALID_PI_LIFECYCLE_PATH" {
		t.Fatalf("relative DataDir err=%v", err)
	}

	missingFlag := valid
	missingFlag.Binary = piFixtureBinary(t, "--session-dir only")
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
