package agentexecution

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/terminal"
)

func TestPersistentSessionsRetainContextUntilExplicitClosure(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv required")
	}
	repository, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	recordRuntimeSources(t, repository, "persistent_session_scenario.py")
	if _, err := os.ReadFile(filepath.Join(repository, "agent-runtime", "tests", "persistent_provider.py")); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	binary := filepath.Join(root, "roami")
	build := exec.Command("go", "build", "-o", root+string(os.PathSeparator), "./cmd/roami", "./cmd/roami-term")
	build.Dir = repository
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, output)
	}
	launcher := filepath.Join(repository, "scripts/dev/isolated-roami.sh")
	run := func(t *testing.T, scopeMode string, env ...string) {
		instance := filepath.Join(root, scopeMode)
		t.Cleanup(func() {
			if output, err := exec.Command(launcher, instance, "--stop").CombinedOutput(); err != nil {
				t.Errorf("isolated cleanup: %v %s", err, output)
			}
		})
		command := exec.Command(launcher, instance, "uv", "run", "--frozen", "--directory", filepath.Join(repository, "agent-runtime"), "python", "tests/persistent_session_scenario.py", binary, instance, scopeMode)
		command.Dir = repository
		command.Env = append(os.Environ(), "ROAMI_TERM_BIN="+filepath.Join(root, "roami-term"))
		command.Env = append(command.Env, env...)
		output, err := command.CombinedOutput()
		if err != nil || !strings.Contains(string(output), "persistent session scenario passed") {
			t.Fatalf("persistent context: %v\n%s", err, output)
		}
		t.Log(strings.TrimSpace(string(output)))
	}
	t.Run("unavailable-scope", func(t *testing.T) {
		run(t, "unavailable", memguard.EnvMax+"=off")
	})
	t.Run("verified-scope", func(t *testing.T) {
		if !terminal.NewBackendWithMemoryGuard(os.Getenv).Capabilities().MemoryLimit {
			t.Skip("native pane scopes are unavailable on this runner")
		}
		run(t, "verified")
	})
}
