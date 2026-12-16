package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolveVenvDirPrecedence(t *testing.T) {
	runtimeDir := t.TempDir()
	explicit := filepath.Join(t.TempDir(), "explicit-venv")
	envVenv := filepath.Join(t.TempDir(), "env-venv")

	t.Setenv("ROAMI_AGENT_VENV", envVenv)
	got, err := resolveVenvDir(runtimeDir, explicit)
	if err != nil || got != explicit {
		t.Fatalf("explicit venv precedence: got=%q err=%v want=%q", got, err, explicit)
	}

	got, err = resolveVenvDir(runtimeDir, "")
	if err != nil || got != envVenv {
		t.Fatalf("env venv precedence: got=%q err=%v want=%q", got, err, envVenv)
	}

	t.Setenv("ROAMI_AGENT_VENV", "")
	got, err = resolveVenvDir(runtimeDir, "")
	wantLocal := filepath.Join(runtimeDir, ".venv")
	if err != nil || got != wantLocal {
		t.Fatalf("writable runtime default: got=%q err=%v want=%q", got, err, wantLocal)
	}
}

func TestResolveVenvDirFallsBackToUserCacheWhenReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("read-only chmod test requires non-root unix")
	}
	bundleRoot := t.TempDir()
	runtimeDir := filepath.Join(bundleRoot, "runtime")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleRoot, "manifest.json"), []byte(`{"version":"v1.2.3"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(runtimeDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(runtimeDir, 0755) })

	cacheHome := t.TempDir()
	t.Setenv("ROAMI_AGENT_VENV", "")
	t.Setenv("XDG_DATA_HOME", cacheHome)

	got, err := resolveVenvDir(runtimeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(got, runtimeDir) {
		t.Fatalf("read-only runtime dir should not receive local venv: %s", got)
	}
	if !strings.Contains(filepath.Base(got), "v1.2.3-") {
		t.Fatalf("expected versioned slot name, got %s", got)
	}
}

func TestVenvReadyStampTracksManifestChanges(t *testing.T) {
	bundleRoot := t.TempDir()
	runtimeDir := filepath.Join(bundleRoot, "runtime")
	venvDir := filepath.Join(t.TempDir(), "venv")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		t.Fatal(err)
	}
	pyPath := venvPythonPath(venvDir)
	if err := os.MkdirAll(filepath.Dir(pyPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pyPath, []byte("stub"), 0755); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(bundleRoot, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(`{"version":"v1.0.0"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if venvIsReady(runtimeDir, venvDir) {
		t.Fatal("venv should not be ready before stamp")
	}
	if err := writeVenvReadyStamp(runtimeDir, venvDir); err != nil {
		t.Fatal(err)
	}
	if !venvIsReady(runtimeDir, venvDir) {
		t.Fatal("venv should be ready after stamp")
	}
	if err := os.WriteFile(manifestPath, []byte(`{"version":"v1.0.1"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if venvIsReady(runtimeDir, venvDir) {
		t.Fatal("venv should become stale when manifest changes")
	}
}
