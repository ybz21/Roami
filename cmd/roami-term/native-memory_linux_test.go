package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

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

	t.Run("failed-launch", func(t *testing.T) {
		var group string
		launchErr := errors.New("test rejected pane launch")
		_, err := memguard.WithNativePaneScope(ctx, memguard.From("256M", "", ""), func(fd int) error {
			var err error
			group, err = os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
			if err != nil {
				return err
			}
			return launchErr
		})
		if !errors.Is(err, launchErr) {
			t.Fatalf("start callback did not fail in a verified scope: %v", err)
		}
		awaitNativeCondition(t, "failed launch scope freed", func() bool {
			raw, err := os.ReadFile(filepath.Join(group, "cgroup.events"))
			return os.IsNotExist(err) || (err == nil && strings.HasPrefix(string(raw), "populated 0\n"))
		})
		t.Log("a failed launch left no processes in its dedicated scope")
	})
	desc := waitForDescriptor(t, filepath.Join(root, "hosts", hostID+".json"))
	client, err := sessionipc.Dial(ctx, desc)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseConn()
	if !client.Capabilities().MemoryLimit {
		t.Fatal("host could not verify native memory limit support")
	}

	const command = `sleep 30 & child=$!; trap 'if [ "$#" -gt 2 ]; then printf term > "$3"; fi; wait "$child"; exit' TERM; printf '%s\n%s\n' "$$" "$child" > "$1"; if [ "$#" -gt 1 ]; then setsid sh -c 'trap "" TERM; printf "%s\n" "$$" > "$1"; exec sleep 16' detached "$2" </dev/null >/dev/null 2>&1 & fi; wait "$child"`
	firstReceipt, secondReceipt := filepath.Join(root, "pane-a.pids"), filepath.Join(root, "pane-b.pids")
	detachedReceipt := filepath.Join(root, "pane-a-detached.pid")
	termReceipt := filepath.Join(root, "pane-a.term")
	ref, err := client.Create(ctx, sessionbackend.CreateSpec{
		Exe: "/bin/sh", Args: []string{"-c", command, "pane-a", firstReceipt, detachedReceipt, termReceipt},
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
	detachedPID := awaitDetachedProcess(t, detachedReceipt)
	if processScope(t, detachedPID) != first {
		t.Fatal("detached descendant left the first pane's cgroup")
	}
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

	temporary, err := client.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sleep", Args: []string{"25"}, Env: []string{memguard.EnvMax + "=off"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close(ctx, temporary.SessionID) }()
	if processScope(t, temporary.PID) != controller || !client.Capabilities().MemoryLimit {
		t.Error("one unguarded request must leave the verified default capability available")
	} else {
		t.Log("one request disabled its own guard while the host kept advertising the verified default")
	}

	t.Run("natural-exit", func(t *testing.T) { verifyNaturalScopeRelease(t, ctx, client, root, pid) })

	writeLimit("off")
	fallback, err := client.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close(ctx, fallback.SessionID) }()
	health, err := client.Health(ctx)
	if err != nil || health.Caps.MemoryLimit || client.Capabilities().MemoryLimit {
		t.Errorf("stale capabilities after disabling limits: health=%v client=%v err=%v",
			health.Caps.MemoryLimit, client.Capabilities().MemoryLimit, err)
	}
	t.Log("existing IPC client reports memory limits unavailable after disabling the guard")
	beganClose := time.Now()
	if _, err := client.ClosePane(ctx, ref.SessionID, ref.PaneID); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(termReceipt); err != nil || string(raw) != "term" {
		t.Errorf("guarded pane did not receive TERM before scope cleanup: %q (%v)", raw, err)
	} else if waited := time.Since(beganClose); waited < 1750*time.Millisecond {
		t.Errorf("guarded pane skipped the TERM grace period: %v", waited)
	} else {
		t.Log("pane A wrote its TERM receipt and received a grace period before scope cleanup")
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
	t.Log("pane A scope emptied including its TERM-resistant setsid descendant; pane B and the host kept their limits")
	t.Run("concurrent-close", func(t *testing.T) { verifyIndependentSessionInput(t, ctx, client, root) })
}

func verifyNaturalScopeRelease(t *testing.T, ctx context.Context, client *sessionipc.Client, root string, pid int) {
	t.Helper()
	before := nativeScopeFDCount(t, pid)
	for range 3 {
		short, err := client.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/true"})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = client.Close(ctx, short.SessionID) }()
	}
	orphanPath := filepath.Join(root, "orphan.scope")
	orphan, err := client.Create(ctx, sessionbackend.CreateSpec{
		Exe: "/bin/sh", Args: []string{"-c", `setsid sh -c 'cat /proc/self/cgroup > "$1"; exec sleep 2' orphan "$1" </dev/null >/dev/null 2>&1 & while [ ! -s "$1" ]; do sleep 0.02; done`, "pane", orphanPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close(ctx, orphan.SessionID) }()
	awaitNativeCondition(t, "live descendant retains its scope handle", func() bool {
		data, err := os.ReadFile(orphanPath)
		if err != nil {
			return false
		}
		group, _ := strings.CutPrefix(strings.TrimSpace(string(data)), "0::")
		raw, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", group, "cgroup.events"))
		return err == nil && strings.HasPrefix(string(raw), "populated 1\n") && nativeScopeFDCount(t, pid) > before
	})
	awaitNativeCondition(t, "naturally emptied scopes release all handles", func() bool {
		return nativeScopeFDCount(t, pid) == before
	})
	t.Log("short-lived panes and a later-exiting detached child released their scope FDs without a close request")
}

func nativeScopeFDCount(t *testing.T, pid int) int {
	t.Helper()
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		link, err := os.Readlink(filepath.Join(dir, entry.Name()))
		if err == nil && strings.Contains(link, "/roami-native-pane-") {
			count++
		}
	}
	return count
}

func awaitNativeCondition(t *testing.T, description string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("did not observe %s", description)
}

func verifyIndependentSessionInput(t *testing.T, ctx context.Context, client *sessionipc.Client, root string) {
	t.Helper()
	inputPath := filepath.Join(root, "independent-input")
	receiver, err := client.Create(ctx, sessionbackend.CreateSpec{
		Exe: "/bin/sh", Args: []string{"-c", `while read -r line; do printf '%s' "$line" > "$1"; done`, "receiver", inputPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close(ctx, receiver.SessionID) }()
	target := sessionbackend.Target{SessionID: receiver.SessionID, PaneID: receiver.PaneID}
	lease, err := client.ClaimControl(ctx, target, "independent-client")
	if err != nil {
		t.Fatal(err)
	}
	for _, closeWindow := range []bool{false, true} {
		name := "session"
		if closeWindow {
			name = "window"
		}
		t.Run(name, func(t *testing.T) {
			readyPath := filepath.Join(root, name+".ready")
			termPath := filepath.Join(root, name+".term")
			stopper, err := client.Create(ctx, sessionbackend.CreateSpec{
				Exe: "/bin/sh", Args: []string{"-c", `trap 'printf term > "$2"' TERM; printf ready > "$1"; while :; do sleep 1 & wait "$!"; done`, name, readyPath, termPath},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close(ctx, stopper.SessionID) }()
			awaitNativeCondition(t, "fallback pane ready", func() bool {
				raw, _ := os.ReadFile(readyPath)
				return string(raw) == "ready"
			})
			closed := make(chan error, 1)
			go func() {
				if closeWindow {
					closed <- client.CloseWindow(ctx, stopper.SessionID, stopper.WindowID)
				} else {
					closed <- client.Close(ctx, stopper.SessionID)
				}
			}()
			awaitNativeCondition(t, "fallback pane closing", func() bool {
				raw, _ := os.ReadFile(termPath)
				return string(raw) == "term"
			})
			inputCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
			inputErr := client.WriteInput(inputCtx, target, lease.ControlGen, []byte(name+"\n"))
			cancel()
			if inputErr != nil {
				t.Errorf("input to another session blocked during %s close: %v", name, inputErr)
			}
			if err := <-closed; err != nil {
				t.Fatal(err)
			}
			if inputErr != nil {
				return
			}
			awaitNativeCondition(t, "independent input delivered", func() bool {
				raw, _ := os.ReadFile(inputPath)
				return string(raw) == name
			})
			t.Logf("independent session accepted input during %s closure", name)
		})
	}
}

func awaitDetachedProcess(t *testing.T, receipt string) int {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(receipt)
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil {
			continue
		}
		if group, err := unix.Getpgid(pid); err == nil && group == pid {
			return pid
		}
	}
	t.Fatal("detached pane descendant not confirmed")
	return 0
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
