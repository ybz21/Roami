package sessionipc

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/session/coord"
	"github.com/ybz21/Roami/internal/terminal"
)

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
