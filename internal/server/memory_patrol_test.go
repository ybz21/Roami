package server

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/memguard"
	memrelief "github.com/ybz21/Roami/internal/memguard/relief"
	memthrottle "github.com/ybz21/Roami/internal/memguard/throttle"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type stubPatrolBackend struct {
	sessionbackend.SessionBackend
	summaries   []sessionbackend.SessionSummary
	states      map[string]sessionbackend.SessionState
	closeCalled []string
}

func (s *stubPatrolBackend) List(context.Context) ([]sessionbackend.SessionSummary, error) {
	return s.summaries, nil
}

func (s *stubPatrolBackend) Observe(_ context.Context, id string) (sessionbackend.SessionState, error) {
	return s.states[id], nil
}

func (s *stubPatrolBackend) Close(_ context.Context, id string) error {
	s.closeCalled = append(s.closeCalled, id)
	return nil
}

func TestMemoryPatrolIdleReclaimAndCompact(t *testing.T) {
	now := time.Unix(100_000, 0)
	const MiB = int64(1) << 20
	const GiB = int64(1) << 30

	backend := &stubPatrolBackend{
		summaries: []sessionbackend.SessionSummary{
			{ID: "idle-agy", Status: sessionbackend.StatusAlive},
			{ID: "idle-claude", Status: sessionbackend.StatusAlive},
			{ID: "attached-big", Status: sessionbackend.StatusAlive},
			{ID: "active-big", Status: sessionbackend.StatusAlive},
			{ID: "idle-small", Status: sessionbackend.StatusAlive},
			{ID: "dead", Status: sessionbackend.StatusExited},
		},
		states: map[string]sessionbackend.SessionState{
			"idle-agy": {
				SessionID:      "idle-agy",
				Status:         sessionbackend.StatusAlive,
				Attached:       0,
				LastActivityAt: now.Add(-25 * time.Minute),
				PID:            101,
			},
			"idle-claude": {
				SessionID:      "idle-claude",
				Status:         sessionbackend.StatusAlive,
				Attached:       0,
				LastActivityAt: now.Add(-20 * time.Minute),
				PID:            102,
			},
			"attached-big": {
				SessionID:      "attached-big",
				Status:         sessionbackend.StatusAlive,
				Attached:       1,
				LastActivityAt: now.Add(-30 * time.Minute),
				PID:            103,
			},
			"active-big": {
				SessionID:      "active-big",
				Status:         sessionbackend.StatusAlive,
				Attached:       0,
				LastActivityAt: now.Add(-5 * time.Minute),
				PID:            104,
			},
			"idle-small": {
				SessionID:      "idle-small",
				Status:         sessionbackend.StatusAlive,
				Attached:       0,
				LastActivityAt: now.Add(-45 * time.Minute),
				PID:            105,
			},
		},
	}

	scopes := map[int]scopeSample{
		101: {scope: "roami-native-pane-101.scope", cur: 600 * MiB, limit: 12 * GiB, high: 9 * GiB, ok: true},
		102: {scope: "roami-native-pane-102.scope", cur: 350 * MiB, limit: 12 * GiB, high: 9 * GiB, ok: true},
		103: {scope: "roami-native-pane-103.scope", cur: 700 * MiB, limit: 12 * GiB, high: 9 * GiB, ok: true},
		104: {scope: "roami-native-pane-104.scope", cur: 700 * MiB, limit: 12 * GiB, high: 9 * GiB, ok: true},
		105: {scope: "roami-native-pane-105.scope", cur: 100 * MiB, limit: 12 * GiB, high: 9 * GiB, ok: true},
	}

	var reclaimed []string
	var compacted []string
	var throttled []memthrottle.Decision

	p := &memoryPatrol{
		maxIdleReclaims: 2,
		now:             func() time.Time { return now },
		backend:         backend,
		thresholds:      memthrottle.Defaults,
		probeHost: func() memthrottle.Host {
			return memthrottle.Host{Total: 32 * GiB, Avail: 12 * GiB, SwapFree: 4 * GiB, Compressed: true}
		},
		probeScope: func(pid int) scopeSample { return scopes[pid] },
		applyThrottle: func(ds []memthrottle.Decision) []memthrottle.Decision {
			throttled = append(throttled, ds...)
			return ds
		},
		reclaimSession: func(st sessionbackend.SessionState) (memrelief.State, error) {
			reclaimed = append(reclaimed, st.SessionID)
			return memrelief.State{ReclaimStatus: "done", Reclaimed: 64 * MiB, SwapDelta: 64 * MiB}, nil
		},
		compactSession: func(_ context.Context, st sessionbackend.SessionState) (memrelief.State, error) {
			compacted = append(compacted, st.SessionID)
			if st.SessionID == "idle-agy" {
				return memrelief.State{CompactStatus: "unsupported"}, nil
			}
			return memrelief.State{CompactStatus: "requested"}, nil
		},
		reclaimEnabled: func() bool { return true },
		compactEnabled: func() bool { return true },
		reliefState:    func(string) memrelief.State { return memrelief.State{} },
		resumeGrace:    func(string) bool { return false },
	}

	p.runOnce(context.Background())

	if len(throttled) != 0 {
		t.Fatalf("expected no throttle when host memory is ample, got %+v", throttled)
	}
	if !slices.Equal(reclaimed, []string{"active-big", "idle-agy"}) {
		t.Fatalf("reclaimed = %v, want [active-big idle-agy]", reclaimed)
	}
	if !slices.Equal(compacted, []string{"idle-agy", "idle-claude"}) {
		t.Fatalf("compacted = %v, want [idle-agy idle-claude] (skip unsupported, stop after first requested)", compacted)
	}
	if len(backend.closeCalled) != 0 {
		t.Fatalf("patrol must never close sessions, closed: %v", backend.closeCalled)
	}
}

func TestMemoryPatrolPressureThrottleAndAutoRelease(t *testing.T) {
	now := time.Unix(200_000, 0)
	const GiB = int64(1) << 30
	maxCap := 12 * GiB
	defaultHigh := memthrottle.DefaultHigh(maxCap)

	backend := &stubPatrolBackend{
		summaries: []sessionbackend.SessionSummary{
			{ID: "big", Status: sessionbackend.StatusAlive},
			{ID: "other", Status: sessionbackend.StatusAlive},
		},
		states: map[string]sessionbackend.SessionState{
			"big": {
				SessionID:      "big",
				Status:         sessionbackend.StatusAlive,
				Attached:       0,
				LastActivityAt: now.Add(-30 * time.Minute),
				PID:            201,
			},
			"other": {
				SessionID:      "other",
				Status:         sessionbackend.StatusAlive,
				Attached:       1,
				LastActivityAt: now.Add(-1 * time.Minute),
				PID:            202,
			},
		},
	}

	scopes := map[int]scopeSample{
		201: {scope: "roami-native-pane-201.scope", cur: 8 * GiB, swap: 2 * GiB, limit: maxCap, high: defaultHigh, ok: true},
		202: {scope: "roami-native-pane-202.scope", cur: 5 * GiB, swap: 2 * GiB, limit: maxCap, high: defaultHigh, ok: true},
	}

	host := memthrottle.Host{Total: 32 * GiB, Avail: 3 * GiB, SwapFree: 4 * GiB, Compressed: true}
	var applied []memthrottle.Decision
	var idleReclaimed []string

	p := &memoryPatrol{
		maxIdleReclaims: 2,
		now:             func() time.Time { return now },
		backend:         backend,
		thresholds:      memthrottle.Defaults,
		probeHost:       func() memthrottle.Host { return host },
		probeScope:      func(pid int) scopeSample { return scopes[pid] },
		applyThrottle: func(ds []memthrottle.Decision) []memthrottle.Decision {
			applied = append(applied, ds...)
			for _, d := range ds {
				if d.Reclaim == 0 {
					for _, pid := range d.PIDs {
						sc := scopes[pid]
						sc.high = d.High
						scopes[pid] = sc
					}
				}
			}
			return ds
		},
		reclaimSession: func(st sessionbackend.SessionState) (memrelief.State, error) {
			idleReclaimed = append(idleReclaimed, st.SessionID)
			return memrelief.State{ReclaimStatus: "done"}, nil
		},
		compactSession: func(context.Context, sessionbackend.SessionState) (memrelief.State, error) {
			return memrelief.State{CompactStatus: "unsupported"}, nil
		},
		reclaimEnabled: func() bool { return true },
		compactEnabled: func() bool { return false },
		reliefState:    func(string) memrelief.State { return memrelief.State{} },
		resumeGrace:    func(string) bool { return false },
	}

	// Pass 1: High memory pressure -> brakes "big" via memory.high soft limit; skips duplicate idle reclaim on "big".
	p.runOnce(context.Background())
	if len(applied) != 1 || applied[0].Session != "big" || !applied[0].Brake {
		t.Fatalf("expected brake on big, got %+v", applied)
	}
	if float64(scopes[201].high) >= float64(maxCap)*memguard.HighRatio*0.98 {
		t.Fatalf("expected braked memory.high below L1 default, got %d", scopes[201].high)
	}
	if len(idleReclaimed) != 0 {
		t.Fatalf("expected braked session not to be double-reclaimed in same tick, got %v", idleReclaimed)
	}

	// Pass 2: Pressure recovers (Avail >= 20%) -> automatically releases memory.high back to L1 default.
	applied = nil
	host.Avail = 10 * GiB
	p.runOnce(context.Background())
	if len(applied) != 1 || applied[0].Session != "big" || applied[0].Brake || applied[0].High != defaultHigh {
		t.Fatalf("expected release to defaultHigh (%d), got %+v", defaultHigh, applied)
	}
	if scopes[201].high != defaultHigh {
		t.Fatalf("expected scope high restored to %d, got %d", defaultHigh, scopes[201].high)
	}
	if len(backend.closeCalled) != 0 {
		t.Fatalf("patrol must never close sessions, closed: %v", backend.closeCalled)
	}
}

func TestMemoryPatrolRespectsSwapFreeAndEnvToggles(t *testing.T) {
	now := time.Unix(300_000, 0)
	const MiB = int64(1) << 20
	const GiB = int64(1) << 30

	backend := &stubPatrolBackend{
		summaries: []sessionbackend.SessionSummary{{ID: "idle-a", Status: sessionbackend.StatusAlive}},
		states: map[string]sessionbackend.SessionState{
			"idle-a": {SessionID: "idle-a", Status: sessionbackend.StatusAlive, LastActivityAt: now.Add(-30 * time.Minute), PID: 301},
		},
	}

	reclaimCalls := 0
	compactCalls := 0
	p := &memoryPatrol{
		maxIdleReclaims: 2,
		now:             func() time.Time { return now },
		backend:         backend,
		thresholds:      memthrottle.Defaults,
		probeHost: func() memthrottle.Host {
			return memthrottle.Host{Total: 32 * GiB, Avail: 12 * GiB, SwapFree: 0, Compressed: false}
		},
		probeScope: func(int) scopeSample {
			return scopeSample{scope: "roami-native-pane-301.scope", cur: 512 * MiB, limit: 12 * GiB, high: 9 * GiB, ok: true}
		},
		applyThrottle: func(ds []memthrottle.Decision) []memthrottle.Decision { return ds },
		reclaimSession: func(sessionbackend.SessionState) (memrelief.State, error) {
			reclaimCalls++
			return memrelief.State{}, nil
		},
		compactSession: func(context.Context, sessionbackend.SessionState) (memrelief.State, error) {
			compactCalls++
			return memrelief.State{}, nil
		},
		reclaimEnabled: func() bool { return true },
		compactEnabled: func() bool { return false },
		reliefState:    func(string) memrelief.State { return memrelief.State{} },
		resumeGrace:    func(string) bool { return false },
	}

	p.runOnce(context.Background())
	if reclaimCalls != 0 || compactCalls != 0 {
		t.Fatalf("expected 0 calls with swapFree=0 and compact disabled, got reclaim=%d compact=%d", reclaimCalls, compactCalls)
	}
}

func TestStartMemoryPatrolLifecycle(t *testing.T) {
	// No backend -> done channel closes immediately.
	done := startMemoryPatrol(context.Background(), Config{})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("expected immediate close when NativeSessionBackend is nil")
	}

	// Active patrol stops cleanly on context cancel.
	ctx, cancel := context.WithCancel(context.Background())
	done = startMemoryPatrol(ctx, Config{
		DataDir:              t.TempDir(),
		NativeSessionBackend: &stubPatrolBackend{},
	})
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("expected patrol goroutine to exit on context cancel")
	}
}

func TestMemoryPatrolBacksOffOnThrashingReclaim(t *testing.T) {
	now := time.Unix(400_000, 0)
	const MiB = int64(1) << 20
	const GiB = int64(1) << 30

	backend := &stubPatrolBackend{
		summaries: []sessionbackend.SessionSummary{{ID: "thrash", Status: sessionbackend.StatusAlive}},
		states: map[string]sessionbackend.SessionState{
			"thrash": {SessionID: "thrash", Status: sessionbackend.StatusAlive, LastActivityAt: now.Add(-30 * time.Minute), PID: 401},
		},
	}

	reclaimCalls := 0
	var lastState memrelief.State
	p := &memoryPatrol{
		maxIdleReclaims: 2,
		now:             func() time.Time { return now },
		backend:         backend,
		thresholds:      memthrottle.Defaults,
		probeHost: func() memthrottle.Host {
			return memthrottle.Host{Total: 32 * GiB, Avail: 14 * GiB, SwapFree: 4 * GiB, Compressed: true}
		},
		probeScope: func(int) scopeSample {
			// RSS keeps bouncing back to 300 MiB right after reclaim.
			return scopeSample{scope: "roami-native-pane-401.scope", cur: 300 * MiB, limit: 12 * GiB, high: 9 * GiB, ok: true}
		},
		applyThrottle: func(ds []memthrottle.Decision) []memthrottle.Decision { return ds },
		reclaimSession: func(sessionbackend.SessionState) (memrelief.State, error) {
			reclaimCalls++
			lastState = memrelief.State{ReclaimAt: now.Unix(), ReclaimStatus: "done", Reclaimed: 20 * MiB, SwapDelta: 20 * MiB}
			return lastState, nil
		},
		compactSession: func(context.Context, sessionbackend.SessionState) (memrelief.State, error) {
			return memrelief.State{}, nil
		},
		reclaimEnabled: func() bool { return true },
		compactEnabled: func() bool { return false },
		reliefState:    func(string) memrelief.State { return lastState },
		resumeGrace:    func(string) bool { return false },
	}

	// Tick 1: first reclaim succeeds.
	p.runOnce(context.Background())
	// Tick 2 (+6m): RSS bounced right back to 300 MiB -> runs once more and triggers 15m backoff.
	now = now.Add(6 * time.Minute)
	p.runOnce(context.Background())
	if reclaimCalls != 2 {
		t.Fatalf("expected 2 reclaim calls before backoff kicks in, got %d", reclaimCalls)
	}
	// Tick 3 (+6m, total +12m < 15m backoff): must be skipped to prevent thrashing.
	now = now.Add(6 * time.Minute)
	p.runOnce(context.Background())
	if reclaimCalls != 2 {
		t.Fatalf("expected thrashing session to be backed off at +6m, got %d calls", reclaimCalls)
	}
	// Tick 4 (+10m, total +16m >= 15m backoff): eligible again.
	now = now.Add(10 * time.Minute)
	p.runOnce(context.Background())
	if reclaimCalls != 3 {
		t.Fatalf("expected session eligible after 15m backoff, got %d calls", reclaimCalls)
	}
}
