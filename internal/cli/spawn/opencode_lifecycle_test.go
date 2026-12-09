package spawn

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
	_ "modernc.org/sqlite"
)

func writeOpenCodeSpawnFixture(t *testing.T, home string) string {
	t.Helper()
	binDir := filepath.Join(home, ".opencode", "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(binDir, "opencode")
	script := `#!/usr/bin/env python3
import json, os, sys
if sys.argv[1:] == ["--help"]:
    print("FLAGS:\n  --standalone\n  --auto\n  --session string\n  --prompt string")
    sys.exit(0)
print(json.dumps({
    "argv": sys.argv[1:],
    "cwd": os.getcwd(),
    "config": json.loads(os.environ.get("OPENCODE_CONFIG_CONTENT", "{}")),
}))
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestOpenCodeGenericInteractiveAndResumePathsShareArgvAndConfigEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := writeOpenCodeSpawnFixture(t, home)
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	workdir := t.TempDir()
	rt := runtime.Runtime{HomeDir: root, DataDir: root}

	ac := DefaultAgentConfig(workdir)
	ac.Kind = "opencode"
	ac.Interactive = true
	ac.Permission = "auto"
	ac.Model = "provider/shared-model"

	prepared, err := ac.PrepareInteractive(rt)
	if err != nil || !prepared.HasLifecycleHooks() {
		t.Fatalf("PrepareInteractive: hasHooks=%v err=%v", prepared.HasLifecycleHooks(), err)
	}
	if err := prepared.ValidateInteractiveLaunch(); err != nil {
		t.Fatalf("ValidateInteractiveLaunch: %v", err)
	}

	promptBody := "line one\nliteral $(must-not-run) and 'quotes'"
	promptFile := filepath.Join(root, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte(promptBody), 0o600); err != nil {
		t.Fatal(err)
	}

	execAndParse := func(command string) (argv []string, cfg map[string]any) {
		t.Helper()
		if command == "" {
			t.Fatal("empty command")
		}
		out, err := exec.Command("/bin/sh", "-c", command).CombinedOutput()
		if err != nil {
			t.Fatalf("sh -c %q failed: %v\n%s", command, err, out)
		}
		var parsed struct {
			Argv   []string       `json:"argv"`
			Config map[string]any `json:"config"`
		}
		if err := json.Unmarshal(out, &parsed); err != nil {
			t.Fatalf("decode failed: %v (%s)", err, out)
		}
		return parsed.Argv, parsed.Config
	}

	// 1. Generic InteractiveFromPromptFile (used by LaunchAgentSession & resident BuildLaunch).
	launchCmd := prepared.InteractiveFromPromptFile(promptFile)
	launchArgv, launchCfg := execAndParse(launchCmd)
	wantLaunch := []string{"--auto", "--standalone", "--prompt", promptBody}
	if !slices.Equal(launchArgv, wantLaunch) {
		t.Fatalf("InteractiveFromPromptFile argv=%q want %q", launchArgv, wantLaunch)
	}
	if launchCfg["model"] != "provider/shared-model" || launchCfg["plugins"] == nil {
		t.Fatalf("InteractiveFromPromptFile OPENCODE_CONFIG_CONTENT=%v", launchCfg)
	}

	// 2. Generic ResumeInteractive (used by revive): MUST completely omit --prompt and still inject OPENCODE_CONFIG_CONTENT.
	reviveAC := prepared
	reviveAC.Permission = ""
	reviveAC.Model = ""
	resumeCmd := reviveAC.ResumeInteractive("ses_generic_resume_01")
	if strings.Contains(resumeCmd, "--prompt") {
		t.Fatalf("ResumeInteractive must omit --prompt when no initial prompt is sent: %s", resumeCmd)
	}
	resumeArgv, resumeCfg := execAndParse(resumeCmd)
	wantResume := []string{"--standalone", "--session", "ses_generic_resume_01"}
	if !slices.Equal(resumeArgv, wantResume) {
		t.Fatalf("ResumeInteractive argv=%q want %q", resumeArgv, wantResume)
	}
	if resumeCfg["plugins"] == nil {
		t.Fatalf("ResumeInteractive omitted scoped plugins in OPENCODE_CONFIG_CONTENT: %v", resumeCfg)
	}

	// 3. Generic ResumeInteractiveFromPromptFile (used by resident BuildResume).
	resumePromptCmd := prepared.ResumeInteractiveFromPromptFile("ses_generic_resume_01", promptFile)
	resumePromptArgv, resumePromptCfg := execAndParse(resumePromptCmd)
	wantResumePrompt := []string{"--auto", "--standalone", "--session", "ses_generic_resume_01", "--prompt", promptBody}
	if !slices.Equal(resumePromptArgv, wantResumePrompt) {
		t.Fatalf("ResumeInteractiveFromPromptFile argv=%q want %q", resumePromptArgv, wantResumePrompt)
	}
	if resumePromptCfg["model"] != "provider/shared-model" || resumePromptCfg["plugins"] == nil {
		t.Fatalf("ResumeInteractiveFromPromptFile OPENCODE_CONFIG_CONTENT=%v", resumePromptCfg)
	}
}

type failingEnvBuilder struct{ err error }

func (f failingEnvBuilder) Env(string) (map[string]string, error) { return nil, f.err }

func TestOpenCodeAgentConfigFailsClosedWhenScopedEnvMissingOrUnencodable(t *testing.T) {
	// Case 1: lifecycleArgs set without lifecycleEnv must fail closed.
	missingEnv := AgentConfig{
		Kind:          "opencode",
		Interactive:   true,
		Workdir:       t.TempDir(),
		lifecycleArgs: []string{"--standalone"},
	}
	if missingEnv.HasLifecycleHooks() {
		t.Fatal("HasLifecycleHooks must be false when opencode lifecycleEnv is missing")
	}
	if err := missingEnv.ValidateInteractiveLaunch(); err == nil || err.Error() != "OPENCODE_LIFECYCLE_CONFIG_MISSING" {
		t.Fatalf("ValidateInteractiveLaunch err=%v", err)
	}
	if cmd := missingEnv.InteractiveFromPromptFile("/tmp/p.txt"); cmd != "" {
		t.Fatalf("missing lifecycleEnv degraded to command %q", cmd)
	}
	if cmd := missingEnv.ResumeInteractive("ses_1"); cmd != "" {
		t.Fatalf("missing lifecycleEnv degraded resume to %q", cmd)
	}

	// Case 2: lifecycleEnv encoding error must fail closed.
	brokenEnv := AgentConfig{
		Kind:          "opencode",
		Interactive:   true,
		Workdir:       t.TempDir(),
		lifecycleArgs: []string{"--standalone"},
		lifecycleEnv:  failingEnvBuilder{err: errors.New("OPENCODE_LIFECYCLE_UNAVAILABLE")},
	}
	if err := brokenEnv.ValidateInteractiveLaunch(); err == nil || err.Error() != "OPENCODE_LIFECYCLE_UNAVAILABLE" {
		t.Fatalf("brokenEnv ValidateInteractiveLaunch err=%v", err)
	}
	if cmd := brokenEnv.InteractiveFromPromptFile("/tmp/p.txt"); cmd != "" {
		t.Fatalf("brokenEnv degraded launch to %q", cmd)
	}
	if cmd := brokenEnv.ResumeInteractiveFromPromptFile("ses_1", "/tmp/p.txt"); cmd != "" {
		t.Fatalf("brokenEnv degraded resume to %q", cmd)
	}

	// Case 3: OpenCodePreparedConfig with invalid plugin dir must fail closed.
	badPrepared := AgentConfig{
		Kind:          "opencode",
		Interactive:   true,
		Workdir:       t.TempDir(),
		lifecycleArgs: []string{"--standalone"},
		lifecycleEnv:  agentlifecycle.OpenCodePreparedConfig{PluginDir: "relative/not-abs", Callback: []string{"/bin/roami"}},
	}
	if err := badPrepared.ValidateInteractiveLaunch(); err == nil {
		t.Fatal("relative PluginDir passed ValidateInteractiveLaunch")
	}
	if cmd := badPrepared.InteractiveFromPromptFile("/tmp/p.txt"); cmd != "" {
		t.Fatalf("badPrepared degraded launch to %q", cmd)
	}
}

func TestRecordAgentSessionOpenCodeDoesNotBindStaleDirectorySession(t *testing.T) {
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)
	workdir := t.TempDir()
	dbPath := filepath.Join(xdgData, "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, parent_id TEXT, directory TEXT NOT NULL, time_created INTEGER NOT NULL, time_updated INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO session_v2 (id, parent_id, directory, time_created, time_updated) VALUES ('ses_old_same_dir', NULL, ?, 1000, 2000)`, workdir); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	rt := runtime.Runtime{HomeDir: root, DataDir: root}
	meta := sessmeta.New(root)
	meta.DataDir = root
	const sessID = "2026-1209-2000-oc01"
	if err := meta.Put(sessmeta.Row{Session: sessID, Label: "oc", InitialCwd: workdir}); err != nil {
		t.Fatal(err)
	}

	ac := DefaultAgentConfig(workdir)
	ac.Kind = "opencode"
	ac.Interactive = true
	RecordAgentSession(rt, sessID, ac)

	row, ok := meta.Get(sessID)
	if !ok {
		t.Fatal("session row missing")
	}
	if row.AgentKind != "opencode" {
		t.Fatalf("AgentKind=%q want opencode", row.AgentKind)
	}
	if row.AgentUUID != "" {
		t.Fatalf("RecordAgentSession bound stale directory session %q before hook callback", row.AgentUUID)
	}
}
