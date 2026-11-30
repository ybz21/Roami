package terminallog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type inode struct {
	dev uint64
	ino uint64
}

func openLogSessions(ctx context.Context, _ string, known map[string]os.FileInfo) (map[string]bool, error) {
	logs := make(map[inode]string, len(known))
	for name, info := range known {
		st := info.Sys().(*syscall.Stat_t)
		logs[inode{uint64(st.Dev), st.Ino}] = logSession(name)
	}
	processes, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool)
	uid := uint32(os.Geteuid())
	for _, process := range processes {
		if _, err := strconv.Atoi(process.Name()); err != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := process.Info()
		if os.IsNotExist(err) || (err == nil && info.Sys().(*syscall.Stat_t).Uid != uid) {
			continue
		}
		if err != nil {
			return nil, err
		}
		dir := filepath.Join("/proc", process.Name(), "fd")
		files, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if os.IsPermission(err) && unrelatedProcess(process.Name()) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("check legacy terminal log writers: %w", err)
		}
		for _, file := range files {
			info, err := os.Stat(filepath.Join(dir, file.Name()))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("check legacy terminal log descriptors: %w", err)
			}
			st := info.Sys().(*syscall.Stat_t)
			if session := logs[inode{uint64(st.Dev), st.Ino}]; session != "" {
				out[session] = true
			}
		}
	}
	return out, nil
}

// Non-dumpable processes such as Codex can hide their descriptors. The legacy
// sinks were cat (possibly still in its launching shell) and roami-term.
func unrelatedProcess(pid string) bool {
	process := filepath.Join("/proc", pid)
	comm, err := os.ReadFile(filepath.Join(process, "comm"))
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(comm)) {
	case "cat", "roami-term", "roami-sessiond":
		return false
	}
	cmdline, err := os.ReadFile(filepath.Join(process, "cmdline"))
	if err != nil {
		return os.IsNotExist(err)
	}
	args := strings.Split(string(cmdline), "\x00")
	if len(args) > 2 && args[1] == "-c" && strings.HasPrefix(args[2], "cat >>") {
		return false
	}
	for _, arg := range args[1:] {
		if arg == "--instance-root" || strings.HasPrefix(arg, "--instance-root=") {
			return false
		}
	}
	return true
}
