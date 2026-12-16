//go:build windows

package agent

import (
	"os"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

func attachParentLifetime(cmd *exec.Cmd) (closeParentPipe func(), afterStart func(*os.Process) func(), err error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stdin = reader
	cmd.Args = append(cmd.Args, "--parent-stdin")
	closeWriter := func() { _ = writer.Close() }
	bind := func(proc *os.Process) func() {
		_ = reader.Close()
		if proc == nil {
			return func() {}
		}
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return func() {}
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(
			job,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err != nil {
			_ = windows.CloseHandle(job)
			return func() {}
		}
		handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(proc.Pid))
		if err != nil {
			_ = windows.CloseHandle(job)
			return func() {}
		}
		assignErr := windows.AssignProcessToJobObject(job, handle)
		_ = windows.CloseHandle(handle)
		if assignErr != nil {
			_ = windows.CloseHandle(job)
			return func() {}
		}
		return func() { _ = windows.CloseHandle(job) }
	}
	return closeWriter, bind, nil
}

func closeChildReaderOnStartFailure(cmd *exec.Cmd) {
	if f, ok := cmd.Stdin.(*os.File); ok {
		_ = f.Close()
	}
}

func signalGracefulStop(_ *os.Process) {
	// Closing the stdin lifetime pipe triggers Python's clean shutdown; supervisor falls back to Kill().
}
