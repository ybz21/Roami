package memguard

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var processClockHz = sync.OnceValue(func() uint64 {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "getconf", "CLK_TCK").Output()
	if err != nil {
		return 0
	}
	hz, _ := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	return hz
})

func (target sessionProcessScope) inspectDescendants(ctx context.Context, rows map[int]Process, usage *ProcessUsage) error {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	type child struct {
		pid   int
		start string
	}
	children := make(map[int][]child)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		parent, _, start, err := processStat(string(stat))
		if err == nil {
			children[parent] = append(children[parent], child{pid, start})
		}
	}

	hz := processClockHz()
	seen := make(map[int]bool)
	pending := make([]child, 0, len(target.unscoped))
	for _, root := range target.unscoped {
		pending = append(pending, child{root.PID, root.Start})
	}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if seen[next.pid] {
			continue
		}
		seen[next.pid] = true
		p, err := readProcess(next.pid)
		if err != nil || p.Start != next.start {
			continue
		}
		pending = append(pending, children[p.PID]...)
		if _, ok := rows[p.PID]; ok {
			continue
		}
		p.Protected, p.ReadOnly = target.panes[p.PID], true
		rows[p.PID] = p
		if hz > 0 {
			usage.CPU = append(usage.CPU, CPUCounter{
				ID:           strconv.Itoa(p.PID) + ":" + p.Start,
				Microseconds: p.cpuTicks * 1000000 / hz,
			})
		}
	}
	return nil
}
