package sessionipc

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type hostExecutable struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedNS int64  `json:"modifiedNs"`
}

func executableIdentity(path string) *hostExecutable {
	if path == "" {
		return nil
	}
	if filepath.Base(path) == path {
		var err error
		path, err = exec.LookPath(path)
		if err != nil {
			return nil
		}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return nil
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil
	}
	return &hostExecutable{Path: resolved, Size: info.Size(), ModifiedNS: info.ModTime().UnixNano()}
}

func (want *hostExecutable) matches(desc EndpointDescriptor) bool {
	if want == nil {
		return true
	}
	// The kernel exposes the running inode even after an in-place binary upgrade.
	if runtime.GOOS == "linux" && desc.PID > 1 {
		procExe := filepath.Join("/proc", strconv.Itoa(desc.PID), "exe")
		if path, err := os.Readlink(procExe); err == nil {
			if strings.TrimSuffix(path, " (deleted)") != want.Path {
				return false
			}
			running, oldErr := os.Stat(procExe)
			desired, newErr := os.Stat(want.Path)
			return oldErr == nil && newErr == nil && os.SameFile(running, desired)
		}
	}
	return desc.Executable != nil && *want == *desc.Executable
}
