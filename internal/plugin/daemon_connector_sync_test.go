package plugin

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConnectorSyncTargetsFilter(t *testing.T) {
	plugins := []RegisteredPlugin{
		{
			Enabled: true,
			Manifest: Manifest{
				ID:       "roam.im-bridge",
				Name:     "im-bridge",
				Category: "connector",
				Contributes: Contribs{
					Commands: []CommandContrib{{ID: "im-bridge.sync"}, {ID: "im-bridge.query"}},
				},
			},
		},
		{
			Enabled: true,
			Manifest: Manifest{
				ID:       "acme.mail-bridge",
				Name:     "mail-bridge",
				Category: "connector",
				Contributes: Contribs{
					Commands: []CommandContrib{{ID: "mail-bridge.sync"}},
				},
			},
		},
		{
			Enabled: false,
			Manifest: Manifest{
				ID:       "roam.disabled-conn",
				Name:     "disabled-conn",
				Category: "connector",
				Contributes: Contribs{
					Commands: []CommandContrib{{ID: "disabled-conn.sync"}},
				},
			},
		},
		{
			Enabled: true,
			Manifest: Manifest{
				ID:       "roam.no-sync-conn",
				Name:     "no-sync-conn",
				Category: "connector",
				Contributes: Contribs{
					Commands: []CommandContrib{{ID: "no-sync-conn.query"}},
				},
			},
		},
		{
			Enabled: true,
			Manifest: Manifest{
				ID:       "roam.wrong-prefix",
				Name:     "wrong-prefix",
				Category: "connector",
				Contributes: Contribs{
					Commands: []CommandContrib{{ID: "other.sync"}},
				},
			},
		},
		{
			Enabled: true,
			Manifest: Manifest{
				ID:       "roam.ext-with-sync",
				Name:     "ext-with-sync",
				Category: "extension",
				Contributes: Contribs{
					Commands: []CommandContrib{{ID: "ext-with-sync.sync"}},
				},
			},
		},
	}

	targets := connectorSyncTargets(plugins)
	if len(targets) != 2 {
		t.Fatalf("expected 2 connector sync targets, got %d: %+v", len(targets), targets)
	}
	if targets[0].plugin.Manifest.ID != "roam.im-bridge" || targets[0].handler != "sync" {
		t.Fatalf("unexpected target[0]: %+v", targets[0])
	}
	if targets[1].plugin.Manifest.ID != "acme.mail-bridge" || targets[1].handler != "sync" {
		t.Fatalf("unexpected target[1]: %+v", targets[1])
	}
}

func TestConnectorSyncSchedulerSingleFlightAndInterval(t *testing.T) {
	conn := RegisteredPlugin{
		Enabled: true,
		Manifest: Manifest{
			ID:       "acme.calendar",
			Name:     "calendar",
			Category: "connector",
			Contributes: Contribs{
				Commands: []CommandContrib{{ID: "calendar.sync"}},
			},
		},
	}

	startedCh := make(chan struct{}, 4)
	releaseCh := make(chan struct{})
	var calls atomic.Int32
	var gotHandler string
	var gotTimeout time.Duration
	var metaMu sync.Mutex

	startTime := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	sched := &connectorSyncScheduler{
		listPlugins: func() ([]RegisteredPlugin, error) {
			return []RegisteredPlugin{conn}, nil
		},
		run: func(p RegisteredPlugin, handler string, timeout time.Duration) error {
			metaMu.Lock()
			gotHandler = handler
			gotTimeout = timeout
			metaMu.Unlock()
			calls.Add(1)
			startedCh <- struct{}{}
			<-releaseCh
			return nil
		},
		interval: connectorSyncInterval,
		timeout:  connectorSyncTimeout,
		nextRun:  startTime.Add(connectorSyncInitialDelay),
		inFlight: map[string]bool{},
	}

	// Before initial 10s delay: should not trigger.
	if n := sched.maybeTick(startTime.Add(9 * time.Second)); n != 0 {
		t.Fatalf("expected 0 runs before initial delay, got %d", n)
	}

	// At initial 10s delay: triggers first run in background goroutine.
	t1 := startTime.Add(10 * time.Second)
	if n := sched.maybeTick(t1); n != 1 {
		t.Fatalf("expected 1 run at initial delay, got %d", n)
	}
	select {
	case <-startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("first sync run did not start")
	}

	// Single-flight guard: while first run is still blocked, next interval tick must skip.
	t2 := t1.Add(connectorSyncInterval)
	if n := sched.maybeTick(t2); n != 0 {
		t.Fatalf("expected single-flight to skip overlapping run, got %d", n)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected exactly 1 call while in-flight, got %d", calls.Load())
	}

	// Release first run and wait for inFlight cleanup.
	close(releaseCh)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sched.mu.Lock()
		busy := sched.inFlight[conn.Manifest.ID]
		sched.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Next interval tick after completion should trigger a second run.
	t3 := t2.Add(connectorSyncInterval)
	if n := sched.maybeTick(t3); n != 1 {
		t.Fatalf("expected 1 run after previous finished, got %d", n)
	}
	select {
	case <-startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("second sync run did not start")
	}

	metaMu.Lock()
	defer metaMu.Unlock()
	if gotHandler != "sync" {
		t.Fatalf("expected handler=sync, got %q", gotHandler)
	}
	if gotTimeout != 90*time.Second {
		t.Fatalf("expected timeout=90s, got %v", gotTimeout)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 total calls, got %d", calls.Load())
	}
}
