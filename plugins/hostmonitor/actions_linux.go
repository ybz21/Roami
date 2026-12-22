//go:build linux

package hostmonitor

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func inspectLiveProcess(pid int) (rawProcess, error) {
	procDir := filepath.Join("/proc", strconv.Itoa(pid))
	statBytes, err := os.ReadFile(filepath.Join(procDir, "stat"))
	if err != nil {
		return rawProcess{}, fmt.Errorf("process %d not found", pid)
	}
	comm, ppid, utime, stime, nice, ok := parseProcPIDStat(string(statBytes))
	if !ok {
		return rawProcess{}, fmt.Errorf("failed to inspect process %d", pid)
	}
	statusBytes, _ := os.ReadFile(filepath.Join(procDir, "status"))
	rss, swap := parseProcStatusMem(string(statusBytes))
	cmdBytes, _ := os.ReadFile(filepath.Join(procDir, "cmdline"))
	cmdline := strings.TrimSpace(strings.ReplaceAll(string(cmdBytes), "\x00", " "))
	cgBytes, _ := os.ReadFile(filepath.Join(procDir, "cgroup"))
	cgPath, paneScope := parseCgroupScope(string(cgBytes))

	return rawProcess{
		PID:        pid,
		PPID:       ppid,
		Name:       comm,
		Cmdline:    cmdline,
		CgroupPath: cgPath,
		PaneScope:  paneScope,
		RSSBytes:   rss,
		SwapBytes:  swap,
		CPUTicks:   utime + stime,
		Nice:       nice,
	}, nil
}

func executeProcessAction(pid int, action string) (ProcessActionResult, error) {
	raw, err := inspectLiveProcess(pid)
	if err != nil {
		return ProcessActionResult{PID: pid, Action: action, OK: false}, err
	}
	// Re-check zero-pane term host status only if this is a roami-term process.
	zeroPanePIDs := map[int]bool{}
	if strings.Contains(strings.ToLower(raw.Name), "roami-term") || strings.Contains(strings.ToLower(raw.Cmdline), "roami-term") {
		raws := scanProcProcesses("", time.Now())
		_, zeroPanePIDs = analyzeTermHosts(raws)
	}
	pr := classifyProcess(raw, os.Getpid(), os.Getppid(), zeroPanePIDs)
	if pr.Protected {
		return ProcessActionResult{
			PID:     pid,
			Action:  action,
			OK:      false,
			Message: "protected: " + pr.ProtectReason,
		}, fmt.Errorf("refused: process %d (%s) is protected (%s)", pid, pr.Name, pr.ProtectReason)
	}

	switch action {
	case "renice":
		if err := syscall.Setpriority(syscall.PRIO_PROCESS, pid, 10); err != nil {
			return ProcessActionResult{PID: pid, Action: action, OK: false, Message: err.Error()}, err
		}
		return ProcessActionResult{PID: pid, Action: action, OK: true, Message: "nice set to +10"}, nil
	case "terminate":
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
			return ProcessActionResult{PID: pid, Action: action, OK: false, Message: err.Error()}, err
		}
		return ProcessActionResult{PID: pid, Action: action, OK: true, Message: "SIGTERM sent"}, nil
	default:
		return ProcessActionResult{PID: pid, Action: action, OK: false}, fmt.Errorf("unsupported action: %s", action)
	}
}

func executeCleanOrphans(storageDir string, apply bool) (CleanOrphansResult, error) {
	snap := collectBreakdown(storageDir, time.Now())
	res := CleanOrphansResult{
		Applied:    apply,
		Matched:    snap.Orphans.Count,
		TotalBytes: snap.Orphans.TotalBytes,
		Items:      snap.Orphans.Items,
	}
	if !apply || len(snap.Orphans.Items) == 0 {
		return res, nil
	}
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	for _, item := range snap.Orphans.Items {
		// Live re-verification right before SIGTERM so PID reuse can NEVER hit a live Agent session.
		live, err := inspectLiveProcess(item.PID)
		if err != nil {
			continue
		}
		if live.PaneScope != "" {
			res.Errors = append(res.Errors, fmt.Sprintf("pid %d skipped: active agent session", item.PID))
			continue
		}
		isTest, _ := isTestOrphanCmdline(live.Cmdline)
		isZeroTerm := item.Reason == "zero-pane-term-host" &&
			(strings.Contains(strings.ToLower(live.Name), "roami-term") || strings.Contains(strings.ToLower(live.Cmdline), "roami-term"))
		if !isTest && !isZeroTerm {
			res.Errors = append(res.Errors, fmt.Sprintf("pid %d skipped: no longer matches orphan whitelist", item.PID))
			continue
		}
		if live.PID <= 1 || live.PID == selfPID || live.PID == selfPPID {
			continue
		}
		if err := syscall.Kill(live.PID, syscall.SIGTERM); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("pid %d: %v", live.PID, err))
			continue
		}
		res.Terminated++
	}
	return res, nil
}
