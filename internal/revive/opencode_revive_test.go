package revive

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func TestReviveOpenCodeInjectsScopedPluginAndOmitsPromptFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)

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
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	workdir := t.TempDir()
	meta := sessmeta.New(root)
	meta.DataDir = root
	const deadSess = "2026-1209-1900-ocdd"
	const convID = "ses_revive_public_01"
	if err := meta.Put(sessmeta.Row{
		Session: deadSess, Label: "dead-opencode", InitialCwd: workdir,
		Home: workdir, Backend: string(sessionbackend.BackendNative), HostInstanceID: "host-old",
	}); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetAgentKind(deadSess, "opencode"); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetAgentSession(deadSess, convID); err != nil {
		t.Fatal(err)
	}
	meta.ReconcileHostGone(string(sessionbackend.BackendNative), "host-old", "")

	backend := &stubReviveBackend{}
	rt := runtime.Runtime{HomeDir: root, DataDir: root, Now: time.Now}
	res, err := ReviveDormantWithBackend(rt, meta, deadSess, backend)
	if err != nil {
		t.Fatalf("ReviveDormantWithBackend(opencode): %v", err)
	}
	if res.Resumed != convID {
		t.Fatalf("Resumed=%q want %q", res.Resumed, convID)
	}
	if strings.Contains(backend.submitted, "--prompt") {
		t.Fatalf("revive submitted --prompt flag: %s", backend.submitted)
	}

	out, err := exec.Command("/bin/sh", "-c", backend.submitted).CombinedOutput()
	if err != nil {
		t.Fatalf("executing revived command %q failed: %v\n%s", backend.submitted, err, out)
	}
	var parsed struct {
		Argv   []string       `json:"argv"`
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("invalid revive output JSON: %v (%s)", err, out)
	}
	wantArgv := []string{"--standalone", "--session", convID}
	if !slices.Equal(parsed.Argv, wantArgv) {
		t.Fatalf("revived opencode argv=%q want %q", parsed.Argv, wantArgv)
	}
	if parsed.Config["plugins"] == nil {
		t.Fatalf("revived opencode missed scoped plugin in OPENCODE_CONFIG_CONTENT: %v", parsed.Config)
	}
}
