// Package terminal provides the cross-platform PTY and process boundary used by roami-term.
package terminal

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var (
	ErrUnsupported = errors.New("terminal: operation unsupported on this platform")
	ErrClosed      = errors.New("terminal: already closed")
)

const (
	DefaultCols uint16 = 100
	DefaultRows uint16 = 30
	MinCols     uint16 = 20
	MinRows     uint16 = 6
)

// LaunchSpec describes a process to start attached to a fresh PTY/ConPTY.
type LaunchSpec struct {
	Exe        string
	Args       []string
	Cwd        string
	Env        []string
	Cols       uint16
	Rows       uint16
	LoginShell bool
}

// ExitResult distinguishes confirmed process exit from unknown observation failures.
type ExitResult struct {
	Exited   bool
	ExitCode int
	Signal   string
	Unknown  bool
	Reason   string
}

// Capabilities reports optional platform features so callers avoid runtime.GOOS branching.
type Capabilities struct {
	MemoryLimit    bool
	Pause          bool
	ProcessInspect bool
	CurrentDir     bool
	Signals        bool
}

// TerminalBackend is the core cross-platform PTY factory implemented identically on Linux, macOS, and Windows.
type TerminalBackend interface {
	Start(ctx context.Context, spec LaunchSpec) (Terminal, error)
	Capabilities() Capabilities
}

// NewBackend returns the native TerminalBackend for the current operating system.
func NewBackend() TerminalBackend { return newBackend(nil) }

// NewBackendWithMemoryGuard supplies the configured limits when a native pane starts.
func NewBackendWithMemoryGuard(value func(string) string) TerminalBackend {
	return newBackend(value)
}

// Terminal is a running process bound to a platform PTY/ConPTY.
type Terminal interface {
	io.ReadWriteCloser
	PID() int
	Resize(cols, rows uint16) error
	Terminate(ctx context.Context, grace time.Duration) error
	Wait() (ExitResult, error)
}

// ProcessInspector provides OS-level process identity and working directory probes.
type ProcessInspector interface {
	ProcessIdentity(pid int) (string, error)
	CurrentDir(pid int) (string, error)
}

// ResourceGuard optionally enforces and reads per-pane memory limits (cgroup on Linux, Job on Windows).
type ResourceGuard interface {
	ApplyMemoryLimit(limitBytes int64) error
	MemoryUsage() (currentBytes, peakBytes int64, oomKills int64, ok bool)
}

// PauseController optionally freezes and resumes a pane's process group.
type PauseController interface {
	SetPaused(paused bool) error
}

// LineDisciplineState reports live PTY line-discipline flags relevant to signal handling.
type LineDisciplineState struct {
	Signals   bool
	Canonical bool
	IntrChar  byte
	SuspChar  byte
}

// LineDisciplineInspector optionally inspects a running PTY's live line discipline and foreground process group.
type LineDisciplineInspector interface {
	LineDiscipline() (LineDisciplineState, bool)
	ForegroundPgrp() (int, bool)
}

// DefaultShell returns the platform's preferred interactive shell executable.
func DefaultShell() string {
	if runtime.GOOS == "windows" {
		return "pwsh.exe"
	}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		return sh
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/bash"
}

func isShellProcess(name string) bool {
	name = strings.TrimPrefix(filepath.Base(name), "-")
	if name == filepath.Base(DefaultShell()) {
		return true
	}
	switch name {
	case "sh", "bash", "dash", "zsh", "fish", "ash", "ksh", "mksh", "csh", "tcsh", "nu", "elvish", "xonsh", "pwsh":
		return true
	}
	return false
}

func normalizeSize(cols, rows uint16) (uint16, uint16) {
	if cols == 0 {
		cols = DefaultCols
	}
	if rows == 0 {
		rows = DefaultRows
	}
	if cols < MinCols {
		cols = MinCols
	}
	if rows < MinRows {
		rows = MinRows
	}
	return cols, rows
}

// FilterInheritedEnv removes caller state before starting a host or pane.
func FilterInheritedEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		switch key {
		case "TMUX", "TMUX_PANE",
			"NO_COLOR", "TTMUX_NO_COLOR", "CI", "CODEX_CI",
			"CODEX_SESSION_ID", "CODEX_THREAD_ID", "CODEX_TOOL_CALL_ID", "CODEX_MANAGED_BY_NPM",
			"CODEX_MANAGED_PACKAGE_ROOT", "CODEX_VERSION", "CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS",
			"CODEX_SANDBOX", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "ROAMI_SESSION", "ROAMI_PANE",
			"ROAMI_SESSION_LABEL", "ROAMI_AGENT_KIND", "ROAMI_AGENT_CALLER_ROLE", "ROAMI_SWARM_ID", "ROAMI_MEMBER_ID",
			"ROAMI_TERM_BIN", "ROAMI_SESSIOND_BIN":
			continue
		case "TERM":
			if value == "" || value == "dumb" {
				continue
			}
		case "COLORTERM":
			if value == "" {
				continue
			}
		case "FORCE_COLOR":
			if value == "0" || strings.EqualFold(value, "false") {
				continue
			}
		case "CLICOLOR":
			if value == "0" {
				continue
			}
		}
		out = append(out, entry)
	}
	return out
}

// HostEnvironment supplies the same terminal defaults as a pane without overrides.
func HostEnvironment(env []string) []string { return mergeEnv(env, nil) }

func mergeEnv(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra)+2)
	index := make(map[string]int, len(base)+len(extra))
	put := func(kv string) {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return
		}
		switch strings.ToUpper(k) {
		case "TMUX", "TMUX_PANE":
			return
		}
		key := k
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(k)
		}
		if pos, exists := index[key]; exists {
			out[pos] = kv
			return
		}
		index[key] = len(out)
		out = append(out, kv)
	}
	for _, kv := range FilterInheritedEnv(base) {
		put(kv)
	}
	// Set COLORTERM before applying overrides so an explicit empty value survives.
	if _, ok := index["COLORTERM"]; !ok {
		put("COLORTERM=truecolor")
	}
	for _, kv := range extra {
		put(kv)
	}
	if _, ok := index["TERM"]; !ok {
		put("TERM=xterm-256color")
	} else {
		_, value, _ := strings.Cut(out[index["TERM"]], "=")
		if value == "" || value == "dumb" {
			put("TERM=xterm-256color")
		}
	}
	return out
}

func ensureUTF8Locale(env []string) []string {
	get := func(k string) string {
		prefix := k + "="
		for i := len(env) - 1; i >= 0; i-- {
			if strings.HasPrefix(env[i], prefix) {
				return env[i][len(prefix):]
			}
		}
		return ""
	}
	eff := get("LC_ALL")
	if eff == "" {
		eff = get("LC_CTYPE")
	}
	if eff == "" {
		eff = get("LANG")
	}
	upper := strings.ToUpper(eff)
	if strings.Contains(upper, "UTF-8") || strings.Contains(upper, "UTF8") {
		return env
	}
	return append(env, "LC_ALL=C.UTF-8")
}
