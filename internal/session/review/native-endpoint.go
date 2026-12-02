package sessionreview

import (
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal"
	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func (s *Store) Endpoint(rt runtime.Runtime, sessionID string) (Endpoint, error) {
	author := sessionID
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if row, ok := meta.Get(sessionID); ok && row.CreatedBy == "review" {
		author = row.Parent
	}
	pair, err := s.Load(author)
	if err != nil {
		return Endpoint{}, err
	}
	if pair.Reviewer.Session == sessionID {
		return pair.Reviewer, nil
	}
	return pair.Author, nil
}

func (e Endpoint) NativeRoot(state sessionbackend.SessionState) int {
	if state.Status != sessionbackend.StatusAlive || state.SessionID != e.Session ||
		e.Identity != "native:"+state.HostInstanceID+":"+state.SessionID || !state.HasPane(e.Pane) {
		return 0
	}
	if process, ok := state.ProcessForPane(e.Pane); ok {
		return process.PID
	}
	if len(state.PaneProcesses) > 0 || e.RootPID <= 1 || e.ProcessID == "" {
		return 0
	}
	// Older hosts only expose the active pane PID. Verify the recorded bound root.
	inspector, ok := terminal.NewBackend().(terminal.ProcessInspector)
	if !ok {
		return 0
	}
	identity, err := inspector.ProcessIdentity(e.RootPID)
	if err != nil || identity != e.ProcessID {
		return 0
	}
	return e.RootPID
}
