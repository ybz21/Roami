//go:build windows

package sessionipc

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// SpawnDetached launches roami-term detached from the caller's console/process group.
func SpawnDetached(binary string, args ...string) (int, error) {
	return spawnDetached(exec.Command(binary, args...))
}

func spawnDetached(cmd *exec.Cmd) (int, error) {
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}
