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
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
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

func TestIsolatedCleanupKeepsOtherServerAlive(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	const launcherPath = "../../scripts/dev/isolated-roami.sh"
	sentinelRoot, testRoot := t.TempDir(), t.TempDir()
	t.Cleanup(func() { _ = exec.Command("bash", launcherPath, sentinelRoot, "--stop").Run() })
	t.Cleanup(func() { _ = exec.Command("bash", launcherPath, testRoot, "--stop").Run() })
	sentinel := func(args ...string) string {
		t.Helper()
		output, err := exec.Command("bash", append([]string{launcherPath, sentinelRoot}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("sentinel fixture: %v %s", err, output)
		}
		return strings.TrimSpace(string(output))
	}
	tmuxEnv := sentinel("sh", "-c", `"$TMUX_BIN" new-session -d -s sentinel && printf '%s\n' "$TMUX"`)
	sentinelSocket, _, ok := strings.Cut(tmuxEnv, ",")
	if !ok || sentinelSocket == "" {
		t.Fatalf("invalid sentinel TMUX: %q", tmuxEnv)
	}
	sameSocket := sentinel("sh", "-c", `TMUX_TMPDIR=$1 tmux display-message -p '#{socket_path}'`, "sh", testRoot)
	if sameSocket != sentinelSocket {
		t.Fatalf("TMUX_TMPDIR-only probe reached %q, want inherited socket %q", sameSocket, sentinelSocket)
	}
	t.Log("TMUX_TMPDIR alone still selects the inherited sentinel socket")

	launcher := func(root string, args ...string) *exec.Cmd {
		cmd := exec.Command("bash", append([]string{launcherPath, root}, args...)...)
		cmd.Env = append(os.Environ(), "TMUX="+tmuxEnv, "TMUX_BIN=/must-not-be-used", "TTMUX_BIN=/must-not-be-used")
		return cmd
	}
	output, err := launcher(testRoot, "--stop").CombinedOutput()
	if err == nil || !strings.Contains(string(output), "No recorded test instance") {
		t.Fatalf("cleanup without a recorded instance: %v %s", err, output)
	}
	sentinel("tmux", "has-session", "-t", "=sentinel")

	output, err = launcher(testRoot, "sh", "-c", `"$TMUX_BIN" new-session -d -s test-session && tmux display-message -p '#{socket_path}'`).CombinedOutput()
	if err != nil {
		t.Fatalf("launch: %v %s", err, output)
	}
	testSocket := strings.TrimSpace(string(output))
	if testSocket == sentinelSocket || testSocket == "" {
		t.Fatalf("test command did not use its own socket: %q", testSocket)
	}
	// A tampered manifest must never redirect cleanup to another socket.
	manifest := filepath.Join(testRoot, "tmux-instance.json")
	saved, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err = json.Unmarshal(saved, &state); err != nil {
		t.Fatal(err)
	}
	if state["socket"] != testSocket {
		t.Fatalf("test command used %q, recorded socket is %q", testSocket, state["socket"])
	}
	state["socket"] = sentinelSocket
	corrupt, _ := json.Marshal(state)
	if err = os.WriteFile(manifest, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	output, err = launcher(testRoot, "--stop").CombinedOutput()
	if restoreErr := os.WriteFile(manifest, saved, 0600); restoreErr != nil {
		t.Fatal(restoreErr)
	}
	if err == nil || !strings.Contains(string(output), "manifest does not match") {
		t.Fatalf("cleanup with a tampered manifest: %v %s", err, output)
	}
	sentinel("tmux", "has-session", "-t", "=sentinel")
	for range 2 {
		if output, err = launcher(testRoot, "--stop").CombinedOutput(); err != nil {
			t.Fatalf("cleanup: %v %s", err, output)
		}
		stopped := sentinel("sh", "-c", `if "$1" display-message -p '#{pid}' 2>/dev/null; then exit 1; fi`, "sh", filepath.Join(testRoot, "tmux"))
		if stopped != "" {
			t.Fatalf("stopped server returned a PID: %q", stopped)
		}
		sentinel("tmux", "has-session", "-t", "=sentinel")
	}
	t.Log("Cleanup refused missing or tampered records and stopped only the recorded test server")
}
