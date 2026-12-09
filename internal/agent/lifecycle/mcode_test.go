package agentlifecycle

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/mcode"
	backend "github.com/ybz21/Roami/internal/session/backend"
)

func TestMCodePreparerInstallsScopedStableHooks(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "user")
	t.Setenv("HOME", home)
	globals := []string{filepath.Join(home, ".minimax"), filepath.Join(home, ".minimax-code")}
	for _, dir := range globals {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "hooks.json"), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	install := filepath.Join(base, "path with 'quote;")
	release := filepath.Join(install, "releases", "v1")
	executable := filepath.Join(release, "bin", "roami")
	if err := os.MkdirAll(filepath.Dir(executable), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(release, filepath.Join(install, "current")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nprintf '%s\\n' \"$MINIMAX_DATA_DIR\" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(base, "mcode")
	const vendor = "#!/bin/sh\ncase \"$1\" in\n--version) echo '0.8.7';;\n--help) echo '--session [id] --tui-mode <mode>';;\n*) exit 1;;\nesac\n"
	if err := os.WriteFile(binary, []byte(vendor), 0700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(base, "instance;data")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	args, env, _, err := PrepareInteractiveConfig(context.Background(), "mcode", SessionOptions{
		Binary: binary, Executable: executable, Directory: base, DataDir: data, HomeDir: home,
	})
	if err != nil || !reflect.DeepEqual(args, []string{"--tui-mode", "fullscreen"}) {
		t.Fatalf("prepare args %v: %v", args, err)
	}
	profile := MCodeProfile(data)
	got, err := env.Env("")
	if err != nil || got[mcode.DataDirEnv] != profile || got["MINIMAX_PROFILE"] != "" {
		t.Fatalf("scoped environment %+v: %v", got, err)
	}
	path := filepath.Join(profile, "hooks.json")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("unsafe scoped hook mode: %v %v", info, err)
	}
	var config struct {
		Enabled bool
		Hooks   map[string][]struct{ Hooks []struct{ Command string } }
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &config) != nil || !config.Enabled || len(config.Hooks) != 6 {
		t.Fatalf("invalid hook configuration %s: %v", raw, err)
	}
	hooks := config.Hooks["UserPromptSubmit"]
	if len(hooks) != 1 || len(hooks[0].Hooks) != 1 {
		t.Fatal(" missing user prompt hook")
	}
	command := hooks[0].Hooks[0].Command
	if !strings.Contains(command, "/current/bin/roami") || strings.Contains(command, "/releases/v1/") {
		t.Fatalf("did not use stable executable: %s", command)
	}
	out, err := exec.Command("/bin/sh", "-c", command).CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), profile+"\n") || !strings.HasSuffix(string(out), "event\n--executor\nmcode\n--file\n-\n") {
		t.Fatalf("hook arguments escaped their boundaries: %q %v", out, err)
	}
	for _, dir := range globals {
		raw, err := os.ReadFile(filepath.Join(dir, "hooks.json"))
		if err != nil || string(raw) != "original" {
			t.Fatalf("modified global hooks: %v", err)
		}
	}
	redirected := filepath.Join(base, "redirected")
	if err := os.Mkdir(redirected, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(globals[0], filepath.Join(redirected, "agents")); err != nil {
		t.Fatal(err)
	}
	_, env, _, err = PrepareInteractiveConfig(context.Background(), "mcode", SessionOptions{
		Binary: binary, Executable: executable, Directory: base, DataDir: redirected, HomeDir: home,
	})
	if err == nil || env != nil {
		t.Fatal("failed to reject a profile redirected into the user's MiniMax directory")
	}
	if _, err := os.Stat(filepath.Join(globals[0], "mcode")); !os.IsNotExist(err) {
		t.Fatalf("created a profile through a symlink: %v", err)
	}
}

func TestMCodeTranscriptBindingRequiresManagedProfileAndProcessScope(t *testing.T) {
	data, home, dir := t.TempDir(), t.TempDir(), t.TempDir()
	const token = "12345"
	pane := backend.PaneProcess{PaneID: "p-1", PID: 20, ProcessID: "linux:20:" + token}
	observed := backend.SessionState{
		SessionID: "session-1", HostInstanceID: "host-1", Cwd: dir, Status: backend.StatusAlive,
		ActivePaneID: pane.PaneID, PaneProcesses: []backend.PaneProcess{pane}, CreatedAt: time.Unix(77, 0),
	}
	created := strconv.FormatInt(observed.CreatedAt.UnixNano(), 10)
	key := SessionResourceID(observed.SessionID, pane.ProcessID, created, observed.HostInstanceID, pane.PaneID)
	path := filepath.Join(data, "agents", "session-lifecycle", key, "state.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	original := providerBinding{
		Name: observed.SessionID, ID: observed.SessionID, NativeProcess: pane.ProcessID, Created: created, Server: observed.HostInstanceID,
		Pane: pane.PaneID, PID: pane.PID, Directory: dir, DirectoryProof: DirectoryProof(dir), HostProof: HostProof(),
		ProviderID: "mvs_021813f393244ed09bfa34fc8eeac235", ProviderHome: home, ProviderHomeProof: DirectoryProof(home),
		ProviderHomeExplicit: &yes, Scope: "/unit.scope", Processes: map[int]string{pane.PID: token},
	}
	for _, tc := range []struct {
		name   string
		mutate func(*providerBinding)
	}{
		{"valid", nil},
		{"explicit false", func(b *providerBinding) { b.ProviderHomeExplicit = &no }},
		{"explicit absent", func(b *providerBinding) { b.ProviderHomeExplicit = nil }},
		{"missing scope", func(b *providerBinding) { b.Scope = "" }},
		{"recycled root", func(b *providerBinding) { b.Processes = map[int]string{pane.PID: "different"} }},
		{"foreign root", func(b *providerBinding) { b.ForeignProcesses = map[int]string{pane.PID: token} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := original
			if tc.mutate != nil {
				tc.mutate(&binding)
			}
			raw, err := json.Marshal(map[string]any{"executor": "mcode", "state": "idle", "binding": binding})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			got, managed, err := SessionTranscriptBinding(data, observed, "mcode")
			if !managed || (err == nil) != (tc.mutate == nil) || err == nil && got.MCodeProcess.Scope != original.Scope {
				t.Fatalf("binding %+v managed=%t err=%v", got, managed, err)
			}
		})
	}
}
