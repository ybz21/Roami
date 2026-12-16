//go:build !windows

package agent

import (
	"os"
	"os/exec"
	"syscall"
)

func attachParentLifetime(cmd *exec.Cmd) (closeParentPipe func(), afterStart func(*os.Process) func(), err error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.ExtraFiles = []*os.File{reader}
	cmd.Args = append(cmd.Args, "--parent-fd", "3")
	closeWriter := func() { _ = writer.Close() }
	bind := func(_ *os.Process) func() {
		_ = reader.Close()
		return func() {}
	}
	return closeWriter, bind, nil
}

func closeChildReaderOnStartFailure(cmd *exec.Cmd) {
	for _, f := range cmd.ExtraFiles {
		_ = f.Close()
	}
}

func signalGracefulStop(proc *os.Process) {
	if proc != nil {
		_ = proc.Signal(syscall.SIGTERM)
	}
}
