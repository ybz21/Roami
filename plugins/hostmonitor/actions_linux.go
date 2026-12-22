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
	comm, ppid, utime, stime, nice, startTime, ok := parseProcPIDStat(string(statBytes))
	if !ok {
		return rawProcess{}, fmt.Errorf("failed to inspect process %d", pid)
	}
	statusBytes, _ := os.ReadFile(filepath.Join(procDir, "status"))
	rss, swap := parseProcStatusMem(string(statusBytes))
	cmdBytes, _ := os.ReadFile(filepath.Join(procDir, "cmdline"))
	cmdline := strings.TrimSpace(strings.ReplaceAll(string(cmdBytes), "\x00", " "))
	exePath, _ := os.Readlink(filepath.Join(procDir, "exe"))
	cgBytes, _ := os.ReadFile(filepath.Join(procDir, "cgroup"))
	cgPath, paneScope := parseCgroupScope(string(cgBytes))

	return rawProcess{
		PID:        pid,
		PPID:       ppid,
		StartTime:  startTime,
		Name:       comm,
		Cmdline:    cmdline,
		ExePath:    exePath,
		CgroupPath: cgPath,
		PaneScope:  paneScope,
		RSSBytes:   rss,
		SwapBytes:  swap,
		CPUTicks:   utime + stime,
		Nice:       nice,
	}, nil
}

func executeProcessAction(pid int, action string, expectedStartTime uint64) (ProcessActionResult, error) {
	raw, err := inspectLiveProcess(pid)
	if err != nil {
		return ProcessActionResult{PID: pid, Action: action, OK: false}, err
	}
	if expectedStartTime > 0 && raw.StartTime != expectedStartTime {
		return ProcessActionResult{
			PID:     pid,
			Action:  action,
			OK:      false,
			Message: "pid identity changed",
		}, fmt.Errorf("refused: process %d startTime mismatch (possible PID reuse)", pid)
	}

	// Re-check zero-pane term host status freshly if this is a roami-term process.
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
		target, changed := planRenice(raw.Nice)
		if !changed {
			return ProcessActionResult{
				PID:     pid,
				Action:  action,
				OK:      true,
				Message: fmt.Sprintf("already nice %d (>= 10), unchanged", raw.Nice),
			}, nil
		}
		if err := syscall.Setpriority(syscall.PRIO_PROCESS, pid, target); err != nil {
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

	// Fresh scan right before apply to re-verify 0-pane counts for any draining roami-term.
	freshRaws := scanProcProcesses("", time.Now())
	_, freshZeroPanePIDs := analyzeTermHosts(freshRaws)

	for _, item := range snap.Orphans.Items {
		live, err := inspectLiveProcess(item.PID)
		if err != nil {
			continue
		}
		// For ANY roami-term candidate (whether draining or /tmp/Test*), re-verify direct
		// child/pane count live right before kill so an active pane is never killed mid-flight.
		if item.Reason == "zero-pane-term-host" || isRoamiTermProcess(live.Name, live.Cmdline) {
			latestRaws := scanProcProcesses("", time.Now())
			_, freshZeroPanePIDs = analyzeTermHosts(latestRaws)
		}
		if ok, reason := verifyOrphanBeforeKill(item, live, freshZeroPanePIDs, selfPID, selfPPID); !ok {
			res.Errors = append(res.Errors, fmt.Sprintf("pid %d skipped: %s", item.PID, reason))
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
