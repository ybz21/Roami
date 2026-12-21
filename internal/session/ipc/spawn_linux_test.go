//go:build linux

package sessionipc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func TestSanitizeSystemdUnitToken(t *testing.T) {
	if got := sanitizeSystemdUnitToken("host-123/abc:def"); got != "host-123-abc-def" {
		t.Fatalf("sanitizeSystemdUnitToken = %q", got)
	}
}

func TestHostLaunchSpecsRespectsDisableEnvAndIncludesFallback(t *testing.T) {
	t.Setenv("ROAMI_TERM_NO_SYSTEMD_SCOPE", "1")
	specs := hostLaunchSpecs("host-1", "/usr/bin/roami-term", []string{"--host-id", "host-1"})
	if len(specs) != 1 || !slices.Equal(specs[0], []string{"/usr/bin/roami-term", "--host-id", "host-1"}) {
		t.Fatalf("unexpected specs with scope disabled: %v", specs)
	}

	t.Setenv("ROAMI_TERM_NO_SYSTEMD_SCOPE", "")
	fakeRunDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeRunDir, "bus"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	fakeBinDir := t.TempDir()
	fakeSystemdRun := filepath.Join(fakeBinDir, "systemd-run")
	if err := os.WriteFile(fakeSystemdRun, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", fakeRunDir)
	t.Setenv("PATH", fakeBinDir)

	specs = hostLaunchSpecs("host-42", "/usr/bin/roami-term", []string{"--host-id", "host-42"})
	if len(specs) != 3 {
		t.Fatalf("expected [withOOM, plainScope, direct], got %d specs: %v", len(specs), specs)
	}
	if !slices.Contains(specs[0], "--property=ManagedOOMPreference=omit") {
		t.Fatalf("first candidate missing ManagedOOMPreference=omit: %v", specs[0])
	}
	if !slices.Contains(specs[0], "roami-term-host-42.scope") {
		t.Fatalf("first candidate missing scope unit name: %v", specs[0])
	}
	if slices.Contains(specs[1], "--property=ManagedOOMPreference=omit") {
		t.Fatalf("second fallback candidate should omit ManagedOOMPreference: %v", specs[1])
	}
	if !slices.Equal(specs[2], []string{"/usr/bin/roami-term", "--host-id", "host-42"}) {
		t.Fatalf("final fallback must be direct binary launch: %v", specs[2])
	}
}

func TestStartDetachedBindsTestParentDeathHelper(t *testing.T) {
	if os.Getenv("ROAMI_PDEATHSIG_HELPER") != "1" {
		return
	}
	root := os.Getenv("ROAMI_PDEATHSIG_ROOT")
	termBin := os.Getenv("ROAMI_PDEATHSIG_TERM_BIN")
	pidFile := os.Getenv("ROAMI_PDEATHSIG_PID_FILE")
	t.Setenv("ROAMI_TERM_NO_SYSTEMD_SCOPE", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	mgr := NewManager(root, termBin, "")
	cli, _, err := mgr.ConnectActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Spawn an active pane so the host would normally stay alive on a single SIGTERM.
	if _, err := cli.Create(ctx, sessionbackend.CreateSpec{Label: "pdeath-pane", Exe: "/bin/sh", Args: []string{"-c", "sleep 60"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(cli.desc.PID)), 0600); err != nil {
		t.Fatal(err)
	}
	// Sleep until killed by the parent test.
	time.Sleep(30 * time.Second)
}

func TestTermHostExitsOnParentKill(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	termBin := buildManagerHost(t, ctx)
	root := t.TempDir()
	pidFile := filepath.Join(root, "host.pid")

	parent := exec.Command(os.Args[0], "-test.run=^TestStartDetachedBindsTestParentDeathHelper$")
	parent.Env = append(os.Environ(),
		"ROAMI_PDEATHSIG_HELPER=1",
		"ROAMI_PDEATHSIG_ROOT="+root,
		"ROAMI_PDEATHSIG_TERM_BIN="+termBin,
		"ROAMI_PDEATHSIG_PID_FILE="+pidFile,
	)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if parent.Process != nil {
			_ = parent.Process.Kill()
			_ = parent.Wait()
		}
	}()

	var hostPID int
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidFile); err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw))); parseErr == nil && pid > 0 {
				hostPID = pid
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if hostPID <= 0 {
		t.Fatal("timed out waiting for helper to start roami-term")
	}
	t.Cleanup(func() { stopFixtureHost(hostPID) })

	// Simulate an abrupt test crash (SIGKILL) where t.Cleanup cannot run.
	if err := parent.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = parent.Wait()

	exitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(exitDeadline) {
		if err := syscall.Kill(hostPID, 0); err != nil {
			return
		}
		// In containers/sandboxes where PID 1 does not immediately reap reparented
		// children, an exited process appears as state 'Z' (zombie).
		if raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(hostPID), "stat")); err == nil {
			if idx := strings.LastIndexByte(string(raw), ')'); idx >= 0 {
				fields := strings.Fields(string(raw[idx+1:]))
				if len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X") {
					return
				}
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	stat, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(hostPID), "stat"))
	t.Fatalf("roami-term (pid %d) survived parent SIGKILL as an orphan (stat=%q)", hostPID, strings.TrimSpace(string(stat)))
}
