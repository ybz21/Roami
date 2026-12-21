package server

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/memguard"
	memrelief "github.com/ybz21/Roami/internal/memguard/relief"
	memthrottle "github.com/ybz21/Roami/internal/memguard/throttle"
	"github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

const (
	memoryPatrolInterval        = 60 * time.Second
	memoryPatrolTickTimeout     = 30 * time.Second
	memoryPatrolMaxIdleReclaims = 2
)

type scopeSample struct {
	scope  string
	cur    int64
	swap   int64
	high   int64
	limit  int64
	paused bool
	ok     bool
}

type memoryPatrol struct {
	interval        time.Duration
	tickTimeout     time.Duration
	maxIdleReclaims int
	now             func() time.Time
	backend         sessionbackend.SessionBackend
	thresholds      func() memthrottle.Thresholds
	probeHost       func() memthrottle.Host
	probeScope      func(pid int) scopeSample
	applyThrottle   func([]memthrottle.Decision) []memthrottle.Decision
	reclaimSession  func(sessionbackend.SessionState) (memrelief.State, error)
	compactSession  func(context.Context, sessionbackend.SessionState) (memrelief.State, error)
	reclaimEnabled  func() bool
	compactEnabled  func() bool
	reliefState     func(sessionID string) memrelief.State
	resumeGrace     func(sessionID string) bool
	stalledLogged   bool
}

func startMemoryPatrol(ctx context.Context, cfg Config) <-chan struct{} {
	done := make(chan struct{})
	if cfg.NativeSessionBackend == nil || cfg.DataDir == "" {
		close(done)
		return done
	}
	patrol := newMemoryPatrol(cfg)
	go func() {
		defer close(done)
		patrol.serve(ctx)
	}()
	return done
}

func newMemoryPatrol(cfg Config) *memoryPatrol {
	rt := runtime.Runtime{
		DataDir: cfg.DataDir,
		EnvFile: filepath.Join(cfg.DataDir, "env"),
		Now:     time.Now,
	}
	backend := cfg.NativeSessionBackend
	return &memoryPatrol{
		interval:        memoryPatrolInterval,
		tickTimeout:     memoryPatrolTickTimeout,
		maxIdleReclaims: memoryPatrolMaxIdleReclaims,
		now:             time.Now,
		backend:         backend,
		thresholds:      memthrottle.FromEnv,
		probeHost:       probeHostMemory,
		probeScope:      probeNativeScope,
		applyThrottle: func(ds []memthrottle.Decision) []memthrottle.Decision {
			return memthrottle.Apply(ds, memthrottle.Cgroup())
		},
		reclaimSession: func(state sessionbackend.SessionState) (memrelief.State, error) {
			return rt.ReclaimNativeSession(state, true)
		},
		compactSession: func(ctx context.Context, state sessionbackend.SessionState) (memrelief.State, error) {
			return rt.CompactNativeSession(ctx, backend, state, true)
		},
		reclaimEnabled: func() bool {
			return rt.MemoryRecoveryEnabled(runtime.MemoryReclaimEnv)
		},
		compactEnabled: func() bool {
			return rt.MemoryRecoveryEnabled(runtime.MemoryCompactEnv)
		},
		reliefState: rt.MemoryReliefState,
		resumeGrace: rt.MemoryResumeGrace,
	}
}

func (p *memoryPatrol) serve(ctx context.Context) {
	interval := p.interval
	if interval <= 0 {
		interval = memoryPatrolInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			timeout := p.tickTimeout
			if timeout <= 0 {
				timeout = memoryPatrolTickTimeout
			}
			tickCtx, cancel := context.WithTimeout(ctx, timeout)
			p.runOnce(tickCtx)
			cancel()
		}
	}
}

// runOnce samples live native pane scopes and host memory, then applies
// non-destructive pressure throttling, idle zram reclaim, and idle /compact.
// It never exits, stops, or kills any agent process.
func (p *memoryPatrol) runOnce(ctx context.Context) {
	if p.backend == nil || ctx.Err() != nil {
		return
	}
	summaries, err := p.backend.List(ctx)
	if err != nil || len(summaries) == 0 {
		return
	}

	now := p.now()
	throttleSamples := make([]memthrottle.Sample, 0, len(summaries))
	reliefSamples := make([]memrelief.Sample, 0, len(summaries))
	stateByID := make(map[string]sessionbackend.SessionState, len(summaries))

	for _, row := range summaries {
		if ctx.Err() != nil {
			return
		}
		if row.Status != sessionbackend.StatusAlive {
			continue
		}
		state, err := p.backend.Observe(ctx, row.ID)
		if err != nil || state.Status != sessionbackend.StatusAlive {
			continue
		}
		tSample, paused, ok := p.sampleSession(state)
		if !ok {
			continue
		}
		idle := sessionIdleDuration(state, now)
		throttleSamples = append(throttleSamples, tSample)
		reliefSamples = append(reliefSamples, memrelief.Sample{
			Name:     state.SessionID,
			Current:  tSample.Cur,
			Limit:    tSample.Max,
			Attached: state.Attached,
			Idle:     idle,
			Paused:   paused,
			Grace:    p.resumeGrace(state.SessionID),
			State:    p.reliefState(state.SessionID),
		})
		stateByID[state.SessionID] = state
	}

	if len(throttleSamples) == 0 {
		return
	}

	host := p.probeHost()
	thresholds := p.thresholds()

	// 1) High-pressure soft-limit throttle (memory.high) and automatic release.
	touchedReclaim := make(map[string]bool)
	if decisions := memthrottle.Plan(host, thresholds, throttleSamples); len(decisions) > 0 {
		for _, d := range p.applyThrottle(decisions) {
			if d.Reclaim > 0 {
				touchedReclaim[d.Session] = true
				log.Printf("memory-patrol: pressure reclaim session=%s bytes=%d", d.Session, d.Reclaim)
			} else if d.Brake {
				touchedReclaim[d.Session] = true
				log.Printf("memory-patrol: brake session=%s memory.high=%d", d.Session, d.High)
			} else {
				log.Printf("memory-patrol: release brake session=%s memory.high=%d", d.Session, d.High)
			}
		}
	}

	if memthrottle.Stalled(host, thresholds, throttleSamples) {
		if !p.stalledLogged {
			log.Printf("memory-patrol: pressure stalled (avail=%d/%d swapFree=%d compressed=%v)", host.Avail, host.Total, host.SwapFree, host.Compressed)
			p.stalledLogged = true
		}
	} else {
		p.stalledLogged = false
	}

	// 2) Proactive idle zram reclaim for detached sessions idle > 15m and > 128MiB.
	if p.reclaimEnabled() && host.SwapFree > 0 {
		idleCandidates := make([]memrelief.Sample, 0, len(reliefSamples))
		for _, s := range reliefSamples {
			if !touchedReclaim[s.Name] {
				idleCandidates = append(idleCandidates, s)
			}
		}
		for _, id := range memrelief.IdleReclaimTargets(idleCandidates, host.SwapFree, now, p.maxIdleReclaims) {
			if ctx.Err() != nil {
				return
			}
			res, err := p.reclaimSession(stateByID[id])
			if err != nil {
				log.Printf("memory-patrol: idle reclaim session=%s err=%v", id, err)
				continue
			}
			if res.ReclaimStatus == "done" {
				log.Printf("memory-patrol: idle reclaim session=%s reclaimed=%d swapDelta=%d", id, res.Reclaimed, res.SwapDelta)
			}
		}
	}

	// 3) Automatic /compact for detached idle sessions at an empty prompt.
	if p.compactEnabled() {
		for _, id := range memrelief.IdleCompactTargets(reliefSamples, now) {
			if ctx.Err() != nil {
				return
			}
			res, err := p.compactSession(ctx, stateByID[id])
			if err != nil {
				if !strings.Contains(err.Error(), "MEMORY_COMPACT_UNSUPPORTED") &&
					!strings.Contains(err.Error(), "MEMORY_COMPACT_DEFERRED") {
					log.Printf("memory-patrol: idle compact session=%s err=%v", id, err)
				}
				continue
			}
			if res.CompactStatus == "requested" {
				log.Printf("memory-patrol: idle compact requested session=%s", id)
				break
			}
		}
	}
}

func (p *memoryPatrol) sampleSession(state sessionbackend.SessionState) (memthrottle.Sample, bool, bool) {
	seen := make(map[string]bool)
	var (
		pids     []int
		curSum   int64
		swapSum  int64
		maxLimit int64
		minHigh  int64
		paused   bool
	)
	for _, pid := range patrolPanePIDs(state) {
		sc := p.probeScope(pid)
		if !sc.ok || sc.scope == "" || seen[sc.scope] {
			continue
		}
		seen[sc.scope] = true
		pids = append(pids, pid)
		curSum += sc.cur
		swapSum += sc.swap
		if sc.limit > maxLimit {
			maxLimit = sc.limit
		}
		if sc.high > 0 && (minHigh == 0 || sc.high < minHigh) {
			minHigh = sc.high
		}
		if sc.paused {
			paused = true
		}
	}
	if len(pids) == 0 {
		return memthrottle.Sample{}, false, false
	}
	label := state.Label
	if label == "" {
		label = state.SessionID
	}
	return memthrottle.Sample{
		Session: state.SessionID,
		Label:   label,
		PIDs:    pids,
		Cur:     curSum,
		Swap:    swapSum,
		High:    minHigh,
		Max:     maxLimit,
	}, paused, true
}

func patrolPanePIDs(state sessionbackend.SessionState) []int {
	if len(state.PaneProcesses) > 0 {
		pids := make([]int, 0, len(state.PaneProcesses))
		for _, proc := range state.PaneProcesses {
			if proc.PID > 0 {
				pids = append(pids, proc.PID)
			}
		}
		return pids
	}
	if state.PID > 0 {
		return []int{state.PID}
	}
	return nil
}

func sessionIdleDuration(state sessionbackend.SessionState, now time.Time) time.Duration {
	last := state.LastActivityAt
	if last.IsZero() {
		last = state.CreatedAt
	}
	if last.IsZero() || !now.After(last) {
		return 0
	}
	return now.Sub(last)
}

func probeHostMemory() memthrottle.Host {
	room := memthrottle.ProbeSwapRoom()
	return memthrottle.Host{
		Total:      memguard.TotalMemory(),
		Avail:      memguard.AvailableMemory(),
		SwapFree:   room.Free,
		Compressed: room.Compressed,
	}
}

func probeNativeScope(pid int) scopeSample {
	scope := memguard.ScopeOf(pid)
	if scope == "" {
		return scopeSample{}
	}
	cur, _, ok := memguard.Current(pid)
	if !ok {
		return scopeSample{}
	}
	swap, _ := memguard.SwapOf(pid)
	high, _ := memguard.HighOf(pid)
	limit := memguard.Limit(pid)
	paused, _ := memguard.FreezeState(pid)
	return scopeSample{
		scope:  scope,
		cur:    cur,
		swap:   swap,
		high:   high,
		limit:  limit,
		paused: paused,
		ok:     true,
	}
}
