//go:build linux || darwin

package terminal

import (
	"bytes"
	"context"
	"io"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestUnixTerminalContract(t *testing.T) {
	for k, v := range map[string]string{
		"NO_COLOR": "1", "TTMUX_NO_COLOR": "1", "CI": "1", "CODEX_CI": "1", "FORCE_COLOR": "0", "CLICOLOR": "0", "TERM": "dumb", "COLORTERM": "",
	} {
		t.Setenv(k, v)
	}
	b := NewBackend()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	term, err := b.Start(ctx, LaunchSpec{
		Exe:  "/bin/sh",
		Cwd:  dir,
		Env:  []string{"ROAMI_TEST_ENV=你好跨端"},
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer term.Close()

	if term.PID() <= 0 {
		t.Fatalf("expected positive PID, got %d", term.PID())
	}

	if insp, ok := b.(ProcessInspector); ok {
		id, err := insp.ProcessIdentity(term.PID())
		if err != nil || id == "" {
			t.Fatalf("ProcessIdentity failed: id=%q err=%v", id, err)
		}
		if runtime.GOOS == "linux" {
			gotDir, err := insp.CurrentDir(term.PID())
			if err != nil || gotDir != dir {
				t.Fatalf("CurrentDir = %q (err=%v), want %q", gotDir, err, dir)
			}
		}
	}

	var out bytes.Buffer
	doneRead := make(chan struct{})
	go func() {
		defer close(doneRead)
		_, _ = io.Copy(&out, term)
	}()

	if err := term.Resize(132, 32); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}
	cmds := `test -t 0 && echo IS_TTY; stty size; echo ENV=$ROAMI_TEST_ENV
printf 'COLOR_ENV=%s/%s\nCOLOR_FLAGS=%s/%s/%s/%s/%s/%s\n' "$TERM" "$COLORTERM" "${NO_COLOR-unset}" "${TTMUX_NO_COLOR-unset}" "${CI-unset}" "${CODEX_CI-unset}" "${FORCE_COLOR-unset}" "${CLICOLOR-unset}"
exit 7
`
	if _, err := term.Write([]byte(cmds)); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	res, err := term.Wait()
	if err != nil {
		t.Fatalf("Wait error: %v", err)
	}
	if !res.Exited || res.ExitCode != 7 || res.Unknown {
		t.Fatalf("Wait result = %+v, want exit code 7", res)
	}

	select {
	case <-doneRead:
	case <-time.After(3 * time.Second):
		t.Fatalf("output did not drain to EOF after process exit; got %q", out.String())
	}

	got := out.String()
	for _, want := range []string{"IS_TTY", "32 132", "ENV=你好跨端", "COLOR_ENV=xterm-256color/truecolor", "COLOR_FLAGS=unset/unset/unset/unset/unset/unset"} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q; full output:\n%s", want, got)
		}
	}

	// Idempotent Close.
	if err := term.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := term.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
}

func TestUnixTerminalTerminateProcessGroup(t *testing.T) {
	b := NewBackend()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	term, err := b.Start(ctx, LaunchSpec{
		Exe:  "/bin/sh",
		Args: []string{"-c", "sleep 30 & wait"},
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer term.Close()

	time.Sleep(100 * time.Millisecond)
	if err := term.Terminate(ctx, 200*time.Millisecond); err != nil {
		t.Fatalf("Terminate failed: %v", err)
	}
	res, err := term.Wait()
	if err != nil {
		t.Fatalf("Wait failed: %v", err)
	}
	if !res.Exited {
		t.Fatalf("expected Exited=true, got %+v", res)
	}
	// Verify main process group is gone.
	if err := syscall.Kill(-term.PID(), 0); err == nil {
		t.Fatalf("process group -%d still alive after Terminate", term.PID())
	}
}

func TestUnixTerminalLineDisciplineInspector(t *testing.T) {
	b := NewBackend()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	term, err := b.Start(ctx, LaunchSpec{
		Exe:  "/bin/sh",
		Args: []string{"-c", "echo COOKED; read -r _; stty raw -isig -icanon; echo RAW; dd bs=1 count=1 2>/dev/null >/dev/null"},
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer term.Close()

	inspector, ok := term.(LineDisciplineInspector)
	if !ok {
		t.Fatalf("unixTerminal must implement LineDisciplineInspector")
	}

	var out bytes.Buffer
	outCh := make(chan string, 8)
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				out.Write(buf[:n])
				select {
				case outCh <- out.String():
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()

	waitFor := func(substr string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case got := <-outCh:
				if strings.Contains(got, substr) {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %q", substr)
			}
		}
	}

	waitFor("COOKED")
	ld, ok := inspector.LineDiscipline()
	if !ok || !ld.Signals || !ld.Canonical || ld.IntrChar == 0 || ld.SuspChar == 0 {
		t.Fatalf("cooked line discipline = %+v (ok=%v), want ISIG+ICANON", ld, ok)
	}
	if pgrp, ok := inspector.ForegroundPgrp(); !ok || pgrp <= 0 {
		t.Fatalf("ForegroundPgrp = %d (ok=%v), want positive pgrp", pgrp, ok)
	}

	if _, err := io.WriteString(term, "\n"); err != nil {
		t.Fatal(err)
	}
	waitFor("RAW")
	ld, ok = inspector.LineDiscipline()
	if !ok || ld.Signals || ld.Canonical {
		t.Fatalf("raw line discipline = %+v (ok=%v), want -isig -icanon", ld, ok)
	}

	_, _ = term.Write([]byte("x"))
	_, _ = term.Wait()
}
