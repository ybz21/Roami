package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessionipc"
)

func TestNativePaneMemoryIsolation(t *testing.T) {
	if os.Getenv("ROAMI_NATIVE_MEMORY_SCOPE_TEST") != "1" {
		t.Skip("requires an isolated instance and a delegated Linux memory controller")
	}
	root := os.Getenv("ROAMI_HOME")
	if root == "" || os.Getenv("TMUX_BIN") != filepath.Join(root, "tmux") {
		t.Fatal("requires isolated-roami.sh")
	}
	verify := exec.Command("bash", "../../scripts/dev/isolated-roami.sh", root, "--verify")
	if out, err := verify.CombinedOutput(); err != nil {
		t.Fatalf("verify isolated instance: %v\n%s", err, out)
	}
	for _, key := range []string{memguard.EnvMax, memguard.EnvHigh, memguard.EnvSwap} {
		t.Setenv(key, "")
	}
	envPath := filepath.Join(root, "env")
	writeLimit := func(limit string) {
		t.Helper()
		if err := os.WriteFile(envPath, []byte(memguard.EnvMax+"="+limit+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeLimit("256M")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	bin := filepath.Join(t.TempDir(), "roami-term")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build roami-term: %v\n%s", err, out)
	}
	const hostID = "memory-scope-test"
	pid, err := sessionipc.SpawnDetached(bin, "--instance-root", root, "--host-id", hostID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd := exec.Command("bash", "../../scripts/dev/isolated-roami.sh", root, "--stop")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("stop isolated instance: %v\n%s", err, out)
		}
	})
	controller := processScope(t, pid)
	controllerLimits := scopeLimits(t, controller)
	desc := waitForDescriptor(t, filepath.Join(root, "hosts", hostID+".json"))
	client, err := sessionipc.Dial(ctx, desc)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseConn()
	if !client.Capabilities().MemoryLimit {
		t.Fatal("host could not verify native memory limit support")
	}

	const command = `sleep 30 & child=$!; trap 'wait "$child"; exit' TERM; printf '%s\n%s\n' "$$" "$child" > "$1"; wait "$child"`
	firstReceipt, secondReceipt := filepath.Join(root, "pane-a.pids"), filepath.Join(root, "pane-b.pids")
	ref, err := client.Create(ctx, sessionbackend.CreateSpec{
		Exe: "/bin/sh", Args: []string{"-c", command, "pane-a", firstReceipt},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close(ctx, ref.SessionID) }()
	first := awaitPaneScope(t, firstReceipt, controller)
	want := [3]int64{192 << 20, 256 << 20, 64 << 20}
	if got := scopeLimits(t, first); got != limitStrings(want) {
		t.Fatalf("first pane limits %v, want %v", got, want)
	}
	t.Logf("pane A and child share a private scope (high/max/swap = %d/%d/%d bytes)", want[0], want[1], want[2])
	writeLimit("384M")
	_, paneID, err := client.SplitPane(ctx, ref.SessionID, ref.PaneID, sessionbackend.SplitSpec{
		Dir: sessionbackend.SplitHorizontal, Exe: "/bin/sh", Args: []string{"-c", command, "pane-b", secondReceipt},
	})
	if err != nil {
		t.Fatal(err)
	}
	second := awaitPaneScope(t, secondReceipt, controller)
	wantSecond := [3]int64{288 << 20, 384 << 20, 96 << 20}
	if second == first || scopeLimits(t, second) != limitStrings(wantSecond) || scopeLimits(t, first) != limitStrings(want) {
		t.Fatal("split did not receive independent limits")
	}
	t.Logf("split pane B and child share a second scope (high/max/swap = %d/%d/%d bytes)", wantSecond[0], wantSecond[1], wantSecond[2])
	if _, err := client.ClosePane(ctx, ref.SessionID, ref.PaneID); err != nil {
		t.Fatal(err)
	}
	// A closed pane has no workload left in its scope. systemd may collect it asynchronously.
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", first, "cgroup.events"))
		if os.IsNotExist(err) || (err == nil && strings.HasPrefix(string(raw), "populated 0\n")) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("closed scope still populated: %s (%v)", raw, err)
		}
	}
	windows, err := client.ListWindows(ctx, ref.SessionID)
	if err != nil || len(windows) != 1 || !windows[0].Layout.ContainsPane(paneID) ||
		awaitPaneScope(t, secondReceipt, controller) != second || scopeLimits(t, second) != limitStrings(wantSecond) {
		t.Fatalf("closing pane A affected pane B: %v, %v", windows, err)
	}
	if processScope(t, pid) != controller || scopeLimits(t, controller) != controllerLimits {
		t.Fatal("terminal host cgroup or limits changed")
	}
	t.Log("pane A scope emptied; pane B and the terminal host kept their cgroups and limits")
}

func processScope(t *testing.T, pid int) string {
	t.Helper()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		t.Fatal(err)
	}
	path, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "0::")
	if !ok || !filepath.IsAbs(path) {
		t.Fatalf("unexpected cgroup for PID %d: %q", pid, raw)
	}
	return path
}

func awaitPaneScope(t *testing.T, receipt, controller string) string {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(receipt)
		fields := strings.Fields(string(raw))
		if err != nil || len(fields) != 2 {
			continue
		}
		rootPID, errRoot := strconv.Atoi(fields[0])
		childPID, errChild := strconv.Atoi(fields[1])
		if errRoot != nil || errChild != nil {
			t.Fatalf("invalid pane PID receipt: %q", raw)
		}
		scope := processScope(t, rootPID)
		if scope == controller || !strings.HasPrefix(filepath.Base(scope), "roami-native-pane-") || processScope(t, childPID) != scope {
			t.Fatalf("pane process tree not isolated: %q", scope)
		}
		return scope
	}
	t.Fatalf("pane PID receipt missing: %s", receipt)
	return ""
}

func scopeLimits(t *testing.T, scope string) [3]string {
	t.Helper()
	var limits [3]string
	for i, name := range [3]string{"memory.high", "memory.max", "memory.swap.max"} {
		raw, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", scope, name))
		if err != nil {
			t.Fatal(err)
		}
		limits[i] = strings.TrimSpace(string(raw))
	}
	return limits
}

func limitStrings(limits [3]int64) [3]string {
	return [3]string{strconv.FormatInt(limits[0], 10), strconv.FormatInt(limits[1], 10), strconv.FormatInt(limits[2], 10)}
}
