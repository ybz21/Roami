//go:build linux || darwin

package terminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	creackpty "github.com/creack/pty"
	"github.com/ybz21/Roami/internal/terminal/ttyraw"
)

// UnixBackend implements TerminalBackend using system PTYs via creack/pty.
type UnixBackend struct {
	memory *paneMemoryGuard
}

func (b UnixBackend) Capabilities() Capabilities {
	return Capabilities{
		MemoryLimit:    b.memory.available(),
		Pause:          runtime.GOOS == "linux",
		ProcessInspect: true,
		CurrentDir:     runtime.GOOS == "linux",
		Signals:        true,
	}
}

func (b UnixBackend) Start(ctx context.Context, spec LaunchSpec) (Terminal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	exe := spec.Exe
	args := append([]string(nil), spec.Args...)
	if exe == "" {
		exe = DefaultShell()
		if spec.LoginShell && len(args) == 0 {
			args = []string{"-l"}
		}
	}
	env := ensureUTF8Locale(mergeEnv(os.Environ(), spec.Env))
	env = slices.DeleteFunc(env, func(entry string) bool {
		return strings.HasPrefix(entry, "TMUX=") || strings.HasPrefix(entry, "TMUX_PANE=")
	})
	newCommand := func() *exec.Cmd {
		cmd := exec.Command(exe, args...)
		cmd.Dir = spec.Cwd
		cmd.Env = env
		if spec.LoginShell && len(args) == 0 {
			cmd.Args = []string{"-" + filepath.Base(exe)}
		}
		return cmd
	}

	cols, rows := normalizeSize(spec.Cols, spec.Rows)
	cmd, ptmx, scope, err := b.startPTY(ctx, spec.Env, newCommand, &creackpty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, fmt.Errorf("terminal: start unix pty: %w", err)
	}

	t := &unixTerminal{
		ptmx:     ptmx,
		cmd:      cmd,
		pid:      cmd.Process.Pid,
		scope:    scope,
		waitDone: make(chan struct{}),
	}
	go t.reap()
	return t, nil
}

type unixTerminal struct {
	ptmx  *os.File
	cmd   *exec.Cmd
	pid   int
	scope paneScope

	stopMu sync.Mutex
	mu     sync.Mutex
	closed bool

	waitDone chan struct{}
	exit     ExitResult
	waitErr  error
}

type paneScope interface {
	Stop(context.Context, time.Duration) error
	ReleaseIfEmpty() bool
	Close()
}

func (t *unixTerminal) reap() {
	t.reapProcess()
	if t.scope != nil {
		t.releaseEmptyScope()
	}
}

func (t *unixTerminal) reapProcess() {
	defer close(t.waitDone)
	err := t.cmd.Wait()
	if err == nil {
		t.exit = ExitResult{Exited: true, ExitCode: 0}
		return
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		ws, ok := exitErr.Sys().(syscall.WaitStatus)
		if ok && ws.Signaled() {
			t.exit = ExitResult{Exited: true, ExitCode: 128 + int(ws.Signal()), Signal: ws.Signal().String()}
			return
		}
		t.exit = ExitResult{Exited: true, ExitCode: exitErr.ExitCode()}
		return
	}
	t.exit = ExitResult{Unknown: true, Reason: err.Error()}
	t.waitErr = err
}

func (t *unixTerminal) releaseEmptyScope() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		t.stopMu.Lock()
		released := t.closed || t.scope.ReleaseIfEmpty()
		t.stopMu.Unlock()
		if released {
			return
		}
		<-ticker.C
	}
}

func (t *unixTerminal) PID() int { return t.pid }

func (t *unixTerminal) LineDiscipline() (LineDisciplineState, bool) {
	t.mu.Lock()
	closed := t.closed
	ptmx := t.ptmx
	t.mu.Unlock()
	if closed || ptmx == nil {
		return LineDisciplineState{}, false
	}
	ld, ok := ttyraw.ReadLineDiscipline(ptmx.Fd())
	if !ok {
		return LineDisciplineState{}, false
	}
	return LineDisciplineState{
		Signals:   ld.Signals,
		Canonical: ld.Canonical,
		IntrChar:  ld.IntrChar,
		SuspChar:  ld.SuspChar,
	}, true
}

func (t *unixTerminal) ForegroundPgrp() (int, bool) {
	t.mu.Lock()
	closed := t.closed
	ptmx := t.ptmx
	t.mu.Unlock()
	if closed || ptmx == nil {
		return 0, false
	}
	return ttyraw.ForegroundPgrp(ptmx.Fd())
}

func (t *unixTerminal) Read(p []byte) (int, error) {
	n, err := t.ptmx.Read(p)
	if err != nil {
		// Linux returns EIO on the master fd once the slave side closes.
		if errors.Is(err, syscall.EIO) {
			return n, io.EOF
		}
		return n, err
	}
	return n, nil
}

func (t *unixTerminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return 0, ErrClosed
	}
	return t.ptmx.Write(p)
}

func (t *unixTerminal) Resize(cols, rows uint16) error {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return ErrClosed
	}
	cols, rows = normalizeSize(cols, rows)
	return creackpty.Setsize(t.ptmx, &creackpty.Winsize{Cols: cols, Rows: rows})
}

func (t *unixTerminal) Terminate(ctx context.Context, grace time.Duration) error {
	t.stopMu.Lock()
	defer t.stopMu.Unlock()
	if t.closed {
		return nil
	}
	if grace <= 0 {
		grace = 2 * time.Second
	}
	if t.scope != nil {
		return t.scope.Stop(ctx, grace)
	}
	// creack/pty starts the child with Setsid, so -pid targets its entire session process group.
	_ = syscall.Kill(-t.pid, syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-t.waitDone:
	case <-timer.C:
	case <-ctx.Done():
	}
	// Ensure any remaining background children in the process group are also terminated.
	if syscall.Kill(-t.pid, 0) == nil {
		_ = syscall.Kill(-t.pid, syscall.SIGKILL)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if syscall.Kill(-t.pid, 0) != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	select {
	case <-t.waitDone:
		return nil
	case <-time.After(2 * time.Second):
		return fmt.Errorf("terminal: process %d did not exit after SIGKILL", t.pid)
	}
}

func (t *unixTerminal) Wait() (ExitResult, error) {
	<-t.waitDone
	return t.exit, t.waitErr
}

func (t *unixTerminal) Close() error {
	t.stopMu.Lock()
	defer t.stopMu.Unlock()
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.mu.Unlock()
	if t.scope != nil {
		t.scope.Close()
	}
	return t.ptmx.Close()
}
