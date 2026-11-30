//go:build linux || darwin

package agentstartup

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func openAntigravityAuthorization(path string, target io.Writer) (func(), error) {
	path += ".auth"
	if err := unix.Mkfifo(path, 0600); err != nil {
		return nil, err
	}
	fifo, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	go func() { _, _ = io.Copy(target, fifo) }()
	return func() {
		_ = os.Remove(path)
		_ = fifo.Close()
	}, nil
}

// Authorization bytes go to the attempt's child PTY. A late frame cannot
// become input to the outer shell or to a subsequent attempt.
func WriteAntigravityAuthorization(path string, expected Outcome, data []byte) error {
	outcome, err := ReadOutcome(path)
	if err != nil || !outcome.AcceptsStartupInput() || outcome != expected {
		return os.ErrClosed
	}
	fd, err := unix.Open(path+".auth", unix.O_WRONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return os.ErrInvalid
	}
	n, err := unix.Write(fd, data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
