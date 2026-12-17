//go:build windows

package sessionipc

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// SpawnDetached launches roami-term detached from the caller's console/process group.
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
	cmd.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	return cmd.Start()
}
