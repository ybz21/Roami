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

func openLogSessions(ctx context.Context, logsDir string, known map[string]os.FileInfo) (map[string]bool, error) {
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
		proc := filepath.Join("/proc", process.Name())
		dir := filepath.Join(proc, "fd")
		files, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if os.IsPermission(err) && !mayHoldLegacyLog(proc, logsDir) {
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
			if os.IsPermission(err) && !mayHoldLegacyLog(proc, logsDir) {
				break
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

// Only a possible legacy writer for this directory makes hidden descriptors ambiguous.
func mayHoldLegacyLog(proc, dir string) bool {
	comm, commErr := os.ReadFile(filepath.Join(proc, "comm"))
	if os.IsNotExist(commErr) {
		return false
	}
	name := strings.TrimSpace(string(comm))
	cmdline, err := os.ReadFile(filepath.Join(proc, "cmdline"))
	if err != nil {
		return !os.IsNotExist(err) && (commErr != nil || name == "cat" || name == "roami-term" || name == "roami-sessiond")
	}
	args := strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00")
	return isLegacyLogCommand(name, args, dir)
}

func isLegacyLogCommand(name string, args []string, dir string) bool {
	if len(args) == 0 || args[0] == "" {
		return false
	}
	if name == "cat" || filepath.Base(args[0]) == "cat" {
		return len(args) == 1
	}
	if len(args) > 2 && args[1] == "-c" {
		if target, ok := strings.CutPrefix(args[2], "cat >>"); ok {
			path := strings.TrimSpace(target)
			quoted, ok := strings.CutPrefix(path, "'")
			quoted, closed := strings.CutSuffix(quoted, "'")
			if !ok || !closed || strings.Contains(quoted, "'") {
				return true
			}
			return mayShareLogDir(filepath.Dir(quoted), dir)
		}
	}

	var root, explicitLogs, hostID string
	for i := 1; i < len(args); i++ {
		key, value, assigned := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		if !assigned && i+1 < len(args) {
			value = args[i+1]
		}
		switch key {
		case "logs-dir":
			explicitLogs = value
		case "instance-root":
			root = value
		case "host-id":
			hostID = value
		}
	}
	if name != "roami-term" && name != "roami-sessiond" && !(root != "" && hostID != "") {
		return false
	}
	if explicitLogs == "" && root != "" {
		explicitLogs = filepath.Join(root, "logs")
	}
	return mayShareLogDir(explicitLogs, dir)
}

func mayShareLogDir(writerPath, logPath string) bool {
	if !filepath.IsAbs(writerPath) || !filepath.IsAbs(logPath) {
		return true
	}
	writerDir, writerErr := os.Stat(writerPath)
	logDir, logErr := os.Stat(logPath)
	if writerErr != nil || logErr != nil || !writerDir.IsDir() || !logDir.IsDir() {
		return true
	}
	return os.SameFile(writerDir, logDir)
}
