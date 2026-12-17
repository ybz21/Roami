package sessionipc

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/coord"
)

type managerBackend struct {
	mgr *Manager
}

var (
	_ sessionbackend.SessionBackend = (*managerBackend)(nil)
	_ sessionbackend.LayoutBackend  = (*managerBackend)(nil)
)

// Backend returns a dynamic SessionBackend + LayoutBackend view over this Manager
// that always follows host_pointer and live draining hosts without freezing a snapshot.
func (m *Manager) Backend() sessionbackend.SessionBackend {
	return &managerBackend{mgr: m}
}

func (b *managerBackend) Kind() sessionbackend.BackendKind { return sessionbackend.BackendNative }

func (b *managerBackend) Capabilities() sessionbackend.CapabilitySet {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if cli, _, err := b.mgr.ConnectExisting(ctx); err == nil {
		return cli.Capabilities()
	}
	return sessionbackend.CapabilitySet{}
}

func (m *Manager) bindOwner(sessionID, hostID string) {
	if sessionID == "" || hostID == "" {
		return
	}
	m.mu.Lock()
	m.owners[sessionID] = hostID
	m.mu.Unlock()
}

func (m *Manager) clearOwner(sessionID, hostID string) {
	m.mu.Lock()
	if hostID == "" || m.owners[sessionID] == hostID {
		delete(m.owners, sessionID)
	}
	m.mu.Unlock()
}

func (m *Manager) cachedOwnerClient(sessionID string) (string, *Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	hostID, ok := m.owners[sessionID]
	if !ok {
		return "", nil
	}
	cli := m.clients[hostID]
	if cli == nil || !cli.isConnected() {
		return hostID, nil
	}
	return hostID, cli
}

func shouldRetryCreate(err error, spec sessionbackend.CreateSpec) bool {
	if errors.Is(err, sessionbackend.ErrStaleGeneration) {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	return spec.OperationID != "" && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.As(err, &opErr))
}

func (b *managerBackend) Create(ctx context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	m := b.mgr
	for attempt := 0; attempt < 2; attempt++ {
		cli, ptr, err := m.ConnectActive(ctx)
		if err != nil {
			return sessionbackend.SessionRef{}, err
		}
		ref, err := cli.Create(ctx, spec)
		if err == nil {
			hostID := ref.HostInstanceID
			if hostID == "" {
				hostID = ptr.CurrentHost
			}
			m.bindOwner(ref.SessionID, hostID)
			return ref, nil
		}
		if attempt == 0 && shouldRetryCreate(err, spec) {
			if !errors.Is(err, sessionbackend.ErrStaleGeneration) {
				m.dropClient(ptr.CurrentHost, cli)
			}
			continue
		}
		return sessionbackend.SessionRef{}, err
	}
	return sessionbackend.SessionRef{}, sessionbackend.ErrStaleGeneration
}

// liveClients returns clients for all live/draining hosts recorded in session-host.db
// without ever spawning a new roami-term process.
func (m *Manager) liveClients(ctx context.Context) (map[string]*Client, error) {
	dbPath := filepath.Join(m.instanceRoot, "session-host.db")
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoActiveHost
	} else if err != nil {
		return nil, err
	}
	coord, err := sessioncoord.OpenContext(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	defer coord.Close()

	ptr, err := coord.Pointer()
	if err != nil {
		return nil, err
	}
	hosts, err := coord.ListHosts()
	if err != nil {
		return nil, err
	}
	clients := make(map[string]*Client)
	var firstErr error
	for _, h := range hosts {
		isCandidate := h.HostID == ptr.CurrentHost || h.State == sessioncoord.HostStateActive || h.State == sessioncoord.HostStateDraining || h.State == sessioncoord.HostStateRetiring
		if !isCandidate || h.State == sessioncoord.HostStateRetired {
			continue
		}
		cli, dialErr := m.clientForHost(ctx, coord, h.HostID)
		if dialErr != nil {
			if isHostProcessGone(h) {
				_ = coord.RecordHostExit(h)
				continue
			}
			if firstErr == nil {
				firstErr = dialErr
			}
			continue
		}
		clients[h.HostID] = cli
	}
	if len(clients) == 0 && firstErr == nil {
		return nil, ErrNoActiveHost
	}
	return clients, firstErr
}

func (b *managerBackend) List(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
	return b.mgr.list(ctx, false)
}

func (b *managerBackend) ListStrict(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
	return b.mgr.list(ctx, true)
}

func (m *Manager) list(ctx context.Context, strict bool) ([]sessionbackend.SessionSummary, error) {
	clients, firstErr := m.liveClients(ctx)
	if errors.Is(firstErr, ErrNoActiveHost) && len(clients) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(clients))
	for k := range clients {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var all []sessionbackend.SessionSummary
	succeeded := 0
	for _, hostID := range keys {
		cli := clients[hostID]
		rows, err := cli.List(ctx)
		if err != nil {
			// Cached mux may have closed after a host retired; re-check once before counting as failure.
			m.dropClient(hostID, cli)
			if coord, openErr := sessioncoord.OpenContext(ctx, filepath.Join(m.instanceRoot, "session-host.db")); openErr == nil {
				rec, hostErr := coord.Host(hostID)
				if hostErr == nil && (rec.State == sessioncoord.HostStateRetired || isHostProcessGone(rec)) {
					if rec.State != sessioncoord.HostStateRetired {
						_ = coord.RecordHostExit(rec)
					}
					_ = coord.Close()
					continue
				}
				if fresh, dialErr := m.dialHostFresh(ctx, coord, hostID); dialErr == nil {
					rows, err = fresh.List(ctx)
				}
				_ = coord.Close()
			}
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		succeeded++
		for _, row := range rows {
			m.bindOwner(row.ID, hostID)
			all = append(all, row)
		}
	}
	if firstErr != nil && (strict || succeeded == 0) {
		return nil, firstErr
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return all, nil
}

func (m *Manager) probeSession(ctx context.Context, sessionID string) (string, *Client, error) {
	clients, dialErr := m.liveClients(ctx)
	if len(clients) == 0 {
		if errors.Is(dialErr, ErrNoActiveHost) {
			return "", nil, sessionbackend.ErrSessionNotFound
		}
		if dialErr != nil {
			return "", nil, dialErr
		}
		return "", nil, sessionbackend.ErrSessionNotFound
	}
	keys := make([]string, 0, len(clients))
	for k := range clients {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var observeErr error
	var retainedKey string
	var retainedCli *Client
	for _, k := range keys {
		st, err := clients[k].Observe(ctx, sessionID)
		if err != nil && !errors.Is(err, sessionbackend.ErrSessionNotFound) {
			observeErr = err
		}
		if err == nil && st.Status == sessionbackend.StatusAlive {
			m.bindOwner(sessionID, k)
			return k, clients[k], nil
		}
		if err == nil && st.SessionID == sessionID && st.Backend == sessionbackend.BackendNative && st.HostInstanceID != "" {
			retainedKey = k
			retainedCli = clients[k]
		}
	}
	if observeErr != nil {
		return "", nil, observeErr
	}
	if retainedCli != nil {
		m.bindOwner(sessionID, retainedKey)
		return retainedKey, retainedCli, nil
	}
	if dialErr != nil && !errors.Is(dialErr, ErrNoActiveHost) {
		return "", nil, dialErr
	}
	return "", nil, sessionbackend.ErrSessionNotFound
}

func (m *Manager) resolve(ctx context.Context, sessionID string) (string, *Client, error) {
	if hostID, cli := m.cachedOwnerClient(sessionID); cli != nil {
		return hostID, cli, nil
	}
	return m.probeSession(ctx, sessionID)
}

func (b *managerBackend) Observe(ctx context.Context, sessionID string) (sessionbackend.SessionState, error) {
	m := b.mgr
	if hostID, cli := m.cachedOwnerClient(sessionID); cli != nil {
		st, err := cli.Observe(ctx, sessionID)
		if err == nil {
			return st, nil
		}
		m.clearOwner(sessionID, hostID)
		if !errors.Is(err, sessionbackend.ErrSessionNotFound) {
			m.dropClient(hostID, cli)
		}
	}
	_, cli, err := m.probeSession(ctx, sessionID)
	if err != nil {
		status := sessionbackend.StatusUnknown
		if errors.Is(err, sessionbackend.ErrSessionNotFound) {
			status = sessionbackend.StatusExited
		}
		return sessionbackend.SessionState{SessionID: sessionID, Backend: sessionbackend.BackendNative, Status: status}, err
	}
	return cli.Observe(ctx, sessionID)
}

func (b *managerBackend) Close(ctx context.Context, sessionID string) error {
	m := b.mgr
	hostID, cli, err := m.resolve(ctx, sessionID)
	if err != nil {
		return err
	}
	err = cli.Close(ctx, sessionID)
	if err == nil {
		m.clearOwner(sessionID, hostID)
	}
	return err
}

func (b *managerBackend) Rename(ctx context.Context, sessionID, label string) error {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return err
	}
	return cli.Rename(ctx, sessionID, label)
}

func (b *managerBackend) Attach(ctx context.Context, target sessionbackend.Target, opts sessionbackend.AttachOpts) (sessionbackend.PaneStream, error) {
	_, cli, err := b.mgr.resolve(ctx, target.SessionID)
	if err != nil {
		return nil, err
	}
	return cli.Attach(ctx, target, opts)
}

func (b *managerBackend) ClaimControl(ctx context.Context, target sessionbackend.Target, clientID string) (sessionbackend.ControlLease, error) {
	_, cli, err := b.mgr.resolve(ctx, target.SessionID)
	if err != nil {
		return sessionbackend.ControlLease{}, err
	}
	return cli.ClaimControl(ctx, target, clientID)
}

func (b *managerBackend) ReleaseControl(ctx context.Context, target sessionbackend.Target, clientID string, controlGen uint64) error {
	_, cli, err := b.mgr.resolve(ctx, target.SessionID)
	if err != nil {
		return err
	}
	return cli.ReleaseControl(ctx, target, clientID, controlGen)
}

func (b *managerBackend) WriteInput(ctx context.Context, target sessionbackend.Target, controlGen uint64, data []byte) error {
	_, cli, err := b.mgr.resolve(ctx, target.SessionID)
	if err != nil {
		return err
	}
	return cli.WriteInput(ctx, target, controlGen, data)
}

func (b *managerBackend) Submit(ctx context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	_, cli, err := b.mgr.resolve(ctx, target.SessionID)
	if err != nil {
		return sessionbackend.SubmitReceipt{}, err
	}
	return cli.Submit(ctx, target, req)
}

func (b *managerBackend) Resize(ctx context.Context, target sessionbackend.Target, controlGen uint64, cols, rows uint16) error {
	_, cli, err := b.mgr.resolve(ctx, target.SessionID)
	if err != nil {
		return err
	}
	return cli.Resize(ctx, target, controlGen, cols, rows)
}

func (b *managerBackend) MoveCursor(ctx context.Context, target sessionbackend.Target, controlGen uint64, col, row int) error {
	_, cli, err := b.mgr.resolve(ctx, target.SessionID)
	if err != nil {
		return err
	}
	return cli.MoveCursor(ctx, target, controlGen, col, row)
}

func (b *managerBackend) Capture(ctx context.Context, target sessionbackend.Target, opts sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	_, cli, err := b.mgr.resolve(ctx, target.SessionID)
	if err != nil {
		return sessionbackend.CaptureResult{}, err
	}
	return cli.Capture(ctx, target, opts)
}

// ── LayoutBackend forwarding ────────────────────────────────────────────────

func (b *managerBackend) NewWindow(ctx context.Context, sessionID string, spec sessionbackend.WindowSpec) (sessionbackend.Window, error) {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return sessionbackend.Window{}, err
	}
	return cli.NewWindow(ctx, sessionID, spec)
}

func (b *managerBackend) ListWindows(ctx context.Context, sessionID string) ([]sessionbackend.Window, error) {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return cli.ListWindows(ctx, sessionID)
}

func (b *managerBackend) SelectWindow(ctx context.Context, sessionID, windowID string) error {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return err
	}
	return cli.SelectWindow(ctx, sessionID, windowID)
}

func (b *managerBackend) CloseWindow(ctx context.Context, sessionID, windowID string) error {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return err
	}
	return cli.CloseWindow(ctx, sessionID, windowID)
}

func (b *managerBackend) SplitPane(ctx context.Context, sessionID, paneID string, spec sessionbackend.SplitSpec) (sessionbackend.Window, string, error) {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return sessionbackend.Window{}, "", err
	}
	return cli.SplitPane(ctx, sessionID, paneID, spec)
}

func (b *managerBackend) ResizeSplit(ctx context.Context, sessionID, windowID, nodeID string, ratio float64, expectedVersion int64) (sessionbackend.Window, error) {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return sessionbackend.Window{}, err
	}
	return cli.ResizeSplit(ctx, sessionID, windowID, nodeID, ratio, expectedVersion)
}

func (b *managerBackend) FocusPane(ctx context.Context, sessionID, windowID, paneID string) (sessionbackend.Window, error) {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return sessionbackend.Window{}, err
	}
	return cli.FocusPane(ctx, sessionID, windowID, paneID)
}

func (b *managerBackend) ClosePane(ctx context.Context, sessionID, paneID string) (*sessionbackend.Window, error) {
	_, cli, err := b.mgr.resolve(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return cli.ClosePane(ctx, sessionID, paneID)
}
