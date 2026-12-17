package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeStubWebUI(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><title>Roami</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestResolveFrontendDirFailsClosedWhenMissing(t *testing.T) {
	_, err := resolveFrontendDir("", t.TempDir(), false, func() string { return "" }, func(string) string { return "" })
	if err == nil {
		t.Fatal("expected error when neither disk nor embedded WebUI exists")
	}
	if !strings.Contains(err.Error(), "build-roami.sh") {
		t.Fatalf("error %q should mention scripts/build/build-roami.sh", err.Error())
	}
}

func TestResolveFrontendDirAllowsNoWebWhenExplicitlyOptedIn(t *testing.T) {
	dir, err := resolveFrontendDir("", t.TempDir(), true, func() string { return "" }, func(string) string { return "" })
	if err != nil {
		t.Fatalf("unexpected error with allowNoWeb: %v", err)
	}
	if dir != "" {
		t.Fatalf("got %q, want empty dir", dir)
	}
}

func TestResolveFrontendDirRejectsExplicitDirWithoutIndex(t *testing.T) {
	empty := t.TempDir()
	_, err := resolveFrontendDir(empty, t.TempDir(), true, func() string { return "" }, func(string) string { return "" })
	if err == nil {
		t.Fatal("expected error when explicit -web dir has no index.html")
	}
	if !strings.Contains(err.Error(), empty) {
		t.Fatalf("error %q should include invalid dir path %q", err.Error(), empty)
	}
}

func TestResolveFrontendDirPrefersExplicitThenDiskThenEmbedded(t *testing.T) {
	explicit := writeStubWebUI(t, filepath.Join(t.TempDir(), "explicit"))
	disk := writeStubWebUI(t, filepath.Join(t.TempDir(), "disk"))
	embedded := writeStubWebUI(t, filepath.Join(t.TempDir(), "embedded"))

	got, err := resolveFrontendDir(explicit, t.TempDir(), false, func() string { return disk }, func(string) string { return embedded })
	if err != nil || got != explicit {
		t.Fatalf("explicit priority got (%q, %v), want (%q, nil)", got, err, explicit)
	}

	got, err = resolveFrontendDir("", t.TempDir(), false, func() string { return disk }, func(string) string { return embedded })
	if err != nil || got != disk {
		t.Fatalf("disk priority got (%q, %v), want (%q, nil)", got, err, disk)
	}

	got, err = resolveFrontendDir("", t.TempDir(), false, func() string { return "" }, func(string) string { return embedded })
	if err != nil || got != embedded {
		t.Fatalf("embedded fallback got (%q, %v), want (%q, nil)", got, err, embedded)
	}
}

func TestServerSubprocessRefusesStartupWithoutWebUI(t *testing.T) {
	const flagEnv = "ROAMI_NO_WEBUI_TEST"
	if os.Getenv(flagEnv) == "1" {
		os.Args = []string{os.Args[0], "server", "-addr", "127.0.0.1:0"}
		main()
		return
	}

	root := t.TempDir()
	configPath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(configPath, []byte("cluster:\n  mode: hub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestServerSubprocessRefusesStartupWithoutWebUI$")
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + root,
		"ROAMI_HOME=" + root,
		"ROAMI_DATA=" + filepath.Join(root, "data"),
		"ROAMI_CONFIG=" + configPath,
		flagEnv + "=1",
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit when WebUI is missing; output:\n%s", out)
	}
	if !strings.Contains(string(out), "build-roami.sh") {
		t.Fatalf("expected actionable build-roami.sh error, got:\n%s", out)
	}
}
