package terminallog

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func moveLog(from *logDirectory, src string, to *logDirectory, dst string) error {
	return unix.Renameat2(int(from.handle.Fd()), src, int(to.handle.Fd()), dst, unix.RENAME_NOREPLACE)
}

const pruneSupported = true

func openForPrune(d *logDirectory, name string) (*os.File, error) {
	return d.OpenFile(name, os.O_RDWR|unix.O_NONBLOCK, 0)
}

// A write lease proves the inode has no other fd, including invisible legacy writers.
func acquirePruneLease(f *os.File) (bool, error) {
	return acquireLogLease(f, unix.F_WRLCK)
}

// By default, Linux assigns an async lease to the process on acquisition.
type leaseSignalOwner struct {
	kind int32
	tid  int32
}

const leaseOwnerThread = 0 // Linux F_OWNER_TID

var leaseSignalThread = sync.OnceValues(func() (int32, error) {
	type result struct {
		tid int32
		err error
	}
	ready := make(chan result)
	go func() {
		runtime.LockOSThread()
		var mask unix.Sigset_t
		mask.Val[0] = 1 << (unix.SIGIO - 1)
		err := unix.PthreadSigmask(unix.SIG_BLOCK, &mask, nil)
		ready <- result{int32(unix.Gettid()), err}
		if err == nil {
			// Keep the blocked thread dedicated to lease notifications.
			select {}
		}
	}()
	thread := <-ready
	return thread.tid, thread.err
})

func acquireLogLease(f *os.File, kind int) (bool, error) {
	tid, err := leaseSignalThread()
	if err != nil {
		return false, err
	}
	// The kernel preserves an explicit owner through F_SETLEASE.
	owner := leaseSignalOwner{leaseOwnerThread, tid}
	if _, _, errno := unix.Syscall(unix.SYS_FCNTL, f.Fd(), unix.F_SETOWN_EX, uintptr(unsafe.Pointer(&owner))); errno != 0 {
		return false, errno
	}
	_, err = unix.FcntlInt(f.Fd(), unix.F_SETLEASE, kind)
	if errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	return err == nil, err
}

func pruneLeaseIntact(f *os.File) bool {
	return logLeaseIntact(f, unix.F_WRLCK)
}

func logLeaseIntact(f *os.File, expected int) bool {
	kind, err := unix.FcntlInt(f.Fd(), unix.F_GETLEASE, 0)
	return err == nil && kind == expected
}

func releasePruneLease(f *os.File) {
	if _, err := unix.FcntlInt(f.Fd(), unix.F_SETLEASE, unix.F_UNLCK); err != nil {
		_ = f.Close()
	}
}

func pruneLinksMatch(st os.FileInfo, want int) bool {
	native, ok := st.Sys().(*syscall.Stat_t)
	return ok && uint64(native.Nlink) == uint64(want)
}

func discardRotatedLog(stage *stagedLogs, name string) error {
	info, err := stage.Lstat(name)
	if err != nil {
		return err
	}
	f, err := stage.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if !pruneLinksMatch(info, 1) {
		return fmt.Errorf("terminal log has other links")
	}
	if available, err := acquireLogLease(f, unix.F_RDLCK); err != nil {
		return err
	} else if !available {
		return fmt.Errorf("terminal log still has a writer")
	}
	defer releasePruneLease(f)
	if !logLeaseIntact(f, unix.F_RDLCK) {
		return fmt.Errorf("terminal log lease was interrupted")
	}
	return stage.Remove(name)
}
