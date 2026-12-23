package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
)

func TestPythonCommandPreservesExplicitCustomVenvWithoutReadyStamp(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("roami-agent==0.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	customVenv := filepath.Join(t.TempDir(), "custom-venv")
	py := venvPythonPath(customVenv)
	if err := os.MkdirAll(filepath.Dir(py), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(py, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(customVenv, "user-extra-package.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ROAMI_AGENT_PYTHON", "")
	t.Setenv("ROAMI_AGENT_VENV", customVenv)

	cmd, err := (Build{Version: "test"}).pythonCommandContext(context.Background(), dir, agentruntime.Paths{}, true)
	if err != nil {
		t.Fatalf("pythonCommandContext failed: %v", err)
	}
	if cmd.Path != py {
		t.Fatalf("expected explicit venv python %q, got %q", py, cmd.Path)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("explicit custom venv was unexpectedly modified/removed: %v", err)
	}
}

func TestSetupBundledAgentContextRespectsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := setupBundledAgentContext(ctx, t.TempDir(), filepath.Join(t.TempDir(), ".venv")); err == nil {
		t.Fatal("expected cancelled context to fail setupBundledAgentContext")
	}
}
