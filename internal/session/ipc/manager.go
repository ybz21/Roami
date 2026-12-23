package sessionipc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/embedded"
	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/coord"
	"github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/terminal"
)

var ErrNoActiveHost = errors.New("sessionipc: no active host recorded")

// HostUpgradeResult describes an explicit roami-term host replacement.
type HostUpgradeResult struct {
	PreviousHost string `json:"previousHost,omitempty"`
	CurrentHost  string `json:"currentHost"`
	Generation   int64  `json:"generation"`
	PID          int    `json:"pid"`
}

// HostInfo summarizes one non-retired roami-term process for inspection commands.
type HostInfo struct {
	HostID      string `json:"hostId"`
	State       string `json:"state"`
	PID         int    `json:"pid"`
	ActivePanes int    `json:"activePanes"`
	Reachable   bool   `json:"reachable"`
	Current     bool   `json:"current"`
}

// HostStatusReport captures the active pointer and live/draining host table.
type HostStatusReport struct {
	CurrentHost string     `json:"currentHost"`
	Generation  int64      `json:"generation"`
	Hosts       []HostInfo `json:"hosts"`
}

// Manager connects to the active and draining roami-term hosts for an instance root,
// spawning a detached host only when no healthy compatible host is running or when
// UpgradeHost is invoked explicitly.
type Manager struct {
	instanceRoot string
	termBin      string
	configPath   string
	hostEnv      []string
	paneEnv      []string

	mu      sync.Mutex
	clients map[string]*Client
}

func NewManager(instanceRoot, termBin, configPath string, omitHostEnv ...string) *Manager {
	var hostEnv []string
	var paneEnv []string
	if len(omitHostEnv) > 0 {
		hostEnv = slices.DeleteFunc(os.Environ(), func(entry string) bool {
			key, value, _ := strings.Cut(entry, "=")
			if !slices.Contains(omitHostEnv, key) {
				return false
			}
			if value = strings.TrimSpace(value); value != "" {
				paneEnv = append(paneEnv, key+"="+value)
			}
			return true
		})
	}
	return &Manager{
		instanceRoot: instanceRoot,
		termBin:      termBin,
		configPath:   configPath,
		hostEnv:      hostEnv,
		paneEnv:      paneEnv,
		clients:      make(map[string]*Client),
	}
}

// ConnectExisting connects to an already-running active host without creating
// session-host.db or spawning a new roami-term process.
func (m *Manager) ConnectExisting(ctx context.Context) (*Client, sessioncoord.HostPointer, error) {
	dbPath := filepath.Join(m.instanceRoot, "session-host.db")
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil, sessioncoord.HostPointer{}, ErrNoActiveHost
	} else if err != nil {
		return nil, sessioncoord.HostPointer{}, err
	}
	coord, err := sessioncoord.Open(dbPath)
	if err != nil {
		return nil, sessioncoord.HostPointer{}, err
	}
	defer coord.Close()

	ptr, err := coord.Pointer()
	if err != nil {
		return nil, sessioncoord.HostPointer{}, err
	}
	if ptr.CurrentHost == "" {
		return nil, ptr, ErrNoActiveHost
	}
	cli, err := m.dialHost(ctx, coord, ptr.CurrentHost)
	return cli, ptr, err
}

// ConnectActive returns a live IPC client to the current active host.
// Any healthy host speaking a compatible protocol is reused as-is; a new host is
// spawned only when none is running, the recorded active host died, or its protocol
// is incompatible.
func (m *Manager) ConnectActive(ctx context.Context) (*Client, sessioncoord.HostPointer, error) {
	coord, err := sessioncoord.OpenContext(ctx, filepath.Join(m.instanceRoot, "session-host.db"))
	if err != nil {
		return nil, sessioncoord.HostPointer{}, err
	}
	defer coord.Close()

	ptr, err := coord.Pointer()
	if err != nil {
		return nil, sessioncoord.HostPointer{}, err
	}
	if cli := m.connectCompatibleHost(ctx, coord, ptr); cli != nil {
		return cli, ptr, nil
	}
	if m.termBin == "" {
		return nil, ptr, fmt.Errorf("sessionipc: no active roami-term for %s", m.instanceRoot)
	}

	release, err := m.waitForStartupLease(ctx)
	if err != nil {
		return nil, ptr, err
	}
	defer release()
	ptr, err = coord.Pointer()
	if err != nil {
		return nil, ptr, err
	}
	if cli := m.connectCompatibleHost(ctx, coord, ptr); cli != nil {
		return cli, ptr, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, ptr, err
	}
	if ptr.CurrentHost != "" {
		if rec, hostErr := coord.Host(ptr.CurrentHost); hostErr == nil && rec.State != sessioncoord.HostStateRetired && m.isHostConfirmedGone(ctx, coord, rec, nil) {
			_ = coord.RecordHostExit(rec)
		}
	}
	return m.startHost(ctx, coord, ptr)
}

// UpgradeHost explicitly starts a fresh roami-term from termBin and switches host_pointer
// to it. Existing sessions stay alive on the previous host, which retires itself once empty.
func (m *Manager) UpgradeHost(ctx context.Context) (HostUpgradeResult, error) {
	if m.termBin == "" {
		return HostUpgradeResult{}, fmt.Errorf("sessionipc: no roami-term binary configured for %s", m.instanceRoot)
	}
	coord, err := sessioncoord.OpenContext(ctx, filepath.Join(m.instanceRoot, "session-host.db"))
	if err != nil {
		return HostUpgradeResult{}, err
	}
	defer coord.Close()

	release, err := m.waitForStartupLease(ctx)
	if err != nil {
		return HostUpgradeResult{}, err
	}
	defer release()

	ptr, err := coord.Pointer()
	if err != nil {
		return HostUpgradeResult{}, err
	}
	if hosts, listErr := coord.ListHosts(); listErr == nil {
		for _, h := range hosts {
			if h.State != sessioncoord.HostStateRetired && m.isHostConfirmedGone(ctx, coord, h, nil) {
				_ = coord.RecordHostExit(h)
			}
		}
	}
	cli, nextPtr, err := m.startHost(ctx, coord, ptr)
	if err != nil {
		return HostUpgradeResult{}, err
	}
	if ptr.CurrentHost != "" && ptr.CurrentHost != nextPtr.CurrentHost {
		// Best-effort fast path when the superseded host is already idle; otherwise it self-retires.
		hintCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		if prevCli, dialErr := m.dialHost(hintCtx, coord, ptr.CurrentHost); dialErr == nil {
			if health, hErr := prevCli.Health(hintCtx); hErr == nil && health.ActivePanes == 0 && health.IdleRetirement {
				var retiring bool
				_ = prevCli.call(hintCtx, "retire-idle", nil, &retiring)
			}
		}
		cancel()
	}
	return HostUpgradeResult{
		PreviousHost: ptr.CurrentHost,
		CurrentHost:  nextPtr.CurrentHost,
		Generation:   nextPtr.Generation,
		PID:          cli.desc.PID,
	}, nil
}

// UpgradeHostIfBinaryChanged checks whether the running current_host process was started
// from a different roami-term binary than m.termBin (for example after an atomic release
// symlink switch) and, if so, calls UpgradeHost so new sessions land on the new binary
// while existing sessions continue running undisturbed on the draining host.
func (m *Manager) UpgradeHostIfBinaryChanged(ctx context.Context) (HostUpgradeResult, bool, error) {
	if runtime.GOOS != "linux" || strings.TrimSpace(m.termBin) == "" {
		return HostUpgradeResult{}, false, nil
	}
	wantBin, err := filepath.EvalSymlinks(m.termBin)
	if err != nil || wantBin == "" {
		return HostUpgradeResult{}, false, nil
	}
	dbPath := filepath.Join(m.instanceRoot, "session-host.db")
	if _, err := os.Stat(dbPath); err != nil {
		return HostUpgradeResult{}, false, nil
	}
	coord, err := sessioncoord.OpenContext(ctx, dbPath)
	if err != nil {
		return HostUpgradeResult{}, false, err
	}
	ptr, err := coord.Pointer()
	if err != nil || ptr.CurrentHost == "" {
		_ = coord.Close()
		return HostUpgradeResult{}, false, err
	}
	rec, err := coord.Host(ptr.CurrentHost)
	if err != nil || rec.PID <= 0 {
		_ = coord.Close()
		return HostUpgradeResult{}, false, nil
	}
	draining := 0
	if hosts, listErr := coord.ListHosts(); listErr == nil {
		for _, h := range hosts {
			if h.HostID != ptr.CurrentHost && h.State == sessioncoord.HostStateDraining {
				draining++
			}
		}
	}
	_ = coord.Close()

	if draining >= sessioncoord.DefaultMaxDrainingHosts {
		return HostUpgradeResult{}, false, nil
	}
	runningExe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", rec.PID))
	if err != nil || runningExe == "" {
		return HostUpgradeResult{}, false, nil
	}
	if runningExe == wantBin {
		return HostUpgradeResult{}, false, nil
	}
	res, err := m.UpgradeHost(ctx)
	if err != nil {
		return HostUpgradeResult{}, false, err
	}
	return res, true, nil
}

// HostStatus inspects the active pointer and all non-retired roami-term processes.
func (m *Manager) HostStatus(ctx context.Context) (HostStatusReport, error) {
	dbPath := filepath.Join(m.instanceRoot, "session-host.db")
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return HostStatusReport{}, nil
	} else if err != nil {
		return HostStatusReport{}, err
	}
	coord, err := sessioncoord.OpenContext(ctx, dbPath)
	if err != nil {
		return HostStatusReport{}, err
	}
	defer coord.Close()

	ptr, err := coord.Pointer()
	if err != nil {
		return HostStatusReport{}, err
	}
	hosts, err := coord.ListHosts()
	if err != nil {
		return HostStatusReport{}, err
	}
	report := HostStatusReport{
		CurrentHost: ptr.CurrentHost,
		Generation:  ptr.Generation,
	}
	for _, h := range hosts {
		if h.State == sessioncoord.HostStateRetired {
			if h.HostID != ptr.CurrentHost && !isHostProcessAlive(h) {
				continue
			}
			_, health, probeErr := m.probeHostAlive(ctx, coord, h.HostID)
			if probeErr != nil {
				continue
			}
			report.Hosts = append(report.Hosts, HostInfo{
				HostID:      h.HostID,
				State:       m.restoreLiveRetiredHost(coord, ptr, h),
				PID:         h.PID,
				ActivePanes: health.ActivePanes,
				Reachable:   true,
				Current:     h.HostID == ptr.CurrentHost,
			})
			continue
		}
		info := HostInfo{
			HostID:  h.HostID,
			State:   h.State,
			PID:     h.PID,
			Current: h.HostID == ptr.CurrentHost,
		}
		if _, health, probeErr := m.probeHostAlive(ctx, coord, h.HostID); probeErr == nil {
			info.Reachable = true
			info.ActivePanes = health.ActivePanes
		} else if m.isHostConfirmedGone(ctx, coord, h, probeErr) {
			_ = coord.RecordHostExit(h)
			continue
		}
		report.Hosts = append(report.Hosts, info)
	}
	return report, nil
}

func (m *Manager) connectCompatibleHost(ctx context.Context, coord *sessioncoord.DB, ptr sessioncoord.HostPointer) *Client {
	if ptr.CurrentHost == "" {
		return nil
	}
	cli, err := m.dialHost(ctx, coord, ptr.CurrentHost)
	if err != nil {
		return nil
	}
	if cli.desc.ProtocolMax > 0 && cli.desc.ProtocolMax < ProtocolVersion {
		return nil
	}
	return cli
}

var ErrTerminalStarting = errors.New("sessionipc: terminal host startup in progress")

const (
	hostStartupTimeout  = 5 * time.Second
	startupPollInterval = 30 * time.Millisecond
)

func (m *Manager) waitForStartupLease(ctx context.Context) (func(), error) {
	wait, cancel := context.WithTimeout(ctx, hostStartupTimeout)
	defer cancel()
	tick := time.NewTicker(startupPollInterval)
	defer tick.Stop()
	for {
		if err := wait.Err(); err != nil {
			return nil, errors.Join(ErrTerminalStarting, err)
		}
		release, err := m.startupLease()
		if !errors.Is(err, ErrTerminalStarting) {
			return release, err
		}
		select {
		case <-wait.Done():
			return nil, errors.Join(ErrTerminalStarting, wait.Err())
		case <-tick.C:
		}
	}
}

func (m *Manager) startupLease() (func(), error) {
	path := filepath.Join(m.instanceRoot, "locks", "terminal-start.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	unlock, err := filelock.Lock(file, false, true)
	if err != nil {
		_ = file.Close()
		if errors.Is(err, filelock.ErrWouldBlock) {
			return nil, ErrTerminalStarting
		}
		return nil, err
	}
	return func() { _ = unlock(); _ = file.Close() }, nil
}

func (m *Manager) startHost(ctx context.Context, coord *sessioncoord.DB, ptr sessioncoord.HostPointer) (*Client, sessioncoord.HostPointer, error) {
	hostID := fmt.Sprintf("host-%d-%d", os.Getpid(), time.Now().UnixNano())
	hostArgs := []string{"--instance-root", m.instanceRoot, "--host-id", hostID, "--activate=false"}
	baseEnv := m.hostEnv
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	baseEnv = terminal.HostEnvironment(baseEnv)
	if m.configPath != "" {
		baseEnv = append(baseEnv, "ROAMI_CONFIG="+m.configPath)
	}

	ready, cancel := context.WithTimeout(ctx, hostStartupTimeout)
	defer cancel()

	var cmd *exec.Cmd
	specs := hostLaunchSpecs(hostID, m.termBin, hostArgs)
	var startErr error
	for idx, spec := range specs {
		candidate := exec.Command(spec[0], spec[1:]...)
		candidate.Env = slices.Clone(baseEnv)
		if err := startDetached(candidate); err != nil {
			startErr = err
			if idx+1 < len(specs) {
				continue
			}
			return nil, ptr, err
		}
		exited := make(chan error, 1)
		go func(c *exec.Cmd) { exited <- c.Wait() }(candidate)

		registered := false
		tick := time.NewTicker(startupPollInterval)
		for !registered {
			record, err := coord.Host(hostID)
			if err == nil && record.PID == candidate.Process.Pid {
				registered = true
				break
			}
			select {
			case err := <-exited:
				startErr = fmt.Errorf("sessionipc: terminal host exited before registration: %v", err)
				goto nextCandidate
			case <-ready.Done():
				tick.Stop()
				_ = candidate.Process.Kill()
				return nil, ptr, fmt.Errorf("sessionipc: terminal host startup: %w", ready.Err())
			case <-tick.C:
			}
		}
	nextCandidate:
		tick.Stop()
		if registered {
			cmd = candidate
			break
		}
		if idx+1 == len(specs) {
			return nil, ptr, startErr
		}
	}
	if cmd == nil {
		return nil, ptr, startErr
	}

	activated := false
	defer func() {
		if !activated {
			_ = cmd.Process.Kill()
			m.mu.Lock()
			if client := m.clients[hostID]; client != nil {
				delete(m.clients, hostID)
				_ = client.CloseConn()
			}
			m.mu.Unlock()
		}
	}()
	cli, err := m.dialHost(ready, coord, hostID)
	if err != nil {
		return nil, ptr, err
	}
	if err := ready.Err(); err != nil {
		return nil, ptr, err
	}
	nextPtr, err := coord.SwitchHost(hostID, ptr.CurrentHost, ptr.Generation, -1)
	if err == nil {
		activated = true
		return cli, nextPtr, nil
	}
	nextPtr, pointerErr := coord.Pointer()
	if pointerErr != nil {
		// If activation was reported ambiguously, let the registry remain authoritative.
		activated = true
		return nil, ptr, errors.Join(err, pointerErr)
	}
	if nextPtr.CurrentHost == hostID {
		activated = true
		return cli, nextPtr, nil
	}
	if nextPtr.CurrentHost == "" || nextPtr == ptr {
		return nil, nextPtr, fmt.Errorf("sessionipc: activate terminal host: %w", err)
	}
	current, err := m.dialHost(ctx, coord, nextPtr.CurrentHost)
	return current, nextPtr, err
}

// ActiveHost implements sessionbackend.HostProvider by returning the live active host.
func (m *Manager) ActiveHost(ctx context.Context) (string, sessionbackend.SessionBackend, error) {
	cli, ptr, err := m.ConnectActive(ctx)
	if err != nil {
		return "", nil, err
	}
	return ptr.CurrentHost, cli, nil
}

// LiveHosts implements sessionbackend.HostProvider without ever spawning a new roami-term process.
func (m *Manager) LiveHosts(ctx context.Context) (map[string]sessionbackend.SessionBackend, error) {
	clients, err := m.liveClients(ctx)
	if errors.Is(err, ErrNoActiveHost) && len(clients) == 0 {
		return nil, nil
	}
	out := make(map[string]sessionbackend.SessionBackend, len(clients))
	for k, cli := range clients {
		out[k] = cli
	}
	return out, err
}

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
		if h.State == sessioncoord.HostStateRetired {
			if h.HostID != ptr.CurrentHost && !isHostProcessAlive(h) {
				continue
			}
			if cli, _, probeErr := m.probeHostAlive(ctx, coord, h.HostID); probeErr == nil {
				m.restoreLiveRetiredHost(coord, ptr, h)
				clients[h.HostID] = cli
			}
			continue
		}
		isCandidate := h.HostID == ptr.CurrentHost || h.State == sessioncoord.HostStateActive || h.State == sessioncoord.HostStateDraining || h.State == sessioncoord.HostStateRetiring
		if !isCandidate {
			continue
		}
		cli, dialErr := m.clientForHost(ctx, coord, h.HostID)
		if dialErr != nil {
			if m.isHostConfirmedGone(ctx, coord, h, dialErr) {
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

// Router ensures an active host is running and returns a dynamic Router backed by this Manager.
func (m *Manager) Router(ctx context.Context) (*sessionbackend.Router, error) {
	if _, _, err := m.ConnectActive(ctx); err != nil {
		return nil, err
	}
	return sessionbackend.NewDynamicRouter(m), nil
}

// ExistingRouter returns a dynamic Router backed by this Manager only when at least one host is running.
func (m *Manager) ExistingRouter(ctx context.Context) (*sessionbackend.Router, error) {
	clients, err := m.liveClients(ctx)
	if len(clients) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, ErrNoActiveHost
	}
	return sessionbackend.NewDynamicRouter(m), nil
}

func (m *Manager) dialHost(ctx context.Context, coord *sessioncoord.DB, hostID string) (*Client, error) {
	m.mu.Lock()
	if existing, ok := m.clients[hostID]; ok {
		m.mu.Unlock()
		if _, err := existing.Health(ctx); err == nil {
			return existing, nil
		}
		m.dropClient(hostID, existing)
	} else {
		m.mu.Unlock()
	}

	return m.dialHostFresh(ctx, coord, hostID)
}

func (m *Manager) clientForHost(ctx context.Context, coord *sessioncoord.DB, hostID string) (*Client, error) {
	m.mu.Lock()
	if existing, ok := m.clients[hostID]; ok && existing.isConnected() {
		m.mu.Unlock()
		return existing, nil
	}
	m.mu.Unlock()
	return m.dialHostFresh(ctx, coord, hostID)
}

func (m *Manager) dialHostFresh(ctx context.Context, coord *sessioncoord.DB, hostID string) (*Client, error) {
	rec, err := coord.Host(hostID)
	if err != nil {
		return nil, err
	}
	descPath := rec.TokenPath
	if descPath == "" {
		descPath = filepath.Join(m.instanceRoot, "hosts", hostID+".json")
	}
	desc, err := ReadEndpointDescriptor(descPath)
	if err != nil {
		return nil, err
	}
	cli, err := Dial(ctx, desc)
	if err != nil {
		return nil, err
	}
	cli.paneEnv = m.paneEnv
	m.mu.Lock()
	if existing := m.clients[hostID]; existing != nil && existing.isConnected() {
		m.mu.Unlock()
		_ = cli.CloseConn()
		return existing, nil
	}
	if old := m.clients[hostID]; old != nil {
		_ = old.CloseConn()
	}
	m.clients[hostID] = cli
	m.mu.Unlock()
	return cli, nil
}

func (m *Manager) dropClient(hostID string, cli *Client) {
	_ = cli.CloseConn()
	m.mu.Lock()
	if m.clients[hostID] == cli {
		delete(m.clients, hostID)
	}
	m.mu.Unlock()
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, cli := range m.clients {
		_ = cli.CloseConn()
		delete(m.clients, id)
	}
}

// ResolveTerminalBinary finds the bundled host or the configured installation.
func ResolveTerminalBinary(roamiBin string) string {
	for _, key := range []string{"ROAMI_TERM_BIN", "ROAMI_SESSIOND_BIN"} {
		if explicit := strings.TrimSpace(os.Getenv(key)); explicit != "" {
			return explicit
		}
	}
	binName := "roami-term"
	if runtime.GOOS == "windows" {
		binName = "roami-term.exe"
	}
	if roamiBin != "" {
		sibling := filepath.Join(filepath.Dir(roamiBin), binName)
		if _, err := os.Stat(sibling); err == nil {
			return sibling
		}
	}
	if found, err := exec.LookPath(binName); err == nil {
		return found
	}
	if paths, err := storage.ResolvePaths("", ""); err == nil && paths.Data != "" {
		if termBin := embedded.EnsureTermBinary(paths.Data); termBin != "" {
			return termBin
		}
	}
	return ""
}
