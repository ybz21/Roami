//go:build linux || darwin

package sessionipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/coord"
)

func TestManagerOnDemandSpawnAndRouter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	bin := buildManagerHost(t, ctx)

	polluted := map[string]string{
		"NO_COLOR": "1", "TERM": "dumb", "COLORTERM": "", "CODEX_CI": "1", "FORCE_COLOR": "false", "CLICOLOR": "0",
		"CODEX_THREAD_ID": "stale", "ROAMI_SESSION": "stale", "ROAMI_TERM_BIN": "/old/release/roami-term",
	}
	for key, value := range polluted {
		t.Setenv(key, value)
	}

	root := t.TempDir()
	mgr := NewManager(root, bin, "")
	defer mgr.Close()

	router, err := mgr.Router(ctx)
	if err != nil {
		t.Fatalf("Manager.Router on-demand spawn failed: %v", err)
	}
	cli, ptr, err := mgr.ConnectActive(ctx)
	if err != nil || ptr.CurrentHost == "" {
		t.Fatalf("ConnectActive failed: ptr=%+v err=%v", ptr, err)
	}
	desc, err := ReadEndpointDescriptor(filepath.Join(root, "hosts", ptr.CurrentHost+".json"))
	if err != nil || desc.PID <= 0 {
		t.Fatalf("missing spawned host PID: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Kill(desc.PID, syscall.SIGKILL) })
	if runtime.GOOS == "linux" {
		env, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(desc.PID), "environ"))
		if err != nil {
			t.Fatal(err)
		}
		entries := strings.Split(string(env), "\x00")
		if !strings.Contains(string(env), "TERM=xterm-256color\x00") || !strings.Contains(string(env), "COLORTERM=truecolor\x00") {
			t.Fatal("host started without terminal color defaults")
		}
		for _, entry := range entries {
			key, _, _ := strings.Cut(entry, "=")
			if key == "TERM" || key == "COLORTERM" {
				continue
			}
			if _, exists := polluted[key]; exists {
				t.Errorf("spawned host inherited %s", key)
			}
		}
	}

	ref, err := router.Create(ctx, sessionbackend.CreateSpec{
		Label: "auto-spawned",
		Exe:   "/bin/sh",
		Env:   []string{"ROAMI_AUTO=ok"},
	})
	if err != nil {
		t.Fatalf("Create via router failed: %v", err)
	}
	defer cli.Close(ctx, ref.SessionID)
	target := sessionbackend.Target{SessionID: ref.SessionID}
	const probe = `printf 'AUTO_%s\nTERM=%s\nCOLORTERM=%s\nNO_COLOR=%s\nCODEX_CI=%s\nCODEX_THREAD_ID=%s\nFORCE_COLOR=%s\nCLICOLOR=%s\nROAMI_SESSION=%s\n' "$ROAMI_AUTO" "$TERM" "$COLORTERM" "${NO_COLOR-unset}" "${CODEX_CI-unset}" "${CODEX_THREAD_ID-unset}" "${FORCE_COLOR-unset}" "${CLICOLOR-unset}" "$ROAMI_SESSION"`
	if err := router.WriteInput(ctx, target, 0, []byte(probe+"\n")); err != nil {
		t.Fatal(err)
	}
	want := "AUTO_ok\nTERM=xterm-256color\nCOLORTERM=truecolor\nNO_COLOR=unset\nCODEX_CI=unset\nCODEX_THREAD_ID=unset\nFORCE_COLOR=unset\nCLICOLOR=unset\nROAMI_SESSION=" + ref.SessionID
	awaitPaneText(t, ctx, router, target, want)
}

func awaitPaneText(t *testing.T, ctx context.Context, router *sessionbackend.Router, target sessionbackend.Target, want string) {
	t.Helper()
	var captured string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		capRes, err := router.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 20})
		if err == nil {
			captured = capRes.Text
			if strings.Contains(captured, want) {
				return
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("pane capture missing %q; got %q", want, captured)
}

func TestManagerReusesHealthyHostAndUpgradesExplicitly(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	oldBin := buildManagerHost(t, ctx)
	root := t.TempDir()
	registry, err := sessioncoord.Open(filepath.Join(root, "session-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()

	// Long-lived server manager + router, like roami server.
	serverMgr := NewManager(root, oldBin, "")
	defer serverMgr.Close()
	serverRouter, err := serverMgr.Router(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldClient, previous, err := serverMgr.ConnectActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopFixtureHost(oldClient.desc.PID) })

	oldRef, err := serverRouter.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh", SessionID: "before-upgrade"})
	if err != nil {
		t.Fatal(err)
	}
	target := sessionbackend.Target{SessionID: oldRef.SessionID, PaneID: oldRef.PaneID}
	attachment, err := serverRouter.Attach(ctx, target, sessionbackend.AttachOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer attachment.Close()

	// A different binary path MUST reuse the healthy active host without spawning or switching.
	newBin := filepath.Join(t.TempDir(), "roami-term")
	source, err := os.Open(oldBin)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	copyBin, err := os.OpenFile(newBin, os.O_CREATE|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(copyBin, source)
	if err := errors.Join(copyErr, copyBin.Close()); err != nil {
		t.Fatal(err)
	}

	cliMgr := NewManager(root, newBin, "")
	defer cliMgr.Close()
	if _, ptr, err := cliMgr.ConnectActive(ctx); err != nil || ptr != previous {
		t.Fatalf("ConnectActive with different binary path switched host unexpectedly: %+v %v", ptr, err)
	}
	if records, err := registry.ListHosts(); err != nil || len(records) != 1 {
		t.Fatalf("ConnectActive spawned extra host: %v %v", records, err)
	}

	// Explicit UpgradeHost starts a new host and moves host_pointer forward without disrupting existing sessions.
	upgrade, err := cliMgr.UpgradeHost(ctx)
	if err != nil {
		t.Fatalf("UpgradeHost failed: %v", err)
	}
	t.Cleanup(func() { stopFixtureHost(upgrade.PID) })
	if upgrade.PreviousHost != previous.CurrentHost || upgrade.CurrentHost == previous.CurrentHost || upgrade.Generation != previous.Generation+1 {
		t.Fatalf("unexpected upgrade result: %+v", upgrade)
	}
	oldHost, err := registry.Host(previous.CurrentHost)
	if err != nil || oldHost.State != sessioncoord.HostStateDraining {
		t.Fatalf("old host = %+v err=%v, want draining", oldHost, err)
	}

	// An old binary calling ConnectActive MUST NOT roll host_pointer backwards.
	if _, ptr, err := serverMgr.ConnectActive(ctx); err != nil || ptr.CurrentHost != upgrade.CurrentHost || ptr.Generation != upgrade.Generation {
		t.Fatalf("old binary rolled back host_pointer: %+v %v", ptr, err)
	}

	// The pre-existing long-lived serverRouter seamlessly routes both lifecycle (OperationID) and ad-hoc
	// creates to the upgraded host with zero STALE_GENERATION failures.
	newRef, err := serverRouter.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh", OperationID: "post-upgrade"})
	if err != nil || newRef.HostInstanceID != upgrade.CurrentHost {
		t.Fatalf("lifecycle Create after explicit upgrade = %+v err=%v", newRef, err)
	}
	defer serverRouter.Close(ctx, newRef.SessionID)

	adhocRef, err := serverRouter.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh", SessionID: "post-upgrade-shell"})
	if err != nil || adhocRef.HostInstanceID != upgrade.CurrentHost {
		t.Fatalf("ad-hoc Create after explicit upgrade = %+v err=%v", adhocRef, err)
	}
	defer serverRouter.Close(ctx, adhocRef.SessionID)

	// Existing session on the draining host remains live and attached through serverRouter.
	if state, err := serverRouter.Observe(ctx, oldRef.SessionID); err != nil || state.ProcessID != oldRef.ProcessID || state.PID != oldRef.PID {
		t.Fatalf("old session process changed: %+v %v", state, err)
	}
	if err := serverRouter.WriteInput(ctx, target, 0, []byte("printf 'old-%s\\n' pane-alive\n")); err != nil {
		t.Fatal(err)
	}
	awaitPaneText(t, ctx, serverRouter, target, "old-pane-alive")
	deadline := time.After(3 * time.Second)
	var output strings.Builder
	for !strings.Contains(output.String(), "old-pane-alive") {
		select {
		case event, ok := <-attachment.Events():
			if !ok || event.Kind == sessionbackend.EventExited {
				t.Fatal("existing attachment was interrupted by the upgrade")
			}
			if event.Kind == sessionbackend.EventOutput {
				output.Write(event.Data)
			}
		case <-deadline:
			t.Fatalf("existing attachment lost post-upgrade output: %q", output.String())
		}
	}

	// Closing the last session on the draining host causes it to self-retire cleanly without any external reaper.
	if err := serverRouter.Close(ctx, oldRef.SessionID); err != nil {
		t.Fatal(err)
	}
	retireDeadline := time.Now().Add(5 * time.Second)
	for {
		host, err := registry.Host(previous.CurrentHost)
		if err != nil {
			t.Fatal(err)
		}
		if host.State == sessioncoord.HostStateRetired {
			break
		}
		if time.Now().After(retireDeadline) {
			t.Fatalf("draining host did not self-retire after last session closed: %+v", host)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestManagerDeduplicatesAndStopsUnregisteredHost(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "stalled-host")
	receipt := filepath.Join(root, "spawned")
	t.Setenv("ROAMI_FIXTURE_HOST_PID", receipt)
	const script = `#!/bin/sh
printf '%s\n' "$$" >> "$ROAMI_FIXTURE_HOST_PID"
exec sleep 60
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first, second := NewManager(root, binary, ""), NewManager(root, binary, "")
	defer first.Close()
	defer second.Close()
	done := make(chan error, 1)
	go func() {
		_, _, err := first.ConnectActive(ctx)
		done <- err
	}()
	var raw []byte
	for len(raw) == 0 {
		select {
		case err := <-done:
			t.Fatalf("startup exited before spawning: %v", err)
		case <-ctx.Done():
			t.Fatal("did not spawn the fixture host")
		case <-time.After(10 * time.Millisecond):
			raw, _ = os.ReadFile(receipt)
		}
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		t.Fatalf("invalid fixture process receipt %q: %v", raw, err)
	}
	wait, stopWaiting := context.WithTimeout(ctx, 120*time.Millisecond)
	defer stopWaiting()
	if _, _, err := second.ConnectActive(wait); !errors.Is(err, ErrTerminalStarting) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second manager did not wait for the startup deadline: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled startup: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("stalled fixture host was not reaped: %v", err)
	}
	final, err := os.ReadFile(receipt)
	if err != nil || string(final) != string(raw) {
		t.Fatalf("startup spawned more than once: %q %v", final, err)
	}
}

func TestManagerConcurrentConnectionsWaitForSameHost(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	bin := buildManagerHost(t, ctx)
	root := t.TempDir()
	owner, follower := NewManager(root, bin, ""), NewManager(root, bin, "")
	defer owner.Close()
	defer follower.Close()
	lease, err := owner.startupLease()
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(lease)
	defer release()

	type result struct {
		client *Client
		ptr    sessioncoord.HostPointer
		err    error
	}
	results := make(chan result, 6)
	for i := range cap(results) {
		manager := follower
		if i == 0 {
			manager = owner
		}
		go func() {
			c, ptr, err := manager.ConnectActive(ctx)
			results <- result{c, ptr, err}
		}()
	}
	select {
	case early := <-results:
		t.Fatalf("connector returned before startup lease release: client=%v ptr=%+v err=%v", early.client, early.ptr, early.err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	var pointer sessioncoord.HostPointer
	for range cap(results) {
		res := <-results
		if res.err != nil || res.ptr.CurrentHost == "" || res.ptr.Generation != 1 {
			t.Fatalf("connection did not join first startup: %+v", res)
		}
		if pointer.CurrentHost == "" {
			pointer = res.ptr
			t.Cleanup(func() { stopFixtureHost(res.client.desc.PID) })
		}
		if res.ptr != pointer {
			t.Fatalf("concurrent pointer mismatch: %+v vs %+v", res.ptr, pointer)
		}
	}
}

func TestManagerDrainingHostWaitsForPendingOperationThenSelfRetires(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	registry, err := sessioncoord.Open(filepath.Join(root, "session-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	bin := buildManagerHost(t, ctx)

	mgr := NewManager(root, bin, "")
	defer mgr.Close()
	firstCli, firstPtr, err := mgr.ConnectActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopFixtureHost(firstCli.desc.PID) })

	// Record a pending create operation on the first host before upgrading.
	if _, _, err := registry.AdmitCreate("pending-op", "digest", firstPtr.CurrentHost, firstPtr.Generation); err != nil {
		t.Fatal(err)
	}
	upgrade, err := mgr.UpgradeHost(ctx)
	if err != nil {
		t.Fatalf("UpgradeHost failed: %v", err)
	}
	t.Cleanup(func() { stopFixtureHost(upgrade.PID) })

	// While pending-op is in flight, the draining host must stay draining.
	host, err := registry.Host(firstPtr.CurrentHost)
	if err != nil || host.State != sessioncoord.HostStateDraining {
		t.Fatalf("host with pending operation changed state prematurely: %+v %v", host, err)
	}

	// Once pending-op settles, the idle draining host retires itself automatically.
	if err := registry.CompleteOperation("pending-op", "", "cancelled"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		host, err := registry.Host(firstPtr.CurrentHost)
		if err != nil {
			t.Fatal(err)
		}
		if host.State == sessioncoord.HostStateRetired {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("idle draining host remained in %s", host.State)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Status reports only the current active host.
	status, err := mgr.HostStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.CurrentHost != upgrade.CurrentHost || len(status.Hosts) != 1 || !status.Hosts[0].Current || !status.Hosts[0].Reachable {
		t.Fatalf("HostStatus = %+v", status)
	}
}

func TestUpgradeHostIfBinaryChanged(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only /proc/<pid>/exe binary check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	root := t.TempDir()
	binA := buildManagerHost(t, ctx)

	// Start initial host from binA.
	mgrA := NewManager(root, binA, "")
	defer mgrA.Close()
	cliA, ptrA, err := mgrA.ConnectActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopFixtureHost(cliA.desc.PID) })

	// Same binary path -> no upgrade.
	if _, upgraded, err := mgrA.UpgradeHostIfBinaryChanged(ctx); err != nil || upgraded {
		t.Fatalf("expected no upgrade when binary unchanged, got upgraded=%v err=%v", upgraded, err)
	}

	// Copy binary to a distinct release path (simulating a new release directory) -> upgrades smoothly.
	binB := filepath.Join(t.TempDir(), "roami-term")
	raw, err := os.ReadFile(binA)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binB, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	mgrB := NewManager(root, binB, "")
	defer mgrB.Close()
	up, upgraded, err := mgrB.UpgradeHostIfBinaryChanged(ctx)
	if err != nil {
		t.Fatalf("UpgradeHostIfBinaryChanged failed: %v", err)
	}
	t.Cleanup(func() { stopFixtureHost(up.PID) })
	if !upgraded || up.PreviousHost != ptrA.CurrentHost || up.CurrentHost == ptrA.CurrentHost {
		t.Fatalf("unexpected upgrade result: upgraded=%v res=%+v prev=%s", upgraded, up, ptrA.CurrentHost)
	}
}

var (
	managerHostOnce sync.Once
	managerHostBin  string
	managerHostDir  string
	managerHostErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if managerHostDir != "" {
		_ = os.RemoveAll(managerHostDir)
	}
	os.Exit(code)
}

func buildManagerHost(t *testing.T, ctx context.Context) string {
	t.Helper()
	managerHostOnce.Do(func() {
		dir, err := os.MkdirTemp("", "roami-ipc-host-*")
		if err != nil {
			managerHostErr = err
			return
		}
		managerHostDir = dir
		bin := filepath.Join(dir, "roami-term")
		if out, err := exec.Command("go", "build", "-o", bin, "../../../cmd/roami-term").CombinedOutput(); err != nil {
			managerHostErr = fmt.Errorf("build host: %w\n%s", err, out)
			return
		}
		managerHostBin = bin
	})
	if managerHostErr != nil {
		t.Fatal(managerHostErr)
	}
	return managerHostBin
}

func stopFixtureHost(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Second SIGTERM triggers immediate host.Shutdown even if panes are still active.
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
