package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsolationLauncherDiscardsInheritedStorageRoots(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = exec.Command("bash", "../../scripts/dev/isolated-roami.sh", dir, "--stop").Run() })
	cmd := exec.Command("bash", "../../scripts/dev/isolated-roami.sh", dir, "sh", "-c", `printf '%s\n' "$ROAMI_HOME" "$ROAMI_DATA" "$ROAMI_CONFIG" "$ROAMI_DATABASE_DIR" "$ROAMI_BACKUP_DIR" "${ROAM_DATA-unset}" "${TTMUX_HOME-unset}"`)
	cmd.Env = append(os.Environ(), "ROAMI_DATA=/not-the-test-instance", "ROAMI_DATABASE_DIR=/not-the-test-database", "ROAM_DATA=/old-data", "TTMUX_HOME=/old-home")
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("launcher: %v %s", e, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 7 {
		t.Fatalf("paths=%s", out)
	}
	for _, path := range lines[:5] {
		rel, e := filepath.Rel(dir, path)
		if e != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			t.Fatalf("escaped isolation: %s", path)
		}
	}
	if lines[5] != "unset" || lines[6] != "unset" {
		t.Fatalf("inherited legacy roots: %s", out)
	}
}

func TestIsolatedCleanupKeepsOtherHostAlive(t *testing.T) {
	t.Parallel()
	const launcherPath = "../../scripts/dev/isolated-roami.sh"
	fixture := t.TempDir()
	build := exec.Command("go", "build", "-o", fixture+string(os.PathSeparator), "./cmd/roami", "./cmd/roami-term")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build terminal fixture: %v %s", err, out)
	}

	sentinelRoot, testRoot := t.TempDir(), t.TempDir()
	launcher := func(root string, args ...string) *exec.Cmd {
		cmd := exec.Command(launcherPath, append([]string{root}, args...)...)
		cmd.Env = append(os.Environ(), "ROAMI_HOME="+sentinelRoot, "ROAMI_DATA="+sentinelRoot,
			"ROAMI_TERM_BIN="+filepath.Join(fixture, "roami-term"))
		return cmd
	}
	for _, root := range []string{sentinelRoot, testRoot} {
		t.Cleanup(func() { _ = launcher(root, "--stop").Run() })
	}
	cli := func(root string, args ...string) ([]byte, error) {
		return launcher(root, append([]string{filepath.Join(fixture, "roami"), "session"}, args...)...).CombinedOutput()
	}
	create := func(root string) string {
		t.Helper()
		output, err := cli(root, "new", "--json", "--", "sleep", "120")
		var row struct{ Session, Backend string }
		if err != nil || json.Unmarshal(output, &row) != nil || row.Session == "" || row.Backend != "native" {
			t.Fatalf("create isolated session: %v %s", err, output)
		}
		return row.Session
	}
	assertAlive := func(root, id string) {
		t.Helper()
		output, err := cli(root, "ls", "--backend", "native", "--live", "--json")
		var rows []struct{ ID string }
		if err != nil || json.Unmarshal(output, &rows) != nil || len(rows) != 1 || rows[0].ID != id {
			t.Fatalf("wrong isolated session list: %v %s", err, output)
		}
	}

	sentinelID := create(sentinelRoot)
	if out, err := launcher(testRoot, "--stop").CombinedOutput(); err == nil || !strings.Contains(string(out), "No recorded native test instance") {
		t.Fatalf("cleanup without a recorded instance: %v %s", err, out)
	}
	assertAlive(sentinelRoot, sentinelID)
	testID := create(testRoot)
	assertAlive(testRoot, testID)

	marker := filepath.Join(testRoot, "native-instance")
	saved, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(sentinelRoot), 0600); err != nil {
		t.Fatal(err)
	}
	out, stopErr := launcher(testRoot, "--stop").CombinedOutput()
	if err := os.WriteFile(marker, saved, 0600); err != nil {
		t.Fatal(err)
	}
	if stopErr == nil || !strings.Contains(string(out), "marker does not match") {
		t.Fatalf("cleanup with a tampered marker: %v %s", stopErr, out)
	}
	assertAlive(sentinelRoot, sentinelID)
	assertAlive(testRoot, testID)

	for range 2 {
		if out, err := launcher(testRoot, "--stop").CombinedOutput(); err != nil {
			t.Fatalf("cleanup: %v %s", err, out)
		}
		output, err := cli(testRoot, "ls", "--backend", "native", "--live", "--json")
		if err == nil && strings.TrimSpace(string(output)) != "[]" {
			t.Fatalf("stopped host returned a live session: %s", output)
		}
		assertAlive(sentinelRoot, sentinelID)
	}
}
