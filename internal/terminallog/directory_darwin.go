package terminallog

import "golang.org/x/sys/unix"

func moveLog(from *logDirectory, src string, to *logDirectory, dst string) error {
	return unix.RenameatxNp(int(from.handle.Fd()), src, int(to.handle.Fd()), dst, unix.RENAME_EXCL)
}
