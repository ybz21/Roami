package sessionipc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/session/coord"
	"github.com/ybz21/Roami/internal/terminal"
)

const hostProbeTimeout = 500 * time.Millisecond

func (m *Manager) probeHost(ctx context.Context, coord *sessioncoord.DB, id string) (*Client, healthReply) {
	probe, cancel := context.WithTimeout(ctx, hostProbeTimeout)
	defer cancel()
	cli, err := m.dialHost(probe, coord, id)
	if err != nil {
		return nil, healthReply{}
	}
	health, err := cli.Health(probe)
	if err != nil {
		return nil, healthReply{}
	}
	return cli, health
}

func (m *Manager) retireDrainedHosts(ctx context.Context, coord *sessioncoord.DB, hosts []sessioncoord.HostRecord, ptr sessioncoord.HostPointer) {
	for _, host := range hosts {
		if ctx.Err() != nil {
			return
		}
		if host.HostID != ptr.CurrentHost && host.State != sessioncoord.HostStateDraining && host.State != sessioncoord.HostStateRetiring {
			continue
		}
		cli, health := m.probeHost(ctx, coord, host.HostID)
		if cli == nil {
			if isHostProcessGone(host) {
				_ = coord.RecordHostExit(host)
			}
			continue
		}
		if host.State != sessioncoord.HostStateDraining || health.ActivePanes != 0 {
			continue
		}
		probe, cancel := context.WithTimeout(ctx, hostProbeTimeout)
		var retiring bool
		if health.IdleRetirement {
			if err := cli.call(probe, "retire-idle", nil, &retiring); err != nil {
				record, readErr := coord.Host(host.HostID)
				retiring = readErr == nil && record.State == sessioncoord.HostStateRetiring
			}
		} else {
			retiring = retireLegacyHost(probe, coord, host, cli)
		}
		cancel()
		if retiring {
			waitForRetirement(ctx, coord, host.HostID)
		}
	}
}

func isHostProcessGone(host sessioncoord.HostRecord) bool {
	if host.PID <= 1 || host.ProcessID == "" {
		return false
	}
	identity, err := liveHostIdentity(host.PID)
	return errors.Is(err, os.ErrNotExist) || (err == nil && identity != "" && identity != host.ProcessID)
}

// ReconcileRetiredHosts returns the subset of hostIDs whose roami-term host is confirmed
// retired or dead in session-host.db, recording host exit for newly detected dead hosts.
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
			retired = append(retired, id)
			continue
		}
		if isHostProcessGone(host) {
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

func retireLegacyHost(ctx context.Context, coord *sessioncoord.DB, host sessioncoord.HostRecord, cli *Client) bool {
	if runtime.GOOS == "windows" || host.PID < 2 || host.PID != cli.desc.PID || host.ProcessID == "" {
		return false
	}
	// Older hosts cannot fence layout changes on retained sessions.
	if sessions, err := cli.List(ctx); err != nil || len(sessions) != 0 {
		return false
	}
	process, err := os.FindProcess(host.PID)
	if err != nil {
		return false
	}
	defer process.Release()
	if identity, err := liveHostIdentity(host.PID); err != nil || identity != host.ProcessID {
		return false
	}
	retiring, err := coord.BeginIdleRetirement(host.HostID)
	if err != nil || !retiring {
		return false
	}
	if err := process.Signal(syscall.SIGTERM); errors.Is(err, os.ErrProcessDone) {
		_ = coord.RecordHostExit(host)
	} else if err != nil {
		_ = coord.CancelIdleRetirement(host.HostID)
		return false
	}
	return true
}

func waitForRetirement(ctx context.Context, coord *sessioncoord.DB, id string) {
	wait, cancel := context.WithTimeout(ctx, hostProbeTimeout)
	defer cancel()
	tick := time.NewTicker(startupPollInterval)
	defer tick.Stop()
	for {
		record, err := coord.Host(id)
		if err != nil || record.State != sessioncoord.HostStateRetiring {
			return
		}
		select {
		case <-wait.Done():
			return
		case <-tick.C:
		}
	}
}
