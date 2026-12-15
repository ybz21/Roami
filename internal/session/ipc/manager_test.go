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
		"CODEX_THREAD_ID": "stale", "ROAMI_SESSION": "stale",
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

func TestManagerActivatesChangedBinaryWithoutInterruptingSessions(t *testing.T) {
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
	old := NewManager(root, oldBin, "")
	defer old.Close()
	oldClient, previous, err := old.ConnectActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(oldClient.desc.PID, syscall.SIGTERM) })
	oldRef, err := oldClient.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh", SessionID: "before-upgrade"})
	if err != nil {
		t.Fatal(err)
	}
	defer oldClient.Close(ctx, oldRef.SessionID)
	target := sessionbackend.Target{SessionID: oldRef.SessionID, PaneID: oldRef.PaneID}
	attachment, err := oldClient.Attach(ctx, target, sessionbackend.AttachOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer attachment.Close()

	alias := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(oldBin, alias); err != nil {
		t.Fatal(err)
	}
	aliasManager := NewManager(root, alias, "")
	defer aliasManager.Close()
	if _, ptr, err := aliasManager.ConnectActive(ctx); err != nil || ptr != previous {
		t.Fatalf("equivalent executable changed the pointer: %+v %v", ptr, err)
	}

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
	// Linux legacy hosts have no executable metadata in their endpoint descriptor.
	if runtime.GOOS == "linux" {
		desc := oldClient.desc
		desc.Executable = nil
		if err := WriteEndpointDescriptor(filepath.Join(root, "hosts", previous.CurrentHost+".json"), desc); err != nil {
			t.Fatal(err)
		}
	}
	upgraded := NewManager(root, newBin, "")
	defer upgraded.Close()
	if _, ptr, err := upgraded.ConnectExisting(ctx); err != nil || ptr != previous {
		t.Fatalf("ConnectExisting upgraded the host: %+v %v", ptr, err)
	}
	router, err := upgraded.Router(ctx)
	if err != nil {
		t.Fatal(err)
	}
	newClient, current, err := upgraded.ConnectActive(ctx)
	if err != nil || current.CurrentHost == previous.CurrentHost || current.Generation != previous.Generation+1 {
		t.Fatalf("new binary was not activated exactly once: %+v %v", current, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(newClient.desc.PID, syscall.SIGTERM) })
	oldHost, err := registry.Host(previous.CurrentHost)
	if err != nil || oldHost.State != sessioncoord.HostStateDraining {
		t.Fatalf("old host %+v: %v", oldHost, err)
	}
	newRef, err := router.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh", OperationID: "post-upgrade"})
	if err != nil || newRef.HostInstanceID != current.CurrentHost {
		t.Fatalf("new session routed to the wrong host: %+v %v", newRef, err)
	}
	defer router.Close(ctx, newRef.SessionID)
	if state, err := router.Observe(ctx, oldRef.SessionID); err != nil || state.ProcessID != oldRef.ProcessID || state.PID != oldRef.PID {
		t.Fatalf("old session process changed: %+v %v", state, err)
	}
	if err := router.WriteInput(ctx, target, 0, []byte("printf 'old-%s\\n' pane-alive\n")); err != nil {
		t.Fatal(err)
	}
	awaitPaneText(t, ctx, router, target, "old-pane-alive")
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
	returned, rollback, err := aliasManager.ConnectActive(ctx)
	if err != nil || returned.desc.PID != oldClient.desc.PID || rollback.CurrentHost != previous.CurrentHost || rollback.Generation != current.Generation+1 {
		t.Fatalf("live draining binary was not reactivated: %+v %v", rollback, err)
	}
	if records, err := registry.ListHosts(); err != nil || len(records) != 2 {
		t.Fatalf("reactivation spawned another host: %v %v", records, err)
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

func TestManagerRetiresOnlyIdleHostsBeforeReplacement(t *testing.T) {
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
	managers := []*Manager{NewManager(root, bin, "")}
	for range 3 {
		path := filepath.Join(t.TempDir(), "roami-term")
		if err := os.Link(bin, path); err != nil {
			t.Fatal(err)
		}
		managers = append(managers, NewManager(root, path, ""))
	}
	var pointers []sessioncoord.HostPointer
	var drainingSession string
	for i, manager := range managers[:3] {
		defer manager.Close()
		cli, ptr, err := manager.ConnectActive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		pointers = append(pointers, ptr)
		t.Cleanup(func() { stopFixtureHost(cli.desc.PID) })
		switch i {
		case 0:
			ref, err := cli.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh", Args: []string{"-c", "exit 0"}})
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				state, err := cli.Observe(ctx, ref.SessionID)
				if err == nil && state.Status == sessionbackend.StatusExited {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("fixture session did not exit: %+v %v", state, err)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if _, _, err := registry.AdmitCreate("pending", "digest", ptr.CurrentHost, ptr.Generation); err != nil {
				t.Fatal(err)
			}
		case 1:
			ref, err := cli.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh"})
			if err != nil {
				t.Fatal(err)
			}
			drainingSession = ref.SessionID
			defer cli.Close(ctx, ref.SessionID)
		}
	}
	last := managers[3]
	defer last.Close()
	router, err := last.Router(ctx)
	if err != nil {
		t.Fatalf("router unavailable while both draining hosts were busy: %v", err)
	}
	if state, err := router.Observe(ctx, drainingSession); err != nil || state.Status != sessionbackend.StatusAlive {
		t.Fatalf("existing session on draining host unavailable: %+v %v", state, err)
	}
	ref, err := router.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh"})
	if err != nil || ref.HostInstanceID != pointers[2].CurrentHost {
		t.Fatalf("create did not use the active host at capacity: %+v %v", ref, err)
	}
	if err := router.Close(ctx, ref.SessionID); err != nil {
		t.Fatal(err)
	}
	if records, err := registry.ListHosts(); err != nil || len(records) != 3 {
		t.Fatalf("capacity check spawned another host: %v %v", records, err)
	}
	if err := registry.CompleteOperation("pending", "", "fixture"); err != nil {
		t.Fatal(err)
	}
	cli, ptr, err := last.ConnectActive(ctx)
	if err != nil || ptr.Generation != pointers[2].Generation+1 {
		t.Fatalf("replacement did not use the free slot: %+v %v", ptr, err)
	}
	t.Cleanup(func() { stopFixtureHost(cli.desc.PID) })
	deadline := time.Now().Add(2 * time.Second)
	for {
		host, err := registry.Host(pointers[0].CurrentHost)
		if err != nil {
			t.Fatal(err)
		}
		if host.State == sessioncoord.HostStateRetired {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("idle host remained in %s", host.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if host, err := registry.Host(pointers[1].CurrentHost); err != nil || host.State != sessioncoord.HostStateDraining || syscall.Kill(host.PID, 0) != nil {
		t.Fatalf("live draining host was disturbed: %+v %v", host, err)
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
	_ = syscall.Kill(pid, syscall.SIGTERM)
}
