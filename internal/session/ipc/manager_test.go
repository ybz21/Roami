//go:build linux || darwin

package sessionipc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
)

func TestManagerOnDemandSpawnAndRouter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	bin := filepath.Join(t.TempDir(), "roami-term")
	build := exec.CommandContext(ctx, "go", "build", "-o", bin, "../../../cmd/roami-term")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build roami-term failed: %v\n%s", err, string(out))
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
	t.Cleanup(func() {
		if desc, err := ReadEndpointDescriptor(filepath.Join(root, "hosts", ptr.CurrentHost+".json")); err == nil && desc.PID > 0 {
			_ = syscall.Kill(desc.PID, syscall.SIGKILL)
		}
	})

	ref, err := router.Create(ctx, sessionbackend.CreateSpec{
		Label: "auto-spawned",
		Exe:   "/bin/sh",
		Env:   []string{"ROAMI_AUTO=ok"},
	})
	if err != nil {
		t.Fatalf("Create via router failed: %v", err)
	}
	if err := router.WriteInput(ctx, sessionbackend.Target{SessionID: ref.SessionID}, 0, []byte("echo AUTO_$ROAMI_AUTO\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		capRes, err := router.Capture(ctx, sessionbackend.Target{SessionID: ref.SessionID}, sessionbackend.CaptureOpts{Lines: 20})
		if err == nil && strings.Contains(capRes.Text, "AUTO_ok") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	capRes, _ := router.Capture(ctx, sessionbackend.Target{SessionID: ref.SessionID}, sessionbackend.CaptureOpts{Lines: 20})
	if !strings.Contains(capRes.Text, "AUTO_ok") {
		t.Fatalf("expected AUTO_ok in capture, got %q", capRes.Text)
	}
	_ = cli.Close(ctx, ref.SessionID)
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
	if _, _, err := second.ConnectActive(ctx); !errors.Is(err, ErrTerminalStarting) {
		t.Fatalf("second manager did not see startup in progress: %v", err)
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
