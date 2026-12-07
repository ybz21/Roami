//go:build linux || darwin

package sessionipc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

	polluted := map[string]string{
		"NO_COLOR": "1", "TERM": "dumb", "COLORTERM": "", "CODEX_CI": "1",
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
		for _, entry := range strings.Split(string(env), "\x00") {
			key, _, _ := strings.Cut(entry, "=")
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
	const probe = `printf 'AUTO_%s\nTERM=%s\nCOLORTERM=%s\nNO_COLOR=%s\nCODEX_CI=%s\nCODEX_THREAD_ID=%s\nROAMI_SESSION=%s\n' "$ROAMI_AUTO" "$TERM" "$COLORTERM" "${NO_COLOR-unset}" "${CODEX_CI-unset}" "${CODEX_THREAD_ID-unset}" "$ROAMI_SESSION"`
	if err := router.WriteInput(ctx, target, 0, []byte(probe+"\n")); err != nil {
		t.Fatal(err)
	}
	want := "AUTO_ok\nTERM=xterm-256color\nCOLORTERM=truecolor\nNO_COLOR=unset\nCODEX_CI=unset\nCODEX_THREAD_ID=unset\nROAMI_SESSION=" + ref.SessionID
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
	t.Fatalf("pane capture missing environment %q; got %q", want, captured)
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
