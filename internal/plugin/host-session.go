package plugin

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/session/store"
	metadb "github.com/ybz21/Roami/internal/storage"
)

func (e Env) HostSession(base string) string {
	sum := sha256.Sum256([]byte(e.RT.HomeDir + "\x00" + e.RT.DataDir))
	return fmt.Sprintf("%s-%x", base, sum[:8])
}

func (e Env) terminalManager() (*sessionipc.Manager, []string, error) {
	p, err := metadb.ResolvePaths(e.RT.HomeDir, e.RT.DataDir)
	if err != nil {
		return nil, nil, err
	}
	cfg := filepath.Join(p.Home, "config.yaml")
	if os.Getenv("ROAMI_HOME") == p.Home && os.Getenv("ROAMI_CONFIG") != "" {
		cfg = os.Getenv("ROAMI_CONFIG")
	}
	env := []string{"ROAMI_HOME=" + p.Home, "ROAMI_DATA=" + p.Data, "ROAMI_DATABASE_DIR=" + p.Database, "ROAMI_BACKUP_DIR=" + p.Backup, "ROAMI_CONFIG=" + cfg}
	self, _ := os.Executable()
	return sessionipc.NewManager(p.Data, sessionipc.ResolveTerminalBinary(self), cfg), env, nil
}

func (e Env) nativeSessions(ctx context.Context) (*sessionbackend.Router, func(), error) {
	manager, _, err := e.terminalManager()
	if err != nil {
		return nil, func() {}, err
	}
	host, err := manager.ExistingRouter(ctx)
	if err != nil {
		manager.Close()
		return nil, func() {}, err
	}
	return host, manager.Close, nil
}

func (e Env) StartTerminal(ctx context.Context, spec sessionbackend.CreateSpec, replace bool) (sessionbackend.SessionRef, error) {
	manager, env, err := e.terminalManager()
	if err != nil {
		return sessionbackend.SessionRef{}, err
	}
	defer manager.Close()
	host, err := manager.Router(ctx)
	if err != nil {
		return sessionbackend.SessionRef{}, err
	}
	if spec.SessionID != "" {
		rows, err := host.List(ctx)
		if err != nil {
			return sessionbackend.SessionRef{}, err
		}
		for _, row := range rows {
			if row.ID != spec.SessionID {
				continue
			}
			if row.Status == sessionbackend.StatusAlive && !replace {
				return sessionbackend.SessionRef{SessionID: row.ID, Label: row.Label, Backend: row.Backend, HostInstanceID: row.HostInstanceID, Reused: true}, nil
			}
			if row.Status == sessionbackend.StatusUnknown {
				return sessionbackend.SessionRef{}, sessionbackend.ErrSessionUncertain
			}
			if err = host.Close(ctx, row.ID); err != nil {
				return sessionbackend.SessionRef{}, err
			}
			break
		}
	}
	spec.Env = append(spec.Env, env...)
	return e.RT.CreateNativeSession(ctx, host, spec)
}

func (e Env) startHostSession(base string, replace bool, args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	_, err = e.StartTerminal(ctx, sessionbackend.CreateSpec{SessionID: e.HostSession(base), Exe: self, Args: args}, replace)
	return err
}

func (e Env) hostSessionAlive(base string) bool {
	alive, _ := e.sessionAlive(e.HostSession(base))
	return alive
}

func (e Env) sessionTarget(ctx context.Context, name string) (*sessionbackend.Router, string, func(), error) {
	name = strings.TrimSpace(name)
	host, closeHost, err := e.nativeSessions(ctx)
	if err != nil {
		return nil, name, closeHost, err
	}
	if state, err := host.Observe(ctx, name); err == nil {
		return host, state.SessionID, closeHost, nil
	} else if !errors.Is(err, sessionbackend.ErrSessionNotFound) {
		return nil, name, closeHost, err
	}
	rows, err := host.ListByKind(ctx, sessionbackend.BackendNative)
	if err != nil {
		return nil, name, closeHost, err
	}
	var match string
	for _, row := range rows {
		if row.Label != name || row.Status != sessionbackend.StatusAlive {
			continue
		}
		if match != "" {
			return nil, name, closeHost, fmt.Errorf("ambiguous session %q", name)
		}
		match = row.ID
	}
	if match == "" {
		return nil, name, closeHost, sessionbackend.ErrSessionNotFound
	}
	return host, match, closeHost, nil
}

func (e Env) sessionAlive(name string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	backend, name, closeHost, err := e.sessionTarget(ctx, name)
	defer closeHost()
	if errors.Is(err, sessionbackend.ErrSessionNotFound) || errors.Is(err, sessionipc.ErrNoActiveHost) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	state, err := backend.Observe(ctx, name)
	return state.Status == sessionbackend.StatusAlive, err
}

func (e Env) StopSession(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backend, name, closeHost, err := e.sessionTarget(ctx, name)
	defer closeHost()
	if err != nil {
		return err
	}
	return backend.Close(ctx, name)
}

// exitedSessions observes each backend once and leaves unobservable rows pending.
func (e Env) exitedSessions(rows []SessionRow, job string) map[string]bool {
	var pending []string
	for _, row := range rows {
		if row.Status == "running" && (job == "" || row.Job == job) {
			pending = append(pending, row.Session)
		}
	}
	exited := make(map[string]bool)
	if len(pending) == 0 {
		return exited
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	host, closeHost, connectErr := e.nativeSessions(ctx)
	defer closeHost()
	native := make(map[string]sessionbackend.LifecycleStatus)
	nativeComplete := false
	if connectErr == nil {
		snapshot, err := host.ListByKind(ctx, sessionbackend.BackendNative)
		nativeComplete = err == nil
		for _, row := range snapshot {
			native[row.ID] = row.Status
		}
	}
	meta := sessmeta.New(e.RT.HomeDir)
	meta.DataDir = e.RT.DataDir
	for _, name := range pending {
		if status, ok := native[name]; ok {
			exited[name] = status == sessionbackend.StatusExited
			continue
		}
		if row, ok := meta.Get(name); ok && row.Backend == string(sessionbackend.BackendNative) {
			exited[name] = nativeComplete && row.Status == "dead"
			continue
		}
	}
	return exited
}
