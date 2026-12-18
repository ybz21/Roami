package sessionipc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	sessioncoord "github.com/ybz21/Roami/internal/session/coord"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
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

func startTestIPCHost(t *testing.T, root, hostID string) (*Server, EndpointDescriptor) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := sessionhost.NewHost(sessionhost.Config{HostID: hostID})
	t.Cleanup(func() { h.Shutdown(context.Background()) })
	srv, err := NewServer(h, root)
	if err != nil {
		t.Fatalf("NewServer(%s): %v", hostID, err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(ctx) }()
	return srv, srv.Descriptor()
}

func TestReconcileRetiredHostsNeverRetiresIPCReachableHostAcrossPIDNamespaces(t *testing.T) {
	root := t.TempDir()
	coord, err := sessioncoord.Open(filepath.Join(root, "session-host.db"))
	if err != nil {
		t.Fatalf("open coord db: %v", err)
	}
	defer coord.Close()

	_, desc := startTestIPCHost(t, root, "host-ns-live")
	descPath := filepath.Join(root, "hosts", "host-ns-live.json")
	if err := WriteEndpointDescriptor(descPath, desc); err != nil {
		t.Fatal(err)
	}
	if err := coord.RegisterHost(sessioncoord.HostRecord{
		HostID:    "host-ns-live",
		PID:       99999995, // Simulate host PID invisible inside a sandbox PID namespace.
		ProcessID: "other-ns:99999995:1",
		Endpoint:  desc.Address,
		TokenPath: descPath,
		State:     sessioncoord.HostStateDraining,
	}); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(root, "", "")
	defer mgr.Close()

	retired := mgr.ReconcileRetiredHosts([]string{"host-ns-live"})
	if len(retired) != 0 {
		t.Fatalf("IPC-reachable host must not be retired across PID namespaces, got %v", retired)
	}
	rec, err := coord.Host("host-ns-live")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != sessioncoord.HostStateDraining {
		t.Fatalf("host state = %q, want %q", rec.State, sessioncoord.HostStateDraining)
	}
}

func TestReconcileRetiredHostsAndLiveClientsRestoreFalselyRetiredHost(t *testing.T) {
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

	_, desc := startTestIPCHost(t, root, "host-falsely-retired")
	descPath := filepath.Join(root, "hosts", "host-falsely-retired.json")
	if err := WriteEndpointDescriptor(descPath, desc); err != nil {
		t.Fatal(err)
	}
	if err := coord.RegisterHost(sessioncoord.HostRecord{
		HostID:    "host-falsely-retired",
		PID:       selfPID,
		ProcessID: selfIdentity,
		Endpoint:  desc.Address,
		TokenPath: descPath,
		State:     sessioncoord.HostStateRetired,
	}); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(root, "", "")
	defer mgr.Close()

	clients, err := mgr.LiveHosts(context.Background())
	if err != nil {
		t.Fatalf("LiveHosts: %v", err)
	}
	if _, ok := clients["host-falsely-retired"]; !ok {
		t.Fatalf("LiveHosts should restore and return falsely retired live host, got keys %v", clients)
	}
	rec, err := coord.Host("host-falsely-retired")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != sessioncoord.HostStateDraining {
		t.Fatalf("restored host state = %q, want %q", rec.State, sessioncoord.HostStateDraining)
	}

	// Also verify ReconcileRetiredHosts restores a falsely retired host even with foreign PID.
	if err := coord.RecordHostExit(rec); err != nil {
		t.Fatal(err)
	}
	retired := mgr.ReconcileRetiredHosts([]string{"host-falsely-retired"})
	if len(retired) != 0 {
		t.Fatalf("ReconcileRetiredHosts should restore reachable retired host, got %v", retired)
	}
	rec, err = coord.Host("host-falsely-retired")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != sessioncoord.HostStateDraining {
		t.Fatalf("re-restored host state = %q, want %q", rec.State, sessioncoord.HostStateDraining)
	}
}

func TestIsHostConfirmedGoneRejectsAmbiguousIPCErrors(t *testing.T) {
	root := t.TempDir()
	coord, err := sessioncoord.Open(filepath.Join(root, "session-host.db"))
	if err != nil {
		t.Fatalf("open coord db: %v", err)
	}
	defer coord.Close()

	if _, err := liveHostIdentity(os.Getpid()); err != nil {
		t.Skipf("process identity unavailable on this platform: %v", err)
	}

	host := sessioncoord.HostRecord{
		HostID:    "host-ambiguous",
		PID:       99999996,
		ProcessID: "dead:99999996:1",
		State:     sessioncoord.HostStateDraining,
	}
	mgr := NewManager(root, "", "")
	defer mgr.Close()

	for _, err := range []error{
		context.DeadlineExceeded,
		context.Canceled,
		os.ErrPermission,
		syscall.EACCES,
		syscall.EPERM,
	} {
		if mgr.isHostConfirmedGone(context.Background(), coord, host, err) {
			t.Fatalf("ambiguous IPC error %v must not confirm host gone", err)
		}
	}
	if !mgr.isHostConfirmedGone(context.Background(), coord, host, syscall.ECONNREFUSED) {
		t.Fatal("ECONNREFUSED with missing PID should confirm host gone")
	}
}
