package sessionipc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	sessioncoord "github.com/ybz21/Roami/internal/session/coord"
)

func TestReconcileRetiredHostsMarksDeadHostAndPreservesLiveHost(t *testing.T) {
	root := t.TempDir()
	coord, err := sessioncoord.Open(filepath.Join(root, "session-host.db"))
	if err != nil {
		t.Fatalf("open coord db: %v", err)
	}
	defer coord.Close()

	selfPID := os.Getpid()
	selfIdentity, err := liveHostIdentity(selfPID)
	if err != nil || selfIdentity == "" {
		t.Skipf("process identity unavailable on this platform: %v", err)
	}

	if err := coord.RegisterHost(sessioncoord.HostRecord{
		HostID:    "host-already-retired",
		PID:       99999991,
		ProcessID: "dead:99999991:1",
		State:     sessioncoord.HostStateRetired,
	}); err != nil {
		t.Fatal(err)
	}
	if err := coord.RegisterHost(sessioncoord.HostRecord{
		HostID:    "host-dead-pid",
		PID:       99999992,
		ProcessID: "dead:99999992:1",
		State:     sessioncoord.HostStateDraining,
	}); err != nil {
		t.Fatal(err)
	}
	if err := coord.RegisterHost(sessioncoord.HostRecord{
		HostID:    "host-live-self",
		PID:       selfPID,
		ProcessID: selfIdentity,
		State:     sessioncoord.HostStateActive,
	}); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(root, "", "")
	defer mgr.Close()

	retired := mgr.ReconcileRetiredHosts([]string{"host-already-retired", "host-dead-pid", "host-live-self", "host-unregistered"})
	slices.Sort(retired)
	want := []string{"host-already-retired", "host-dead-pid"}
	if !slices.Equal(retired, want) {
		t.Fatalf("ReconcileRetiredHosts = %v, want %v", retired, want)
	}

	deadRec, err := coord.Host("host-dead-pid")
	if err != nil {
		t.Fatal(err)
	}
	if deadRec.State != sessioncoord.HostStateRetired {
		t.Fatalf("dead host state = %q, want %q", deadRec.State, sessioncoord.HostStateRetired)
	}
	liveRec, err := coord.Host("host-live-self")
	if err != nil {
		t.Fatal(err)
	}
	if liveRec.State != sessioncoord.HostStateActive {
		t.Fatalf("live host state = %q, want %q", liveRec.State, sessioncoord.HostStateActive)
	}
}

func TestExistingRouterReturnsNoActiveHostWhenActiveHostDied(t *testing.T) {
	root := t.TempDir()
	coord, err := sessioncoord.Open(filepath.Join(root, "session-host.db"))
	if err != nil {
		t.Fatalf("open coord db: %v", err)
	}
	defer coord.Close()

	if _, err := liveHostIdentity(os.Getpid()); err != nil {
		t.Skipf("process identity unavailable on this platform: %v", err)
	}

	if err := coord.RegisterHost(sessioncoord.HostRecord{
		HostID:    "host-dead-active",
		PID:       99999993,
		ProcessID: "dead:99999993:1",
		Endpoint:  filepath.Join(root, "run", "missing.sock"),
		TokenPath: filepath.Join(root, "hosts", "host-dead-active.json"),
		State:     sessioncoord.HostStateReady,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.SwitchHost("host-dead-active", "", 0, sessioncoord.DefaultMaxDrainingHosts); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(root, "", "")
	defer mgr.Close()

	router, err := mgr.ExistingRouter(context.Background())
	if !errors.Is(err, ErrNoActiveHost) || router != nil {
		t.Fatalf("ExistingRouter = (%v, %v), want (nil, ErrNoActiveHost)", router, err)
	}
	rec, err := coord.Host("host-dead-active")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != sessioncoord.HostStateRetired {
		t.Fatalf("dead active host state = %q, want %q", rec.State, sessioncoord.HostStateRetired)
	}
}
