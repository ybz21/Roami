package sessionipc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/session/coord"
	"github.com/ybz21/Roami/internal/terminal"
)

const hostProbeTimeout = 500 * time.Millisecond

func isHostProcessGone(host sessioncoord.HostRecord) bool {
	if host.PID <= 1 || host.ProcessID == "" {
		return false
	}
	identity, err := liveHostIdentity(host.PID)
	return errors.Is(err, os.ErrNotExist) || (err == nil && identity != "" && identity != host.ProcessID)
}

func isHostProcessAlive(host sessioncoord.HostRecord) bool {
	if host.PID <= 1 || host.ProcessID == "" {
		return false
	}
	identity, err := liveHostIdentity(host.PID)
	return err == nil && identity != "" && identity == host.ProcessID
}

// isAmbiguousIPCError filters out errors that cannot prove the host socket is dead
// (timeouts, cancellations, or sandbox permission denials).
func isAmbiguousIPCError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, os.ErrPermission) ||
		errors.Is(err, syscall.EACCES) ||
		errors.Is(err, syscall.EPERM)
}

func (m *Manager) hostDescriptorPath(host sessioncoord.HostRecord) string {
	if host.TokenPath != "" {
		return host.TokenPath
	}
	return filepath.Join(m.instanceRoot, "hosts", host.HostID+".json")
}

func (m *Manager) probeHostAlive(ctx context.Context, coord *sessioncoord.DB, hostID string) (*Client, healthReply, error) {
	probeCtx, cancel := context.WithTimeout(ctx, hostProbeTimeout)
	defer cancel()
	cli, err := m.dialHost(probeCtx, coord, hostID)
	if err != nil {
		return nil, healthReply{}, err
	}
	health, err := cli.Health(probeCtx)
	if err != nil {
		m.dropClient(hostID, cli)
		return nil, healthReply{}, err
	}
	return cli, health, nil
}

// isHostConfirmedGone requires both process-table absence and a non-ambiguous IPC failure,
// preventing PID-namespace sandboxes or transient timeouts from retiring a healthy host.
func (m *Manager) isHostConfirmedGone(ctx context.Context, coord *sessioncoord.DB, host sessioncoord.HostRecord, dialErr error) bool {
	if !isHostProcessGone(host) {
		return false
	}
	if dialErr != nil {
		return !isAmbiguousIPCError(dialErr)
	}
	_, _, err := m.probeHostAlive(ctx, coord, host.HostID)
	return err != nil && !isAmbiguousIPCError(err)
}

func (m *Manager) restoreLiveRetiredHost(coord *sessioncoord.DB, ptr sessioncoord.HostPointer, host sessioncoord.HostRecord) string {
	state := sessioncoord.HostStateDraining
	if host.HostID == ptr.CurrentHost {
		state = sessioncoord.HostStateActive
	}
	_ = coord.RestoreHostState(host, state)
	return state
}

// ReconcileRetiredHosts returns the subset of hostIDs whose roami-term host is confirmed
// retired or dead in session-host.db, recording host exit for newly detected dead hosts.
// A host that still answers IPC health checks is never retired, even across PID namespaces.
func (m *Manager) ReconcileRetiredHosts(hostIDs []string) []string {
	if len(hostIDs) == 0 {
		return nil
	}
	dbPath := filepath.Join(m.instanceRoot, "session-host.db")
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}
	coord, err := sessioncoord.Open(dbPath)
	if err != nil {
		return nil
	}
	defer coord.Close()

	ptr, _ := coord.Pointer()
	hosts, err := coord.ListHosts()
	if err != nil {
		return nil
	}
	byID := make(map[string]sessioncoord.HostRecord, len(hosts))
	for _, h := range hosts {
		byID[h.HostID] = h
	}
	var retired []string
	for _, id := range hostIDs {
		host, ok := byID[id]
		if !ok {
			continue
		}
		if host.State == sessioncoord.HostStateRetired {
			_, descErr := os.Stat(m.hostDescriptorPath(host))
			if host.HostID == ptr.CurrentHost || isHostProcessAlive(host) || descErr == nil {
				if _, _, err := m.probeHostAlive(context.Background(), coord, host.HostID); err == nil {
					m.restoreLiveRetiredHost(coord, ptr, host)
					continue
				}
			}
			retired = append(retired, id)
			continue
		}
		if m.isHostConfirmedGone(context.Background(), coord, host, nil) {
			_ = coord.RecordHostExit(host)
			retired = append(retired, id)
		}
	}
	return retired
}

func liveHostIdentity(pid int) (string, error) {
	inspector, ok := terminal.NewBackend().(terminal.ProcessInspector)
	if !ok {
		return "", terminal.ErrUnsupported
	}
	return inspector.ProcessIdentity(pid)
}
