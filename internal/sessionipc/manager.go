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

	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessioncoord"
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
// when termBin is configured and no active host is reachable.
func (m *Manager) ConnectActive(ctx context.Context) (*Client, sessioncoord.HostPointer, error) {
	coord, err := sessioncoord.Open(filepath.Join(m.instanceRoot, "session-host.db"))
	if err != nil {
		return nil, sessioncoord.HostPointer{}, err
	}
	defer coord.Close()

	ptr, err := coord.Pointer()
	if err != nil {
		return nil, sessioncoord.HostPointer{}, err
	}
	if ptr.CurrentHost != "" {
		if cli, err := m.dialHost(ctx, coord, ptr.CurrentHost); err == nil {
			return cli, ptr, nil
		}
	}
	if m.termBin == "" {
		return nil, ptr, fmt.Errorf("sessionipc: no active roami-term for %s", m.instanceRoot)
	}

	hostID := fmt.Sprintf("host-%d-%d", os.Getpid(), time.Now().UnixMilli())
	cmd := exec.Command(m.termBin, "--instance-root", m.instanceRoot, "--host-id", hostID, "--activate=false")
	cmd.Env = m.hostEnv
	if m.configPath != "" {
		cmd.Env = append(cmd.Environ(), "ROAMI_CONFIG="+m.configPath)
	}
	if _, err := spawnDetached(cmd); err != nil {
		return nil, ptr, err
	}
	descPath := filepath.Join(m.instanceRoot, "hosts", hostID+".json")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := ReadEndpointDescriptor(descPath); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ptr, ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
	ptr, err = coord.Pointer()
	if err != nil {
		return nil, ptr, err
	}
	nextPtr, err := coord.SwitchHost(hostID, ptr.CurrentHost, ptr.Generation, sessioncoord.DefaultMaxDrainingHosts)
	if err != nil {
		// Another caller may have raced and switched first; re-read pointer and connect.
		nextPtr, err = coord.Pointer()
		if err != nil || nextPtr.CurrentHost == "" {
			return nil, nextPtr, fmt.Errorf("sessionipc: failed to activate spawned host: %w", err)
		}
	}
	cli, err := m.dialHost(ctx, coord, nextPtr.CurrentHost)
	return cli, nextPtr, err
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
	if err != nil {
		return nil, err
	}
	return m.router(ctx, active, ptr), nil
}

func (m *Manager) router(ctx context.Context, active *Client, ptr sessioncoord.HostPointer) *sessionbackend.Router {
	backends := map[string]sessionbackend.SessionBackend{ptr.CurrentHost: active}
	if coord, err := sessioncoord.Open(filepath.Join(m.instanceRoot, "session-host.db")); err == nil {
		defer coord.Close()
		if hosts, err := coord.ListHosts(); err == nil {
			for _, h := range hosts {
				if h.HostID == ptr.CurrentHost || h.State != sessioncoord.HostStateDraining {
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
		delete(m.clients, hostID)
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
