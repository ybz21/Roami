//go:build linux

package hostmonitor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	procCountersFile  = "proc-counters.json"
	dockerCacheFile   = "docker-cache.json"
	dockerCacheMaxAge = 10 * time.Second
	topProcessLimit   = 30
)

type procCounters struct {
	Time     int64          `json:"t"`
	TotalCPU uint64         `json:"cpu"`
	PIDTicks map[int]uint64 `json:"pids"`
}

type dockerCache struct {
	Time       int64               `json:"t"`
	Containers []ContainerResource `json:"c"`
}

func collectBreakdown(storageDir string, now time.Time) BreakdownSnapshot {
	snap := BreakdownSnapshot{
		Time:     now.Format(time.RFC3339),
		Zram:     readZramStat(),
		DiskSwap: readDiskSwap(),
		PSI:      readPSI(),
	}

	raws := scanProcProcesses(storageDir, now)
	termHosts, zeroPaneOrphanPIDs := analyzeTermHosts(raws)

	selfPID := os.Getpid()
	selfPPID := os.Getppid()

	allProcs := make([]ProcessResource, 0, len(raws))
	scopeMap := map[string]*SessionResource{}
	scopeCgroupPath := map[string]string{}
	var orphans OrphanSummary

	for _, r := range raws {
		pr := classifyProcess(r, selfPID, selfPPID, zeroPaneOrphanPIDs)
		allProcs = append(allProcs, pr)

		if pr.Orphan {
			reason := "zero-pane-term-host"
			if ok, rsn := isTestOrphanExecutable(r.Cmdline, r.ExePath); ok {
				reason = rsn
			}
			orphans.Count++
			orphans.TotalBytes += pr.RSSBytes + pr.SwapBytes
			orphans.Items = append(orphans.Items, OrphanItem{
				PID:       pr.PID,
				PPID:      pr.PPID,
				StartTime: pr.StartTime,
				Name:      pr.Name,
				Cmdline:   truncateCmd(pr.Cmdline, 180),
				RSSBytes:  pr.RSSBytes,
				SwapBytes: pr.SwapBytes,
				Reason:    reason,
			})
		}

		if r.PaneScope != "" {
			sr, ok := scopeMap[r.PaneScope]
			if !ok {
				sr = &SessionResource{
					Scope:   r.PaneScope,
					MainPID: r.PID,
					Cmdline: truncateCmd(r.Cmdline, 180),
				}
				scopeMap[r.PaneScope] = sr
				scopeCgroupPath[r.PaneScope] = r.CgroupPath
			}
			sr.PIDs = append(sr.PIDs, r.PID)
			sr.CPUPercent = round1(sr.CPUPercent + r.CPUPercent)
			sr.RSSBytes += r.RSSBytes
			sr.SwapBytes += r.SwapBytes
			if sr.SessionHint == "" {
				if hint := readProcSessionEnv(r.PID); hint != "" {
					sr.SessionHint = hint
				}
			}
			if kind := detectAgentKind(r.Name, r.Cmdline); kind != "" && sr.Agent == "" {
				sr.Agent = kind
				sr.MainPID = r.PID
				sr.Cmdline = truncateCmd(r.Cmdline, 180)
			}
		}
	}

	// Enrich each session scope from cgroup v2 files (freeze, memory.high, memory.max).
	sessions := make([]SessionResource, 0, len(scopeMap))
	for scope, sr := range scopeMap {
		if cgPath := scopeCgroupPath[scope]; cgPath != "" {
			enrichSessionCgroup(sr, cgPath)
		}
		if sr.Agent == "" {
			sr.Agent = "shell"
		}
		sessions = append(sessions, *sr)
	}
	sort.Slice(sessions, func(i, j int) bool {
		ti := sessions[i].RSSBytes + sessions[i].SwapBytes
		tj := sessions[j].RSSBytes + sessions[j].SwapBytes
		if ti != tj {
			return ti > tj
		}
		return sessions[i].Scope < sessions[j].Scope
	})

	// Flag duplicate chrome-runtime/driver.mjs _daemon instances as unhealthy if > 1.
	markDuplicateChromeDaemons(allProcs)

	// Filter non-session processes for the Process/Container table (keep top 30 overall,
	// excluding kernel threads with 0 RSS+Swap and 0 CPU).
	visibleProcs := make([]ProcessResource, 0, len(allProcs))
	for _, p := range allProcs {
		if p.RSSBytes == 0 && p.SwapBytes == 0 && p.CPUPercent == 0 && !p.Orphan {
			continue
		}
		// Keep session processes in summary, but focus the process table on non-session + top items.
		if p.Scope != "" {
			continue
		}
		p.Cmdline = truncateCmd(p.Cmdline, 180)
		visibleProcs = append(visibleProcs, p)
	}

	snap.Summary = buildCategorySummary(allProcs)
	snap.Sessions = sessions
	snap.Processes = topProcesses(visibleProcs, topProcessLimit)
	snap.Containers = readDockerContainers(storageDir, now)
	snap.TermHosts = termHosts
	snap.Orphans = orphans
	return snap
}

func readZramStat() ZramStat {
	dirs, _ := filepath.Glob("/sys/block/zram*")
	var z ZramStat
	for _, dir := range dirs {
		mmBytes, err := os.ReadFile(filepath.Join(dir, "mm_stat"))
		if err != nil {
			continue
		}
		orig, compr, memUsed, ok := parseZramMMStat(string(mmBytes))
		if !ok {
			continue
		}
		if dsBytes, err := os.ReadFile(filepath.Join(dir, "disksize")); err == nil {
			if ds, err := strconv.ParseUint(strings.TrimSpace(string(dsBytes)), 10, 64); err == nil {
				z.DiskSize += ds
			}
		}
		if z.Algorithm == "" {
			if algBytes, err := os.ReadFile(filepath.Join(dir, "comp_algorithm")); err == nil {
				z.Algorithm = parseZramCompAlgorithm(string(algBytes))
			}
		}
		z.OrigDataSize += orig
		z.ComprDataSize += compr
		z.MemUsedTotal += memUsed
		if z.DiskSize > 0 {
			z.Active = true
		}
	}
	if z.MemUsedTotal > 0 {
		z.Ratio = round1(float64(z.OrigDataSize) / float64(z.MemUsedTotal))
	}
	return z
}

func readDiskSwap() DiskSwapStat {
	b, err := os.ReadFile("/proc/swaps")
	if err != nil {
		return DiskSwapStat{}
	}
	return parseProcSwaps(string(b))
}

func readPSI() PSIStat {
	var psi PSIStat
	if b, err := os.ReadFile("/proc/pressure/cpu"); err == nil {
		s10, s60, _, ok := parsePSI(string(b))
		if ok {
			psi.Available = true
			psi.CPUSomeAvg10 = s10
			psi.CPUSomeAvg60 = s60
		}
	}
	if b, err := os.ReadFile("/proc/pressure/memory"); err == nil {
		s10, _, f10, ok := parsePSI(string(b))
		if ok {
			psi.Available = true
			psi.MemSomeAvg10 = s10
			psi.MemFullAvg10 = f10
		}
	}
	return psi
}

func scanProcProcesses(storageDir string, now time.Time) []rawProcess {
	allTicks, _ := readCPUTicks()
	prev := loadProcCounters(storageDir)
	var dTotal uint64
	if prev != nil && allTicks.Total > prev.TotalCPU {
		dTotal = allTicks.Total - prev.TotalCPU
	}
	numCPU := float64(runtime.NumCPU())
	if numCPU < 1 {
		numCPU = 1
	}

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}

	curTicks := make(map[int]uint64, len(entries))
	raws := make([]rawProcess, 0, len(entries))

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		procDir := filepath.Join("/proc", e.Name())
		statBytes, err := os.ReadFile(filepath.Join(procDir, "stat"))
		if err != nil {
			continue
		}
		comm, ppid, utime, stime, nice, startTime, ok := parseProcPIDStat(string(statBytes))
		if !ok {
			continue
		}
		ticks := utime + stime
		curTicks[pid] = ticks

		var cpuPct float64
		if prev != nil && dTotal > 0 {
			if prevT, exists := prev.PIDTicks[pid]; exists && ticks >= prevT {
				cpuPct = round1(100 * numCPU * float64(ticks-prevT) / float64(dTotal))
			}
		}

		statusBytes, _ := os.ReadFile(filepath.Join(procDir, "status"))
		rss, swap := parseProcStatusMem(string(statusBytes))

		cmdBytes, _ := os.ReadFile(filepath.Join(procDir, "cmdline"))
		cmdline := strings.TrimSpace(strings.ReplaceAll(string(cmdBytes), "\x00", " "))

		exePath, _ := os.Readlink(filepath.Join(procDir, "exe"))

		cgBytes, _ := os.ReadFile(filepath.Join(procDir, "cgroup"))
		cgPath, paneScope := parseCgroupScope(string(cgBytes))

		raws = append(raws, rawProcess{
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
			CPUTicks:   ticks,
			CPUPercent: cpuPct,
			Nice:       nice,
		})
	}

	saveProcCounters(storageDir, &procCounters{
		Time:     now.UnixMilli(),
		TotalCPU: allTicks.Total,
		PIDTicks: curTicks,
	})
	return raws
}

func analyzeTermHosts(raws []rawProcess) ([]TermHostInfo, map[int]bool) {
	// Count direct children per PPID so we know how many panes/children each roami-term holds.
	childrenByPPID := map[int]int{}
	for _, r := range raws {
		childrenByPPID[r.PPID]++
	}

	var hosts []TermHostInfo
	newestNonTestPID := 0
	nonTestCount := 0

	for _, r := range raws {
		lowerName := strings.ToLower(r.Name)
		lowerCmd := strings.ToLower(r.Cmdline)
		if !strings.Contains(lowerName, "roami-term") && !strings.Contains(lowerCmd, "roami-term") {
			continue
		}
		isTest, _ := isTestOrphanExecutable(r.Cmdline, r.ExePath)
		if !isTest {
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
			Orphan:    isTest,
		})
	}

	zeroPaneOrphans := map[int]bool{}
	for i := range hosts {
		h := &hosts[i]
		if h.Orphan {
			zeroPaneOrphans[h.PID] = true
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

func enrichSessionCgroup(sr *SessionResource, cgPath string) {
	dir := filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(cgPath, "/"))
	if b, err := os.ReadFile(filepath.Join(dir, "cgroup.freeze")); err == nil {
		sr.Frozen = strings.TrimSpace(string(b)) == "1"
	}
	if b, err := os.ReadFile(filepath.Join(dir, "memory.high")); err == nil {
		if v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil {
			sr.MemHighBytes = v
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "memory.max")); err == nil {
		if v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil {
			sr.MemLimitBytes = v
		}
	}
	if sr.MemLimitBytes > 0 {
		sr.LimitPercent = round1(100 * float64(sr.RSSBytes) / float64(sr.MemLimitBytes))
	}
	if sr.MemHighBytes > 0 && sr.RSSBytes >= sr.MemHighBytes {
		sr.Throttled = true
	}
}

func readProcSessionEnv(pid int) string {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if err != nil {
		return ""
	}
	return parseEnvValue(b, "ROAMI_SESSION")
}

func markDuplicateChromeDaemons(procs []ProcessResource) {
	var daemonIdx []int
	for i, p := range procs {
		if strings.Contains(p.Cmdline, "chrome-runtime/driver.mjs") && strings.Contains(p.Cmdline, "_daemon") {
			daemonIdx = append(daemonIdx, i)
		}
	}
	if len(daemonIdx) <= 1 {
		return
	}
	// Keep the lowest-PID or highest-RSS? Mark older/extra ones unhealthy for operator visibility.
	for _, idx := range daemonIdx[1:] {
		procs[idx].Unhealthy = true
	}
}

func readDockerContainers(storageDir string, now time.Time) []ContainerResource {
	if storageDir != "" {
		if b, err := os.ReadFile(filepath.Join(storageDir, dockerCacheFile)); err == nil {
			var c dockerCache
			if json.Unmarshal(b, &c) == nil && now.Sub(time.UnixMilli(c.Time)) < dockerCacheMaxAge {
				return c.Containers
			}
		}
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	psOut, err := exec.CommandContext(ctx, "docker", "ps", "--format", "{{.ID}}\t{{.Names}}\t{{.Image}}\t{{.Status}}").Output()
	if err != nil {
		return nil
	}
	byName := map[string]*ContainerResource{}
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(string(psOut)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 4 {
			continue
		}
		name := strings.TrimSpace(parts[1])
		status := strings.TrimSpace(parts[3])
		c := &ContainerResource{
			ID:        strings.TrimSpace(parts[0]),
			Name:      name,
			Image:     strings.TrimSpace(parts[2]),
			Status:    status,
			Unhealthy: strings.Contains(strings.ToLower(status), "unhealthy"),
		}
		byName[name] = c
		order = append(order, name)
	}

	if len(order) > 0 {
		ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel2()
		if stOut, err := exec.CommandContext(ctx2, "docker", "stats", "--no-stream", "--format", "{{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}").Output(); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(stOut)), "\n") {
				parts := strings.Split(line, "\t")
				if len(parts) < 3 {
					continue
				}
				if c, ok := byName[strings.TrimSpace(parts[0])]; ok {
					cpuStr := strings.TrimSuffix(strings.TrimSpace(parts[1]), "%")
					if v, err := strconv.ParseFloat(cpuStr, 64); err == nil {
						c.CPUPercent = round1(v)
					}
					c.MemBytes = parseDockerSizeBytes(parts[2])
				}
			}
		}
	}

	out := make([]ContainerResource, 0, len(order))
	for _, name := range order {
		out = append(out, *byName[name])
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MemBytes != out[j].MemBytes {
			return out[i].MemBytes > out[j].MemBytes
		}
		return out[i].Name < out[j].Name
	})

	if storageDir != "" {
		if b, err := json.Marshal(dockerCache{Time: now.UnixMilli(), Containers: out}); err == nil {
			_ = os.WriteFile(filepath.Join(storageDir, dockerCacheFile), b, 0o644)
		}
	}
	return out
}

func loadProcCounters(dir string) *procCounters {
	if dir == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, procCountersFile))
	if err != nil {
		return nil
	}
	var c procCounters
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	if time.Since(time.UnixMilli(c.Time)) > counterMaxAge {
		return nil
	}
	return &c
}

func saveProcCounters(dir string, c *procCounters) {
	if dir == "" || c == nil {
		return
	}
	if b, err := json.Marshal(c); err == nil {
		_ = os.WriteFile(filepath.Join(dir, procCountersFile), b, 0o644)
	}
}

func truncateCmd(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
