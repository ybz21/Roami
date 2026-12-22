//go:build !linux

package hostmonitor

import "fmt"

func executeProcessAction(pid int, action string, _ uint64) (ProcessActionResult, error) {
	return ProcessActionResult{PID: pid, Action: action, OK: false}, fmt.Errorf("process actions are only supported on Linux")
}

func executeCleanOrphans(_ string, apply bool) (CleanOrphansResult, error) {
	return CleanOrphansResult{Applied: apply}, nil
}
