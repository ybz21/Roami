package hostmonitor

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	CatAgent  = "agent"
	CatTerm   = "term"
	CatChrome = "chrome"
	CatDocker = "docker"
	CatOrphan = "orphan"
	CatOther  = "other"
)

// BreakdownSnapshot is returned by host-monitor.breakdown.
type BreakdownSnapshot struct {
	Time       string              `json:"time"`
	Zram       ZramStat            `json:"zram"`
	DiskSwap   DiskSwapStat        `json:"diskSwap"`
	PSI        PSIStat             `json:"psi"`
	Summary    []CategorySummary   `json:"summary"`
	Sessions   []SessionResource   `json:"sessions"`
	Processes  []ProcessResource   `json:"processes"`
	Containers []ContainerResource `json:"containers"`
	TermHosts  []TermHostInfo      `json:"termHosts"`
	Orphans    OrphanSummary       `json:"orphans"`
}

// ZramStat holds aggregated zram compression telemetry from /sys/block/zram*/mm_stat.
type ZramStat struct {
	Active        bool    `json:"active"`
	DiskSize      uint64  `json:"diskSize"`
	OrigDataSize  uint64  `json:"origDataSize"`
	ComprDataSize uint64  `json:"comprDataSize"`
	MemUsedTotal  uint64  `json:"memUsedTotal"`
	Ratio         float64 `json:"ratio"`
	Algorithm     string  `json:"algorithm,omitempty"`
}

// DiskSwapStat tracks non-zram (disk-backed) swap from /proc/swaps.
type DiskSwapStat struct {
	Total        uint64   `json:"total"`
	Used         uint64   `json:"used"`
	UsagePercent float64  `json:"usagePercent"`
	Devices      []string `json:"devices,omitempty"`
}

// PSIStat holds Linux Pressure Stall Information from /proc/pressure/{cpu,memory}.
type PSIStat struct {
	Available    bool    `json:"available"`
	CPUSomeAvg10 float64 `json:"cpuSomeAvg10"`
	CPUSomeAvg60 float64 `json:"cpuSomeAvg60"`
	MemSomeAvg10 float64 `json:"memSomeAvg10"`
	MemFullAvg10 float64 `json:"memFullAvg10"`
}

// CategorySummary aggregates resource usage across one of the 6 attribution buckets.
type CategorySummary struct {
	Category   string  `json:"category"`
	Count      int     `json:"count"`
	CPUPercent float64 `json:"cpuPercent"`
	RSSBytes   uint64  `json:"rssBytes"`
	SwapBytes  uint64  `json:"swapBytes"`
	TotalBytes uint64  `json:"totalBytes"`
}

// SessionResource aggregates all processes inside one roami-native-pane-*.scope.
type SessionResource struct {
	Scope         string  `json:"scope"`
	SessionHint   string  `json:"sessionHint,omitempty"`
	Agent         string  `json:"agent,omitempty"`
	PIDs          []int   `json:"pids"`
	MainPID       int     `json:"mainPid"`
	CPUPercent    float64 `json:"cpuPercent"`
	RSSBytes      uint64  `json:"rssBytes"`
	SwapBytes     uint64  `json:"swapBytes"`
	MemHighBytes  uint64  `json:"memHighBytes,omitempty"`
	MemLimitBytes uint64  `json:"memLimitBytes,omitempty"`
	LimitPercent  float64 `json:"limitPercent,omitempty"`
	Throttled     bool    `json:"throttled,omitempty"`
	Frozen        bool    `json:"frozen,omitempty"`
	Cmdline       string  `json:"cmdline,omitempty"`
}

// ProcessResource represents a single process in the ranked process table.
type ProcessResource struct {
	PID           int     `json:"pid"`
	PPID          int     `json:"ppid"`
	StartTime     uint64  `json:"startTime,omitempty"`
	Name          string  `json:"name"`
	Cmdline       string  `json:"cmdline,omitempty"`
	Category      string  `json:"category"`
	CPUPercent    float64 `json:"cpuPercent"`
	RSSBytes      uint64  `json:"rssBytes"`
	SwapBytes     uint64  `json:"swapBytes"`
	Nice          int     `json:"nice"`
	Orphan        bool    `json:"orphan,omitempty"`
	Protected     bool    `json:"protected,omitempty"`
	ProtectReason string  `json:"protectReason,omitempty"`
	Unhealthy     bool    `json:"unhealthy,omitempty"`
	Scope         string  `json:"scope,omitempty"`
}

// ContainerResource represents a running Docker container.
type ContainerResource struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Image      string  `json:"image,omitempty"`
	Status     string  `json:"status"`
	Unhealthy  bool    `json:"unhealthy,omitempty"`
	CPUPercent float64 `json:"cpuPercent"`
	MemBytes   uint64  `json:"memBytes"`
	SwapBytes  uint64  `json:"swapBytes,omitempty"`
}

// TermHostInfo describes a running roami-term host process.
type TermHostInfo struct {
	PID       int    `json:"pid"`
	Label     string `json:"label"`
	Cmdline   string `json:"cmdline,omitempty"`
	RSSBytes  uint64 `json:"rssBytes"`
	SwapBytes uint64 `json:"swapBytes"`
	Panes     int    `json:"panes"`
	Draining  bool   `json:"draining,omitempty"`
	Orphan    bool   `json:"orphan,omitempty"`
}

// OrphanItem is one whitelist-matched cleanup candidate.
type OrphanItem struct {
	PID       int    `json:"pid"`
	PPID      int    `json:"ppid,omitempty"`
	StartTime uint64 `json:"startTime,omitempty"`
	Name      string `json:"name"`
	Cmdline   string `json:"cmdline"`
	RSSBytes  uint64 `json:"rssBytes"`
	SwapBytes uint64 `json:"swapBytes"`
	Reason    string `json:"reason"`
}

// OrphanSummary aggregates all detected test/orphan candidates.
type OrphanSummary struct {
	Count      int          `json:"count"`
	TotalBytes uint64       `json:"totalBytes"`
	Items      []OrphanItem `json:"items,omitempty"`
}

// ── Pure Parsers (tested cross-platform) ──

// parseZramMMStat parses /sys/block/zram*/mm_stat:
// orig_data_size compr_data_size mem_used_total mem_limit mem_used_max same_pages pages_compacted ...
func parseZramMMStat(content string) (orig, compr, memUsed uint64, ok bool) {
	fields := strings.Fields(content)
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	o, err1 := strconv.ParseUint(fields[0], 10, 64)
	c, err2 := strconv.ParseUint(fields[1], 10, 64)
	m, err3 := strconv.ParseUint(fields[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return o, c, m, true
}

// parseZramCompAlgorithm extracts the active [algorithm] from /sys/block/zram*/comp_algorithm.
func parseZramCompAlgorithm(content string) string {
	for _, f := range strings.Fields(content) {
		if strings.HasPrefix(f, "[") && strings.HasSuffix(f, "]") && len(f) > 2 {
			return f[1 : len(f)-1]
		}
	}
	return ""
}

// parseProcSwaps splits /proc/swaps into non-zram (disk) swap usage and devices.
func parseProcSwaps(content string) DiskSwapStat {
	var ds DiskSwapStat
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if i == 0 || strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		dev := fields[0]
		if strings.Contains(dev, "/zram") {
			continue
		}
		sizeKB, err1 := strconv.ParseUint(fields[2], 10, 64)
		usedKB, err2 := strconv.ParseUint(fields[3], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		ds.Total += sizeKB * 1024
		ds.Used += usedKB * 1024
		ds.Devices = append(ds.Devices, dev)
	}
	if ds.Total > 0 {
		ds.UsagePercent = round1(100 * float64(ds.Used) / float64(ds.Total))
	}
	return ds
}

// parsePSI parses /proc/pressure/cpu or /proc/pressure/memory.
func parsePSI(content string) (some10, some60, full10 float64, ok bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kind := fields[0]
		if kind != "some" && kind != "full" {
			continue
		}
		ok = true
		for _, kv := range fields[1:] {
			k, v, has := strings.Cut(kv, "=")
			if !has {
				continue
			}
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			switch {
			case kind == "some" && k == "avg10":
				some10 = round1(f)
			case kind == "some" && k == "avg60":
				some60 = round1(f)
			case kind == "full" && k == "avg10":
				full10 = round1(f)
			}
		}
	}
	return some10, some60, full10, ok
}

// parseProcStatusMem extracts VmRSS and VmSwap (in bytes) from /proc/<pid>/status.
func parseProcStatusMem(content string) (rss, swap uint64) {
	for _, line := range strings.Split(content, "\n") {
		if v, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			fields := strings.Fields(v)
			if len(fields) > 0 {
				if n, err := strconv.ParseUint(fields[0], 10, 64); err == nil {
					rss = n * 1024
				}
			}
		} else if v, ok := strings.CutPrefix(line, "VmSwap:"); ok {
			fields := strings.Fields(v)
			if len(fields) > 0 {
				if n, err := strconv.ParseUint(fields[0], 10, 64); err == nil {
					swap = n * 1024
				}
			}
		}
	}
	return rss, swap
}

// parseProcPIDStat parses /proc/<pid>/stat safely even when comm contains spaces or parentheses.
func parseProcPIDStat(content string) (comm string, ppid int, utime, stime uint64, nice int, startTime uint64, ok bool) {
	open := strings.IndexByte(content, '(')
	close := strings.LastIndexByte(content, ')')
	if open < 0 || close <= open || close+2 >= len(content) {
		return "", 0, 0, 0, 0, 0, false
	}
	comm = content[open+1 : close]
	fields := strings.Fields(content[close+2:])
	// After ") ", fields[0] is state (field 3), fields[1] is ppid (field 4),
	// fields[11] is utime (field 14), fields[12] is stime (field 15),
	// fields[16] is nice (field 19), fields[19] is starttime (field 22).
	if len(fields) < 20 {
		return "", 0, 0, 0, 0, 0, false
	}
	ppid, _ = strconv.Atoi(fields[1])
	utime, _ = strconv.ParseUint(fields[11], 10, 64)
	stime, _ = strconv.ParseUint(fields[12], 10, 64)
	nice, _ = strconv.Atoi(fields[16])
	startTime, _ = strconv.ParseUint(fields[19], 10, 64)
	return comm, ppid, utime, stime, nice, startTime, true
}

// parseEnvValue extracts a single environment variable from NUL-delimited /proc/<pid>/environ.
func parseEnvValue(environ []byte, key string) string {
	prefix := key + "="
	for _, entry := range strings.Split(string(environ), "\x00") {
		if val, ok := strings.CutPrefix(entry, prefix); ok {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

// parseCgroupScope extracts the cgroup v2 path and roami-native-pane-*.scope name if present.
func parseCgroupScope(content string) (cgroupPath, paneScope string) {
	for _, line := range strings.Split(content, "\n") {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			cgroupPath = strings.TrimSpace(path)
			base := filepath.Base(cgroupPath)
			if strings.HasPrefix(base, "roami-native-pane-") && strings.HasSuffix(base, ".scope") {
				paneScope = base
			}
			return cgroupPath, paneScope
		}
	}
	return "", ""
}

// ── Classification & Safety Whitelist ──

var protectedSystemComms = map[string]bool{
	"systemd":          true,
	"init":             true,
	"sshd":             true,
	"dbus-daemon":      true,
	"dbus-broker":      true,
	"systemd-journald": true,
	"systemd-udevd":    true,
	"systemd-logind":   true,
	"systemd-resolved": true,
	"networkmanager":   true,
	"containerd":       true,
	"dockerd":          true,
	"cron":             true,
	"rsyslogd":         true,
	"polkitd":          true,
	"agetty":           true,
	"login":            true,
	"xorg":             true,
	"xwayland":         true,
	"gnome-shell":      true,
}

func extractArgv0(cmdline string) string {
	fields := strings.Fields(cmdline)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func isRoamiTermProcess(name, cmdline string) bool {
	lowerName := strings.ToLower(name)
	lowerCmd := strings.ToLower(cmdline)
	return strings.Contains(lowerName, "roami-term") || strings.Contains(lowerCmd, "roami-term")
}

func hasPathTraversalSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// isTestOrphanExecutable strictly checks whether the process executable path itself
// lives under a known Go test / fixture directory.
// When /proc/<pid>/exe (exePath) is available, it is authoritative and spoofed argv[0]
// CANNOT override a real system/agent binary. argv[0] is used only when exePath is empty.
// Paths are cleaned with filepath.Clean and traversal segments ("..") are rejected.
func isTestOrphanExecutable(cmdline, exePath string) (bool, string) {
	raw := strings.TrimSuffix(strings.TrimSpace(exePath), " (deleted)")
	if raw == "" {
		raw = extractArgv0(cmdline)
	}
	if raw == "" || hasPathTraversalSegment(raw) {
		return false, ""
	}
	exe := filepath.Clean(raw)
	if strings.HasPrefix(exe, "/tmp/Test") {
		return true, "test-tmp-orphan"
	}
	if strings.HasPrefix(exe, "/tmp/roami-disposable") {
		return true, "disposable-test-orphan"
	}
	if strings.HasPrefix(exe, "/tmp/claude-review-fixture") || filepath.Base(exe) == "claude-review-fixture" {
		return true, "review-fixture-orphan"
	}
	return false, ""
}

// detectAgentKind identifies known agent runtimes from process name / cmdline.
func detectAgentKind(name, cmdline string) string {
	lower := strings.ToLower(name + " " + cmdline)
	switch {
	case strings.Contains(lower, "minimax-code") || strings.Contains(lower, "mcode"):
		return "minimax-code"
	case strings.Contains(lower, "claude"):
		return "claude"
	case strings.Contains(lower, "codex"):
		return "codex"
	case strings.Contains(lower, "antigravity") || strings.Contains(lower, "/agy") || strings.HasPrefix(strings.ToLower(name), "agy"):
		return "agy"
	case strings.Contains(lower, "opencode"):
		return "opencode"
	case strings.Contains(lower, "pi-coding") || strings.ToLower(name) == "pi":
		return "pi"
	default:
		return ""
	}
}

type rawProcess struct {
	PID        int
	PPID       int
	StartTime  uint64
	Name       string
	Cmdline    string
	ExePath    string
	CgroupPath string
	PaneScope  string
	RSSBytes   uint64
	SwapBytes  uint64
	CPUTicks   uint64
	CPUPercent float64
	Nice       int
}

// classifyProcess assigns one of the 6 attribution categories and enforces protection rules.
// Hard invariants:
//  1. Any process inside a live roami-native-pane-*.scope is ALWAYS protected.
//  2. System daemons, roami core, active roami-term, and real Agent processes are evaluated
//     BEFORE orphan classification so normal business sessions/agents are NEVER misclassified.
func classifyProcess(p rawProcess, selfPID, selfPPID int, zeroPaneTermPIDs map[int]bool) ProcessResource {
	pr := ProcessResource{
		PID:        p.PID,
		PPID:       p.PPID,
		StartTime:  p.StartTime,
		Name:       p.Name,
		Cmdline:    p.Cmdline,
		CPUPercent: p.CPUPercent,
		RSSBytes:   p.RSSBytes,
		SwapBytes:  p.SwapBytes,
		Nice:       p.Nice,
		Scope:      p.PaneScope,
	}

	lowerName := strings.ToLower(p.Name)
	lowerCmd := strings.ToLower(p.Cmdline)
	isTestExe, _ := isTestOrphanExecutable(p.Cmdline, p.ExePath)

	// 1) Protection checks (always evaluated first).
	switch {
	case p.PID <= 1 || p.PID == 2 || p.PPID == 2:
		pr.Protected = true
		pr.ProtectReason = "kernel-or-init"
	case p.PID == selfPID || p.PID == selfPPID:
		pr.Protected = true
		pr.ProtectReason = "host-monitor-self"
	case p.PaneScope != "":
		pr.Protected = true
		pr.ProtectReason = "active-agent-session"
	case protectedSystemComms[lowerName]:
		pr.Protected = true
		pr.ProtectReason = "system-critical"
	case !isTestExe && isRoamiCoreProcess(lowerName, lowerCmd):
		pr.Protected = true
		pr.ProtectReason = "roami-core"
	case !isTestExe && detectAgentKind(p.Name, p.Cmdline) != "":
		pr.Protected = true
		pr.ProtectReason = "agent-process"
	}

	// 2) Category assignment (orphan only allowed when not protected).
	// Note: roami-term hosts (even test ones) are gated by zeroPaneTermPIDs so a test host
	// actively serving live panes is never killed mid-test.
	switch {
	case p.PaneScope != "":
		pr.Category = CatAgent
	case strings.Contains(lowerName, "roami-term") || strings.Contains(lowerCmd, "roami-term"):
		if zeroPaneTermPIDs[p.PID] && !pr.Protected {
			pr.Category = CatOrphan
			pr.Orphan = true
		} else {
			pr.Category = CatTerm
			pr.Protected = true
			pr.ProtectReason = "active-roami-term"
		}
	case isTestExe && !pr.Protected:
		pr.Category = CatOrphan
		pr.Orphan = true
	case pr.ProtectReason == "roami-core":
		pr.Category = CatOther
	case pr.ProtectReason == "agent-process":
		pr.Category = CatAgent
	case strings.Contains(lowerName, "chrome") || strings.Contains(lowerName, "chromium") ||
		strings.Contains(lowerCmd, "chrome-runtime/driver.mjs") || strings.Contains(lowerCmd, "chromium"):
		pr.Category = CatChrome
	case strings.Contains(p.CgroupPath, "docker") || strings.Contains(p.CgroupPath, "containerd") ||
		strings.Contains(lowerName, "containerd-shim") || strings.Contains(lowerName, "docker"):
		pr.Category = CatDocker
	default:
		pr.Category = CatOther
	}
	return pr
}

// analyzeTermHosts identifies roami-term host processes and marks ONLY 0-pane draining
// or 0-pane test hosts as cleanable orphans (never hosts with active child panes).
func analyzeTermHosts(raws []rawProcess) ([]TermHostInfo, map[int]bool) {
	childrenByPPID := map[int]int{}
	for _, r := range raws {
		childrenByPPID[r.PPID]++
	}

	var hosts []TermHostInfo
	newestNonTestPID := 0
	nonTestCount := 0
	isTestHost := map[int]bool{}

	for _, r := range raws {
		lowerName := strings.ToLower(r.Name)
		lowerCmd := strings.ToLower(r.Cmdline)
		if !strings.Contains(lowerName, "roami-term") && !strings.Contains(lowerCmd, "roami-term") {
			continue
		}
		isTest, _ := isTestOrphanExecutable(r.Cmdline, r.ExePath)
		if isTest {
			isTestHost[r.PID] = true
		} else {
			nonTestCount++
			if r.PID > newestNonTestPID {
				newestNonTestPID = r.PID
			}
		}
		panes := childrenByPPID[r.PID]
		label := extractTermHostLabel(r.Cmdline, r.PID)
		hosts = append(hosts, TermHostInfo{
			PID:       r.PID,
			Label:     label,
			Cmdline:   truncateCmd(r.Cmdline, 160),
			RSSBytes:  r.RSSBytes,
			SwapBytes: r.SwapBytes,
			Panes:     panes,
		})
	}

	zeroPaneOrphans := map[int]bool{}
	for i := range hosts {
		h := &hosts[i]
		if isTestHost[h.PID] {
			if h.Panes == 0 {
				h.Orphan = true
				zeroPaneOrphans[h.PID] = true
			} else {
				// Active test host with running panes: keep protected until panes exit.
				h.Draining = true
			}
			continue
		}
		if nonTestCount > 1 && h.PID != newestNonTestPID {
			h.Draining = true
			if h.Panes == 0 {
				h.Orphan = true
				zeroPaneOrphans[h.PID] = true
			}
		}
	}
	sort.Slice(hosts, func(i, j int) bool {
		if hosts[i].Draining != hosts[j].Draining {
			return !hosts[i].Draining
		}
		return hosts[i].PID > hosts[j].PID
	})
	return hosts, zeroPaneOrphans
}

func extractTermHostLabel(cmdline string, pid int) string {
	for _, f := range strings.Fields(cmdline) {
		if strings.Contains(f, "host-") {
			base := filepath.Base(f)
			base = strings.TrimSuffix(base, ".sock")
			return base
		}
	}
	return "roami-term-" + strconv.Itoa(pid)
}

func truncateCmd(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// planRenice computes the target nice value without ever raising priority (lowering nice).
func planRenice(currentNice int) (target int, changed bool) {
	if currentNice >= 10 {
		return currentNice, false
	}
	return 10, true
}

// verifyOrphanBeforeKill re-verifies full PID identity (StartTime, PPID, PaneScope) and
// live classification right before sending SIGTERM to eliminate PID-reuse and pane-attach races.
func verifyOrphanBeforeKill(item OrphanItem, live rawProcess, freshZeroPanePIDs map[int]bool, selfPID, selfPPID int) (bool, string) {
	if live.PID != item.PID {
		return false, "pid mismatch"
	}
	if item.StartTime > 0 && live.StartTime != item.StartTime {
		return false, "pid reused (startTime changed)"
	}
	if item.PPID > 0 && live.PPID != item.PPID {
		return false, "ppid changed"
	}
	if live.PaneScope != "" {
		return false, "active agent session"
	}
	pr := classifyProcess(live, selfPID, selfPPID, freshZeroPanePIDs)
	if pr.Protected {
		return false, "protected: " + pr.ProtectReason
	}
	if !pr.Orphan {
		return false, "no longer matches orphan whitelist"
	}
	if item.Reason == "zero-pane-term-host" || isRoamiTermProcess(live.Name, live.Cmdline) {
		if !freshZeroPanePIDs[live.PID] {
			return false, "roami-term host is no longer 0-pane"
		}
	}
	return true, ""
}

func isRoamiCoreProcess(lowerName, lowerCmd string) bool {
	if lowerName == "roami" || lowerName == "roami-server" || lowerName == "ttmux" {
		return true
	}
	if strings.Contains(lowerCmd, "roami server") || strings.Contains(lowerCmd, "roami plugin") {
		return true
	}
	return false
}

// buildCategorySummary aggregates all classified processes into the 6 fixed buckets.
func buildCategorySummary(procs []ProcessResource) []CategorySummary {
	order := []string{CatAgent, CatChrome, CatDocker, CatTerm, CatOrphan, CatOther}
	byCat := make(map[string]*CategorySummary, len(order))
	for _, c := range order {
		byCat[c] = &CategorySummary{Category: c}
	}
	for _, p := range procs {
		s, ok := byCat[p.Category]
		if !ok {
			s = byCat[CatOther]
		}
		s.Count++
		s.CPUPercent = round1(s.CPUPercent + p.CPUPercent)
		s.RSSBytes += p.RSSBytes
		s.SwapBytes += p.SwapBytes
		s.TotalBytes += p.RSSBytes + p.SwapBytes
	}
	out := make([]CategorySummary, 0, len(order))
	for _, c := range order {
		out = append(out, *byCat[c])
	}
	return out
}

// parseDockerSizeBytes parses Docker stats memory values like "320MiB", "1.2GiB", "45.6kB", "0B".
func parseDockerSizeBytes(s string) uint64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "--" {
		return 0
	}
	// Handle "320MiB / 31GiB" format by taking left side.
	if left, _, ok := strings.Cut(s, "/"); ok {
		s = strings.TrimSpace(left)
	}
	units := []struct {
		suffix string
		mult   float64
	}{
		{"TiB", 1024 * 1024 * 1024 * 1024},
		{"GiB", 1024 * 1024 * 1024},
		{"MiB", 1024 * 1024},
		{"KiB", 1024},
		{"TB", 1e12},
		{"GB", 1e9},
		{"MB", 1e6},
		{"kB", 1e3},
		{"KB", 1e3},
		{"B", 1},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			numStr := strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			if v, err := strconv.ParseFloat(numStr, 64); err == nil && v >= 0 {
				return uint64(v * u.mult)
			}
			return 0
		}
	}
	return 0
}

// topProcesses returns the top N processes sorted by (RSS + Swap) descending, tie-breaking by CPU%.
func topProcesses(procs []ProcessResource, limit int) []ProcessResource {
	cp := make([]ProcessResource, len(procs))
	copy(cp, procs)
	sort.Slice(cp, func(i, j int) bool {
		ti := cp[i].RSSBytes + cp[i].SwapBytes
		tj := cp[j].RSSBytes + cp[j].SwapBytes
		if ti != tj {
			return ti > tj
		}
		if cp[i].CPUPercent != cp[j].CPUPercent {
			return cp[i].CPUPercent > cp[j].CPUPercent
		}
		return cp[i].PID < cp[j].PID
	})
	if limit > 0 && len(cp) > limit {
		cp = cp[:limit]
	}
	return cp
}
