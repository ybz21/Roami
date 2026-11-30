package terminallog

import (
	"errors"
	"fmt"
	"os"
	"syscall"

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

func acquireLogLease(f *os.File, kind int) (bool, error) {
	_, err := unix.FcntlInt(f.Fd(), unix.F_SETLEASE, kind)
	if errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// The inode is private now. Disable notifications on this fd without touching process handlers.
	if _, err := unix.FcntlInt(f.Fd(), unix.F_SETOWN, 0); err != nil {
		releasePruneLease(f)
		return false, err
	}
	return true, nil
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
