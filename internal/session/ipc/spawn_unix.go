//go:build darwin

package sessionipc

import (
	"os/exec"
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

func hostLaunchSpecs(_ string, binary string, args []string) [][]string {
	return [][]string{append([]string{binary}, args...)}
}

func startDetached(cmd *exec.Cmd) error {
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
