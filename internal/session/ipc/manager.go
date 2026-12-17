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

	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/coord"
	"github.com/ybz21/Roami/internal/terminal"
)

var ErrNoActiveHost = errors.New("sessionipc: no active host recorded")

// Manager connects to the active and draining roami-term hosts for an instance root,
// optionally spawning a detached host on demand when none is running.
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

// ConnectActive returns a live IPC client to the current active host, spawning one on demand
// when termBin is configured and the active host is unreachable or superseded.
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
	if cli := m.connectMatchingHost(ctx, coord, ptr); cli != nil {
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
	if cli := m.connectMatchingHost(ctx, coord, ptr); cli != nil {
		return cli, ptr, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, ptr, err
	}
	hosts, err := coord.ListHosts()
	if err != nil {
		return nil, ptr, err
	}
	want := executableIdentity(m.termBin)
	for _, host := range hosts {
		if want == nil || host.HostID == ptr.CurrentHost || (host.State != sessioncoord.HostStateDraining && host.State != sessioncoord.HostStateReady) {
			continue
		}
		if cli, health := m.probeHost(ctx, coord, host.HostID); cli != nil && !health.Draining && want.matches(cli.desc) {
			next, err := coord.SwitchHost(host.HostID, ptr.CurrentHost, ptr.Generation, sessioncoord.DefaultMaxDrainingHosts)
			if errors.Is(err, sessionbackend.ErrDrainingCap) {
				others := slices.DeleteFunc(slices.Clone(hosts), func(other sessioncoord.HostRecord) bool { return other.HostID == host.HostID })
				m.retireDrainedHosts(ctx, coord, others, ptr)
				if err := ctx.Err(); err != nil {
					return nil, ptr, err
				}
				next, err = coord.SwitchHost(host.HostID, ptr.CurrentHost, ptr.Generation, sessioncoord.DefaultMaxDrainingHosts)
			}
			if err != nil {
				return m.activeAtCapacity(ctx, coord, ptr, err)
			}
			return cli, next, nil
		}
	}
	m.retireDrainedHosts(ctx, coord, hosts, ptr)
	if err := ctx.Err(); err != nil {
		return nil, ptr, err
	}
	if err := coord.CheckReplacementCapacity(ptr); err != nil {
		return m.activeAtCapacity(ctx, coord, ptr, err)
	}
	cli, next, err := m.startHost(ctx, coord, ptr)
	if err != nil {
		return m.activeAtCapacity(ctx, coord, ptr, err)
	}
	return cli, next, nil
}

func (m *Manager) activeAtCapacity(ctx context.Context, coord *sessioncoord.DB, ptr sessioncoord.HostPointer, err error) (*Client, sessioncoord.HostPointer, error) {
	if errors.Is(err, sessionbackend.ErrDrainingCap) && ptr.CurrentHost != "" {
		// A blocked upgrade must keep serving sessions on the healthy active host.
		if cli, health := m.probeHost(ctx, coord, ptr.CurrentHost); cli != nil && !health.Draining {
			return cli, ptr, nil
		}
	}
	return nil, ptr, err
}

func (m *Manager) connectMatchingHost(ctx context.Context, coord *sessioncoord.DB, ptr sessioncoord.HostPointer) *Client {
	if ptr.CurrentHost == "" {
		return nil
	}
	cli, err := m.dialHost(ctx, coord, ptr.CurrentHost)
	if err != nil || !executableIdentity(m.termBin).matches(cli.desc) {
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
	nextPtr, err := coord.SwitchHost(hostID, ptr.CurrentHost, ptr.Generation, sessioncoord.DefaultMaxDrainingHosts)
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

// Router builds a multi-host SessionBackend router containing the active host and any live draining hosts.
func (m *Manager) Router(ctx context.Context) (*sessionbackend.Router, error) {
	active, ptr, err := m.ConnectActive(ctx)
	if err != nil {
		return nil, err
	}
	return m.router(ctx, active, ptr), nil
}

func (m *Manager) ExistingRouter(ctx context.Context) (*sessionbackend.Router, error) {
	active, ptr, err := m.ConnectExisting(ctx)
	if err == nil {
		return m.router(ctx, active, ptr), nil
	}
	if errors.Is(err, ErrNoActiveHost) || ptr.CurrentHost == "" {
		return nil, err
	}
	coord, openErr := sessioncoord.Open(filepath.Join(m.instanceRoot, "session-host.db"))
	if openErr != nil {
		return nil, err
	}
	defer coord.Close()
	rec, hostErr := coord.Host(ptr.CurrentHost)
	if hostErr != nil || (rec.State != sessioncoord.HostStateRetired && !isHostProcessGone(rec)) {
		return nil, err
	}
	if rec.State != sessioncoord.HostStateRetired {
		_ = coord.RecordHostExit(rec)
	}
	backends := make(map[string]sessionbackend.SessionBackend)
	defaultHost := ""
	if hosts, listErr := coord.ListHosts(); listErr == nil {
		for _, h := range hosts {
			if h.HostID == ptr.CurrentHost || (h.State != sessioncoord.HostStateDraining && h.State != sessioncoord.HostStateRetiring) {
				continue
			}
			if cli, dialErr := m.dialHost(ctx, coord, h.HostID); dialErr == nil {
				backends[h.HostID] = cli
				if defaultHost == "" {
					defaultHost = h.HostID
				}
			}
		}
	}
	if len(backends) == 0 {
		return nil, ErrNoActiveHost
	}
	return sessionbackend.NewRouter(defaultHost, backends), nil
}

func (m *Manager) router(ctx context.Context, active *Client, ptr sessioncoord.HostPointer) *sessionbackend.Router {
	backends := map[string]sessionbackend.SessionBackend{ptr.CurrentHost: active}
	if coord, err := sessioncoord.Open(filepath.Join(m.instanceRoot, "session-host.db")); err == nil {
		defer coord.Close()
		if hosts, err := coord.ListHosts(); err == nil {
			for _, h := range hosts {
				if h.HostID == ptr.CurrentHost || (h.State != sessioncoord.HostStateDraining && h.State != sessioncoord.HostStateRetiring) {
					continue
				}
				if cli, err := m.dialHost(ctx, coord, h.HostID); err == nil {
					backends[h.HostID] = cli
				}
			}
		}
	}
	return sessionbackend.NewRouter(ptr.CurrentHost, backends)
}

func (m *Manager) dialHost(ctx context.Context, coord *sessioncoord.DB, hostID string) (*Client, error) {
	m.mu.Lock()
	if existing, ok := m.clients[hostID]; ok {
		m.mu.Unlock()
		if _, err := existing.Health(ctx); err == nil {
			return existing, nil
		}
		_ = existing.CloseConn()
		m.mu.Lock()
		if m.clients[hostID] == existing {
			delete(m.clients, hostID)
		}
	}
	m.mu.Unlock()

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
	if existing := m.clients[hostID]; existing != nil {
		m.mu.Unlock()
		_ = cli.CloseConn()
		return existing, nil
	}
	m.clients[hostID] = cli
	m.mu.Unlock()
	return cli, nil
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
	return ""
}
