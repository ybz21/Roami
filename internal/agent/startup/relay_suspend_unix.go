//go:build linux || darwin

package agentstartup

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/ybz21/Roami/internal/terminal"
	"github.com/ybz21/Roami/internal/terminal/ttyraw"
	"golang.org/x/sys/unix"
)

// canJobControlSuspend reports whether this relay runs as a child job under a
// job-control shell (PGID != SID) rather than as a session leader.
func canJobControlSuspend() bool {
	pid := os.Getpid()
	sid, err := unix.Getsid(0)
	if err != nil || sid <= 0 || sid == pid {
		return false
	}
	pgid, err := unix.Getpgid(0)
	if err != nil || pgid <= 0 || pgid == sid {
		return false
	}
	return true
}

func isForegroundJob(stdinFD uintptr) bool {
	pgid, err := unix.Getpgid(0)
	if err != nil || pgid <= 0 {
		return false
	}
	fg, ok := ttyraw.ForegroundPgrp(stdinFD)
	return ok && fg == pgid
}

func suspendRelay(ctx context.Context, raw *ttyraw.RawGuard, stdinFD uintptr, term terminal.Terminal, onResize func(cols, rows uint16)) relaySuspendResult {
	if !canJobControlSuspend() {
		return relaySuspendUnhandled
	}
	childPgrp := term.PID()
	if inspector, ok := term.(terminal.LineDisciplineInspector); ok {
		if fg, ok := inspector.ForegroundPgrp(); ok && fg > 0 {
			childPgrp = fg
		}
	}
	if childPgrp > 0 {
		_ = syscall.Kill(-childPgrp, syscall.SIGTSTP)
	}
	raw.Suspend()

	sigCont := make(chan os.Signal, 1)
	signal.Notify(sigCont, syscall.SIGCONT)
	defer signal.Stop(sigCont)

	// Stop the whole foreground job group (wrapper sh + relay) so the parent shell regains control.
	signal.Reset(syscall.SIGTSTP)
	_ = syscall.Kill(0, syscall.SIGTSTP)

	for {
		select {
		case <-sigCont:
		case <-ctx.Done():
			if childPgrp > 0 {
				_ = syscall.Kill(-childPgrp, syscall.SIGCONT)
			}
			return relaySuspendCanceled
		}

		if ctx.Err() != nil {
			if childPgrp > 0 {
				_ = syscall.Kill(-childPgrp, syscall.SIGCONT)
			}
			return relaySuspendCanceled
		}
		// Never touch termios (TCSETS) while resumed in the background (e.g. `kill %1`
		// sends SIGTERM+SIGCONT without fg); doing so would immediately trigger SIGTTOU.
		if !isForegroundJob(stdinFD) {
			continue
		}
		break
	}

	_ = raw.Resume()
	if cols, rows, err := ttyraw.Size(stdinFD); err == nil && cols > 0 && rows > 0 {
		if onResize != nil {
			onResize(cols, rows)
		} else {
			_ = term.Resize(cols, rows)
		}
	}
	if childPgrp > 0 {
		_ = syscall.Kill(-childPgrp, syscall.SIGCONT)
	}
	return relaySuspendResumed
}

func writeTerminalOutput(seq string) {
	if canJobControlSuspend() && !isForegroundJob(os.Stdin.Fd()) {
		return
	}
	_, _ = io.WriteString(os.Stdout, seq)
}
