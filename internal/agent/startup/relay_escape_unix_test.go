//go:build linux || darwin

package agentstartup

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/terminal"
)

func TestAntigravityStartProcess(t *testing.T) {
	t.Parallel()
	if len(os.Args) >= 7 && os.Args[3] == CommandName {
		os.Exit(RunAntigravity(os.Args[4:]))
	}
}

func TestCLIStartForceInterruptsHungCookedChild(t *testing.T) {
	t.Parallel()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	// Ignore both SIGINT and SIGTERM in cooked mode so only relay forced termination can break out.
	cmd := `trap '' INT TERM; echo $$ > ` + strconv.Quote(pidFile) + `; echo READY; while true; do sleep 1; done`
	term, _, path := startCLIProbe(t, cmd)

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				mu.Lock()
				out.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	waitFor := func(cond func() bool, desc string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		mu.Lock()
		got := out.String()
		mu.Unlock()
		t.Fatalf("timed out waiting for %s; output:\n%s", desc, got)
	}

	waitFor(func() bool {
		outcome, found, err := ReadCLIOutcome(path)
		return err == nil && found && outcome.State == "alive"
	}, "CLI handoff")

	waitFor(func() bool {
		raw, err := os.ReadFile(pidFile)
		return err == nil && strings.TrimSpace(string(raw)) != ""
	}, "child pid file")

	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q", string(rawPID))
	}

	// Three Ctrl+C presses over >= 500ms should force-terminate the hung cooked-mode child.
	for i := 0; i < 3; i++ {
		if _, err := term.Write([]byte{0x03}); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			time.Sleep(300 * time.Millisecond)
		}
	}

	checkCLIProbeExit(t, term, 130)

	// Child must be terminated and not left wedged in background.
	waitFor(func() bool {
		return syscall.Kill(childPID, 0) != nil
	}, "hung child process termination")
}

func TestAntigravityStartForceInterruptsHungShutdown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fakeAgy := filepath.Join(dir, "agy")
	pidFile := filepath.Join(dir, "agy.pid")
	// Mimic agy: enter raw mode with ready UI, then on first Ctrl+C restore cooked mode and hang ignoring SIGINT/SIGTERM.
	script := `#!/bin/sh
trap '' INT TERM
echo $$ > ` + strconv.Quote(pidFile) + `
saved=$(stty -g)
stty raw -echo -isig
printf 'Antigravity CLI test\r\n────────────────────\r\n>\r\n────────────────────\r\n? for shortcuts\r\n'
dd bs=1 count=1 2>/dev/null >/dev/null
stty "$saved"
printf '\r\nSHUTTING_DOWN_HUNG\r\n'
while true; do sleep 1; done
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outcomePath := filepath.Join(dir, "outcome")
	observeUntil := time.Now().Add(8 * time.Second)
	term, err := terminal.NewBackend().Start(context.Background(), terminal.LaunchSpec{
		Exe:  exe,
		Cols: 80,
		Rows: 24,
		Args: []string{
			"-test.run=^TestAntigravityStartProcess$", "--",
			CommandName, outcomePath, strconv.FormatInt(observeUntil.UnixMilli(), 10), fakeAgy,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				mu.Lock()
				out.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	waitFor := func(cond func() bool, desc string) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		mu.Lock()
		got := out.String()
		mu.Unlock()
		t.Fatalf("timed out waiting for %s; output:\n%s", desc, got)
	}

	waitFor(func() bool {
		outcome, err := ReadOutcome(outcomePath)
		return err == nil && outcome == Ready
	}, "antigravity Ready handoff")

	// Trigger fake agy to leave raw mode and enter hung cooked-mode shutdown.
	if _, err := term.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	waitFor(func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(out.String(), "SHUTTING_DOWN_HUNG")
	}, "fake agy entering hung cooked shutdown")

	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q", string(rawPID))
	}

	// Spamming Ctrl+C (with an Esc in between, matching the reported freeze) must break out.
	_, _ = term.Write([]byte{0x03})
	time.Sleep(300 * time.Millisecond)
	_, _ = term.Write([]byte{0x1b, 0x03})
	time.Sleep(300 * time.Millisecond)
	_, _ = term.Write([]byte{0x03})

	// Post-handoff forced breakout exits cleanly with 0 (Pending) so launch receipt stays Ready.
	exit := make(chan terminal.ExitResult, 1)
	go func() { result, _ := term.Wait(); exit <- result }()
	select {
	case result := <-exit:
		if !result.Exited || result.ExitCode != 0 {
			mu.Lock()
			got := out.String()
			mu.Unlock()
			t.Fatalf("relay exit = %+v, want status 0; output:\n%s", result, got)
		}
	case <-time.After(5 * time.Second):
		mu.Lock()
		got := out.String()
		mu.Unlock()
		t.Fatalf("relay did not exit; output:\n%s", got)
	}

	if outcome, err := ReadOutcome(outcomePath); err != nil || outcome != Ready {
		t.Fatalf("outcome changed after post-handoff breakout: %v, err=%v", outcome, err)
	}
	waitFor(func() bool {
		return syscall.Kill(childPID, 0) != nil
	}, "hung fake agy termination")
}

func TestCLIStartCtrlZSuspendsAndResumesUnderInteractiveBash(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	outcomePath := filepath.Join(dir, "outcome")
	deadline := time.Now().Add(CLIStartupProbeWait)

	// Launch an interactive bash with job control so PGID != SID for the relay job.
	term, err := terminal.NewBackend().Start(context.Background(), terminal.LaunchSpec{
		Exe:  "/bin/bash",
		Args: []string{"--norc", "--noprofile", "-i"},
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = term.Terminate(context.Background(), 200*time.Millisecond)
		_ = term.Close()
	})

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				mu.Lock()
				out.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	waitOutput := func(substr string) {
		t.Helper()
		limit := time.Now().Add(5 * time.Second)
		for time.Now().Before(limit) {
			mu.Lock()
			ok := strings.Contains(out.String(), substr)
			mu.Unlock()
			if ok {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		mu.Lock()
		got := out.String()
		mu.Unlock()
		t.Fatalf("timed out waiting for %q; output:\n%s", substr, got)
	}

	childCmd := `trap '' INT; echo CHILD_READY; read -r line; echo "RESUMED:$line"`
	launch := "'" + exe + "' -test.run=^TestCLIStartProcess$ -- " +
		CLICommandName + " '" + outcomePath + "' " +
		strconv.FormatInt(deadline.UnixMilli(), 10) + " '" + strings.ReplaceAll(childCmd, "'", `'\''`) + "'\r"
	if _, err := io.WriteString(term, launch); err != nil {
		t.Fatal(err)
	}

	waitOutput("CHILD_READY")
	limit := time.Now().Add(5 * time.Second)
	for time.Now().Before(limit) {
		outcome, found, err := ReadCLIOutcome(outcomePath)
		if err == nil && found && outcome.State == "alive" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Ctrl+Z should suspend the relay job and return control to bash immediately.
	if _, err := term.Write([]byte{0x1a}); err != nil {
		t.Fatal(err)
	}
	waitOutput("Stopped")

	if _, err := io.WriteString(term, "echo SHELL_BACK\r"); err != nil {
		t.Fatal(err)
	}
	waitOutput("SHELL_BACK")

	// Resuming with fg should resume the inner child and forward input again.
	if _, err := io.WriteString(term, "fg\r"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if _, err := io.WriteString(term, "hello-after-fg\r"); err != nil {
		t.Fatal(err)
	}
	waitOutput("RESUMED:hello-after-fg")
}

func TestCLIStartCtrlZThenKillCleansUpHungChild(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	outcomePath := filepath.Join(dir, "outcome")
	pidFile := filepath.Join(dir, "child.pid")
	deadline := time.Now().Add(CLIStartupProbeWait)

	term, err := terminal.NewBackend().Start(context.Background(), terminal.LaunchSpec{
		Exe:  "/bin/bash",
		Args: []string{"--norc", "--noprofile", "-i"},
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = term.Terminate(context.Background(), 200*time.Millisecond)
		_ = term.Close()
	})

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				mu.Lock()
				out.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	waitFor := func(cond func() bool, desc string) {
		t.Helper()
		limit := time.Now().Add(6 * time.Second)
		for time.Now().Before(limit) {
			if cond() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		mu.Lock()
		got := out.String()
		mu.Unlock()
		t.Fatalf("timed out waiting for %s; output:\n%s", desc, got)
	}

	childCmd := `trap '' INT TERM; echo $$ > ` + strconv.Quote(pidFile) + `; echo CHILD_HUNG; while true; do sleep 1; done`
	launch := "'" + exe + "' -test.run=^TestCLIStartProcess$ -- " +
		CLICommandName + " '" + outcomePath + "' " +
		strconv.FormatInt(deadline.UnixMilli(), 10) + " '" + strings.ReplaceAll(childCmd, "'", `'\''`) + "'\r"
	if _, err := io.WriteString(term, launch); err != nil {
		t.Fatal(err)
	}

	waitFor(func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(out.String(), "CHILD_HUNG")
	}, "child ready")
	waitFor(func() bool {
		outcome, found, err := ReadCLIOutcome(outcomePath)
		return err == nil && found && outcome.State == "alive"
	}, "CLI handoff")
	waitFor(func() bool {
		raw, err := os.ReadFile(pidFile)
		return err == nil && strings.TrimSpace(string(raw)) != ""
	}, "child pid")

	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q", string(rawPID))
	}

	// Suspend via Ctrl+Z, then kill the stopped relay job with `kill %1`.
	if _, err := term.Write([]byte{0x1a}); err != nil {
		t.Fatal(err)
	}
	waitFor(func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(out.String(), "Stopped")
	}, "bash Stopped prompt")

	if _, err := io.WriteString(term, "kill %1\r"); err != nil {
		t.Fatal(err)
	}

	waitFor(func() bool {
		return syscall.Kill(childPID, 0) != nil
	}, "hung child terminated after kill %1")
}
