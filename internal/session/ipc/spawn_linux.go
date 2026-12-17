//go:build linux

package sessionipc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// SpawnDetached launches roami-term in its own session so parent exit never kills PTYs.
func SpawnDetached(binary string, args ...string) (int, error) {
	cmd := exec.Command(binary, args...)
	if err := startDetached(cmd); err != nil {
		return 0, err
	}
	go func() { _ = cmd.Wait() }()
	return cmd.Process.Pid, nil
}

// hostLaunchSpecs prefers launching roami-term in its own systemd user scope on Linux so
// a cgroup-wide kill on roami.service (such as systemd-oomd) never takes down live PTYs.
func hostLaunchSpecs(hostID, binary string, args []string) [][]string {
	direct := append([]string{binary}, args...)
	systemdRun, ok := systemdUserScopeBinary()
	if !ok {
		return [][]string{direct}
	}
	unitBase := sanitizeSystemdUnitToken(hostID)
	withOOM := append([]string{
		systemdRun, "--user", "--scope", "--quiet", "--collect",
		"--unit", "roami-term-" + unitBase + ".scope",
		"--property=ManagedOOMPreference=omit",
		"--",
	}, direct...)
	plainScope := append([]string{
		systemdRun, "--user", "--scope", "--quiet", "--collect",
		"--unit", "roami-term-" + unitBase + "-fb.scope",
		"--",
	}, direct...)
	return [][]string{withOOM, plainScope, direct}
}

func systemdUserScopeBinary() (string, bool) {
	if os.Getenv("ROAMI_TERM_NO_SYSTEMD_SCOPE") == "1" {
		return "", false
	}
	systemdRun, err := exec.LookPath("systemd-run")
	if err != nil {
		return "", false
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		if _, err := os.Stat(filepath.Join(xdg, "bus")); err == nil {
			return systemdRun, true
		}
	}
	if _, err := os.Stat(filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "bus")); err == nil {
		return systemdRun, true
	}
	return "", false
}

func sanitizeSystemdUnitToken(value string) string {
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return strconv.Itoa(os.Getpid())
	}
	return out
}

func startDetached(cmd *exec.Cmd) error {
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
