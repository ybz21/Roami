//go:build linux

package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ProcessIdentity returns a PID-reuse-safe start-time token from /proc/<pid>/stat.
func (UnixBackend) ProcessIdentity(pid int) (string, error) {
	_, fields, err := readProcessStat(pid)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("linux:%d:%s", pid, fields[19]), nil
}

func readProcessStat(pid int) (string, []string, error) {
	if pid < 1 {
		return "", nil, fmt.Errorf("terminal: invalid pid %d", pid)
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", nil, err
	}
	line := string(raw)
	start, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if start < 0 || end <= start {
		return "", nil, fmt.Errorf("terminal: malformed /proc/%d/stat", pid)
	}
	fields := strings.Fields(line[end+1:])
	if len(fields) < 20 {
		return "", nil, fmt.Errorf("terminal: incomplete /proc/%d/stat", pid)
	}
	return line[start+1 : end], fields, nil
}

// HasForegroundApplication requires a live non-shell foreground process on the pane's tty.
func HasForegroundApplication(pid int, identity string) bool {
	_, root, err := readProcessStat(pid)
	if err != nil || identity != fmt.Sprintf("linux:%d:%s", pid, root[19]) || root[4] == "0" {
		return false
	}
	foregroundPID, err := strconv.Atoi(root[5])
	if err != nil || foregroundPID <= 1 {
		return false
	}
	name, foreground, err := readProcessStat(foregroundPID)
	if err != nil || foreground[2] != root[5] || foreground[3] != root[3] || foreground[4] != root[4] || isShellProcess(name) {
		return false
	}
	exe, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(foregroundPID), "exe"))
	return err == nil && !isShellProcess(strings.TrimSuffix(exe, " (deleted)"))
}

// CurrentDir resolves the process's current working directory via /proc/<pid>/cwd.
func (UnixBackend) CurrentDir(pid int) (string, error) {
	if pid < 1 {
		return "", fmt.Errorf("terminal: invalid pid %d", pid)
	}
	return os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd"))
}
