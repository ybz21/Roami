package mcode

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func InteractiveProcess(pid int) bool {
	if !MatchesProcess(ProcessArgv(pid)) {
		return false
	}
	fds := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	input, err := os.Readlink(filepath.Join(fds, "0"))
	output, outputErr := os.Readlink(filepath.Join(fds, "1"))
	if err != nil || outputErr != nil || input != output || !strings.HasPrefix(input, "/dev/pts/") {
		return false
	}
	if _, err := strconv.Atoi(strings.TrimPrefix(input, "/dev/pts/")); err != nil {
		return false
	}
	fd, err := unix.Open(filepath.Join(fds, "0"), unix.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	term, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	return err == nil && term.Lflag&(unix.ICANON|unix.ECHO) == 0
}
