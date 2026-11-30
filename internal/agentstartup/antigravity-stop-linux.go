//go:build linux

package agentstartup

import "golang.org/x/sys/unix"

func armAntigravityStopProof() bool {
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) == nil
}

// Once the PTY leader has been reaped, descendants that changed process group
// or session are still children of this relay until they exit.
func antigravityChildrenStopped() bool {
	for {
		pid, err := unix.Wait4(-1, nil, unix.WNOHANG|unix.WALL, nil)
		if err == unix.ECHILD {
			return true
		}
		if err == unix.EINTR {
			continue
		}
		if err != nil || pid == 0 {
			return false
		}
	}
}

func disarmAntigravityStopProof() {
	_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0)
}
