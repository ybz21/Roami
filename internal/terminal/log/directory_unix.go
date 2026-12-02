//go:build linux || darwin

package terminallog

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func setFileTimes(f *os.File, mtime time.Time) error {
	t := unix.NsecToTimeval(mtime.UnixNano())
	return unix.Futimes(int(f.Fd()), []unix.Timeval{t, t})
}
