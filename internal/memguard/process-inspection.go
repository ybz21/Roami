package memguard

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type ProcessSnapshot struct {
	Processes []Process    `json:"processes"`
	Usage     ProcessUsage `json:"usage"`
	Partial   bool         `json:"partial,omitempty"`
}

type ProcessUsage struct {
	MemoryBytes     int64        `json:"memoryBytes"`
	MemoryEstimated bool         `json:"memoryEstimated,omitempty"`
	SwapBytes       *int64       `json:"swapBytes,omitempty"`
	SampledAt       int64        `json:"sampledAt"`
	CPU             []CPUCounter `json:"cpu,omitempty"`
}

type CPUCounter struct {
	ID           string `json:"id"`
	Microseconds uint64 `json:"microseconds"`
}

type NativeProcessRoot struct {
	PID   int
	Start string
}

type sessionProcessScope struct {
	panes    map[int]bool
	scopes   map[string]bool
	unscoped []NativeProcessRoot
}

func Processes(panes []int) ([]Process, error) {
	snapshot, err := InspectProcesses(context.Background(), panes)
	return snapshot.Processes, err
}

func InspectProcesses(ctx context.Context, panes []int) (ProcessSnapshot, error) {
	scopes, err := processScopes(panes)
	if err != nil {
		return ProcessSnapshot{}, err
	}
	return (sessionProcessScope{panes: protectedPanes(panes), scopes: scopes}).inspect(ctx)
}

func InspectNativeProcesses(ctx context.Context, roots []NativeProcessRoot) (ProcessSnapshot, error) {
	target, err := nativeProcessScope(roots)
	if err != nil {
		return ProcessSnapshot{}, err
	}
	snapshot, err := target.inspect(ctx)
	if err != nil {
		return ProcessSnapshot{}, err
	}
	if err := verifyNativeRoots(roots); err != nil {
		return ProcessSnapshot{}, err
	}
	return snapshot, nil
}

func StopNativeProcess(roots []NativeProcessRoot, pid int, start string, force bool) error {
	target, err := nativeProcessScope(roots)
	if err != nil {
		return err
	}
	if pid <= 1 || target.panes[pid] {
		return fmt.Errorf("SESSION_PROCESS_PROTECTED")
	}
	return signalProcess(pid, start, force, target.scopes)
}

func protectedPanes(panes []int) map[int]bool {
	protected := map[int]bool{os.Getpid(): true}
	for _, pid := range panes {
		protected[pid] = true
	}
	return protected
}

func verifyNativeRoots(roots []NativeProcessRoot) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("SESSION_PROCESS_UNAVAILABLE")
	}
	for _, root := range roots {
		if root.PID <= 1 || root.PID == os.Getpid() || root.Start == "" {
			return fmt.Errorf("SESSION_PROCESS_UNAVAILABLE")
		}
		stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(root.PID), "stat"))
		_, _, start, statErr := processStat(string(stat))
		if err != nil || statErr != nil || start != root.Start {
			return fmt.Errorf("SESSION_PROCESS_STALE")
		}
	}
	return nil
}

func nativeProcessScope(roots []NativeProcessRoot) (sessionProcessScope, error) {
	if err := verifyNativeRoots(roots); err != nil {
		return sessionProcessScope{}, err
	}
	caller := cgroupDir(os.Getpid())
	target := sessionProcessScope{panes: protectedPanes(nil), scopes: map[string]bool{}}
	for _, root := range roots {
		target.panes[root.PID] = true
		dir := cgroupDir(root.PID)
		base := filepath.Base(dir)
		if dir != "" && strings.HasPrefix(base, "roami-native-pane-") && strings.HasSuffix(base, ".scope") &&
			caller != dir && !strings.HasPrefix(caller, dir+"/") {
			target.scopes[dir] = true
		} else {
			target.unscoped = append(target.unscoped, root)
		}
	}
	return target, nil
}

func (target sessionProcessScope) inspect(ctx context.Context) (ProcessSnapshot, error) {
	result := ProcessSnapshot{Processes: []Process{}}
	rows := make(map[int]Process)
	completeMemory := len(target.unscoped) == 0
	completeSwap := completeMemory
	var swapBytes int64
	for dir := range target.scopes {
		if err := ctx.Err(); err != nil {
			return ProcessSnapshot{}, err
		}
		pids, err := scopeProcesses(dir)
		if err != nil {
			return ProcessSnapshot{}, fmt.Errorf("SESSION_PROCESS_UNAVAILABLE: %w", err)
		}
		for _, pid := range pids {
			if p, err := readProcess(pid); err == nil && inProcessScopes(pid, target.scopes) {
				p.Protected = target.panes[pid]
				rows[pid] = p
			}
		}
		if memory, ok := readInt(filepath.Join(dir, "memory.current")); ok {
			result.Usage.MemoryBytes += memory
		} else {
			completeMemory = false
		}
		if swap, ok := readInt(filepath.Join(dir, "memory.swap.current")); ok {
			swapBytes += swap
		} else {
			completeSwap = false
		}
		if cpu, ok := statField(filepath.Join(dir, "cpu.stat"), "usage_usec"); ok && cpu >= 0 {
			result.Usage.CPU = append(result.Usage.CPU, CPUCounter{ID: dir, Microseconds: uint64(cpu)})
		}
	}
	if len(target.unscoped) > 0 {
		if err := target.inspectDescendants(ctx, rows, &result.Usage); err != nil {
			return ProcessSnapshot{}, err
		}
	}
	if !completeMemory {
		result.Usage.MemoryBytes = 0
		result.Usage.MemoryEstimated = true
	}
	if !completeSwap {
		swapBytes = 0
	}
	for _, row := range rows {
		result.Processes = append(result.Processes, row)
		if !completeMemory {
			result.Usage.MemoryBytes += row.RSS
		}
		if !completeSwap {
			swapBytes += row.Swap
		}
	}
	result.Usage.SwapBytes = &swapBytes
	sort.Slice(result.Processes, func(i, j int) bool { return result.Processes[i].PID < result.Processes[j].PID })
	sort.Slice(result.Usage.CPU, func(i, j int) bool { return result.Usage.CPU[i].ID < result.Usage.CPU[j].ID })
	result.Usage.SampledAt = time.Now().UnixMilli()
	return result, nil
}
