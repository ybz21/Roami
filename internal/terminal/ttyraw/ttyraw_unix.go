//go:build !windows

// Package ttyraw provides cross-platform local terminal raw mode and resize notifications.
package ttyraw

import (
	"context"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

func IsTerminal(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), ioctlReadTermios)
	return err == nil
}

// RawGuard owns raw-mode state for one terminal descriptor and supports suspend/resume cycles.
type RawGuard struct {
	fd     int
	old    unix.Termios
	raw    unix.Termios
	mu     sync.Mutex
	active bool
}

func EnterRaw(fd uintptr) (*RawGuard, error) {
	oldState, err := unix.IoctlGetTermios(int(fd), ioctlReadTermios)
	if err != nil {
		return nil, err
	}
	raw := *oldState
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0

	if err := unix.IoctlSetTermios(int(fd), ioctlWriteTermios, &raw); err != nil {
		return nil, err
	}
	return &RawGuard{fd: int(fd), old: *oldState, raw: raw, active: true}, nil
}

func (g *RawGuard) Suspend() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.active {
		return
	}
	old := g.old
	_ = unix.IoctlSetTermios(g.fd, ioctlWriteTermios, &old)
	g.active = false
}

func (g *RawGuard) Resume() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active {
		return nil
	}
	raw := g.raw
	if err := unix.IoctlSetTermios(g.fd, ioctlWriteTermios, &raw); err != nil {
		return err
	}
	g.active = true
	return nil
}

func (g *RawGuard) Restore() {
	g.Suspend()
}

func MakeRaw(fd uintptr) (func(), error) {
	guard, err := EnterRaw(fd)
	if err != nil {
		return func() {}, err
	}
	return guard.Restore, nil
}

func ReadLineDiscipline(fd uintptr) (LineDiscipline, bool) {
	state, err := unix.IoctlGetTermios(int(fd), ioctlReadTermios)
	if err != nil {
		return LineDiscipline{}, false
	}
	return LineDiscipline{
		Signals:   state.Lflag&unix.ISIG != 0,
		Canonical: state.Lflag&unix.ICANON != 0,
		IntrChar:  state.Cc[unix.VINTR],
		SuspChar:  state.Cc[unix.VSUSP],
	}, true
}

func ForegroundPgrp(fd uintptr) (int, bool) {
	pgrp, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
	if err != nil || pgrp <= 0 {
		return 0, false
	}
	return pgrp, true
}

func Size(fd uintptr) (cols, rows uint16, err error) {
	ws, err := unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ)
	if err != nil {
		return 0, 0, err
	}
	return ws.Col, ws.Row, nil
}

func WatchResize(ctx context.Context, fd uintptr, onResize func(cols, rows uint16)) {
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGWINCH)
	defer signal.Stop(sigCh)

	var lastCols, lastRows uint16
	for {
		select {
		case <-ctx.Done():
			return
		case <-sigCh:
			cols, rows, err := Size(fd)
			if err != nil || cols == 0 || rows == 0 {
				continue
			}
			if cols == lastCols && rows == lastRows {
				continue
			}
			lastCols, lastRows = cols, rows
			onResize(cols, rows)
		}
	}
}
