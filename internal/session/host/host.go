package sessionhost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/terminal"
	"github.com/ybz21/Roami/internal/terminal/log"
)

type Config struct {
	HostID         string
	LogsDir        string
	LogMaxBytes    func() int64
	Coord          *CoordDB
	Backend        terminal.TerminalBackend
	TerminateGrace time.Duration // optional; defaults to 2s when <= 0
}

type managedSession struct {
	layoutMu       sync.Mutex
	id             string
	label          string
	dir            string
	createdAt      time.Time
	activeWindowID string
	windows        []sessionbackend.Window
	panes          map[string]*managedPane
}

// Host owns native terminal sessions, windows, split trees, and panes in-process.
// It implements both SessionBackend and LayoutBackend.
type Host struct {
	hostID         string
	logs           terminallog.Writers
	logMaxBytes    func() int64
	coord          *CoordDB
	backend        terminal.TerminalBackend
	terminateGrace time.Duration

	mu       sync.RWMutex
	sessions map[string]*managedSession
	seq      atomic.Uint64
	draining atomic.Bool
	paneOps  sync.RWMutex
	retiring bool
	idleCh   chan struct{}
}

var (
	_ sessionbackend.SessionBackend = (*Host)(nil)
	_ sessionbackend.LayoutBackend  = (*Host)(nil)
)

func NewHost(cfg Config) *Host {
	b := cfg.Backend
	if b == nil {
		b = terminal.NewBackend()
	}
	id := cfg.HostID
	if id == "" {
		id = fmt.Sprintf("host-%d", time.Now().UnixNano())
	}
	grace := cfg.TerminateGrace
	if grace <= 0 {
		grace = 2 * time.Second
	}
	return &Host{
		hostID:         id,
		logs:           terminallog.Writers{Dir: cfg.LogsDir},
		logMaxBytes:    cfg.LogMaxBytes,
		coord:          cfg.Coord,
		backend:        b,
		terminateGrace: grace,
		sessions:       make(map[string]*managedSession),
		idleCh:         make(chan struct{}, 1),
	}
}

func (h *Host) HostID() string                   { return h.hostID }
func (h *Host) Kind() sessionbackend.BackendKind { return sessionbackend.BackendNative }
func (h *Host) SetDraining(v bool) {
	h.draining.Store(v)
	if v {
		h.notifyIdle()
	}
}
func (h *Host) IsDraining() bool            { return h.draining.Load() }
func (h *Host) IdleNotify() <-chan struct{} { return h.idleCh }

func (h *Host) notifyIdle() {
	if h.ActivePaneCount() != 0 {
		return
	}
	select {
	case h.idleCh <- struct{}{}:
	default:
	}
}

func (h *Host) Capabilities() sessionbackend.CapabilitySet {
	caps := h.backend.Capabilities()
	return sessionbackend.CapabilitySet{
		Windows:        true,
		Splits:         true,
		MoveCursor:     true,
		ManagedSubmit:  true,
		MemoryLimit:    caps.MemoryLimit,
		Pause:          caps.Pause,
		ProcessInspect: caps.ProcessInspect,
	}
}

func (h *Host) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, h.seq.Add(1))
}

func (h *Host) ActivePaneCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	total := 0
	for _, s := range h.sessions {
		for _, p := range s.panes {
			if alive, _, _, _ := p.status(); alive {
				total++
			}
		}
	}
	return total
}

func (h *Host) RetireIfIdle() (bool, error) {
	if h.coord == nil || !h.paneOps.TryLock() {
		return false, nil
	}
	defer h.paneOps.Unlock()
	if h.ActivePaneCount() != 0 {
		return false, nil
	}
	if h.retiring {
		return true, nil
	}
	retiring, err := h.coord.BeginIdleRetirement(h.hostID)
	if err == nil && retiring {
		h.retiring = true
	}
	return retiring, err
}

// ShrinkIdleBuffers trims replay and scrollback buffers on panes that have had no viewers
// and no activity for idleShrinkAfter, without touching any running PTY process.
func (h *Host) ShrinkIdleBuffers(now time.Time) int {
	h.mu.RLock()
	var panes []*managedPane
	for _, s := range h.sessions {
		for _, p := range s.panes {
			panes = append(panes, p)
		}
	}
	h.mu.RUnlock()

	shrunk := 0
	for _, p := range panes {
		if p.shrinkIdleBuffers(now, idleShrinkAfter, idleReplayBytes, idleScrollbackLines) {
			shrunk++
		}
	}
	return shrunk
}

func specDigest(spec sessionbackend.CreateSpec) string {
	b, _ := json.Marshal(struct {
		SessionID string
		Label     string
		Dir       string
		Exe       string
		Args      []string
	}{spec.SessionID, spec.Label, spec.Dir, spec.Exe, spec.Args})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (h *Host) Create(ctx context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	h.paneOps.RLock()
	defer h.paneOps.RUnlock()
	if h.retiring {
		return sessionbackend.SessionRef{}, sessionbackend.ErrStaleGeneration
	}
	if h.coord != nil && spec.OperationID != "" {
		digest := specDigest(spec)
		op, existed, err := h.coord.AdmitCreate(spec.OperationID, digest, h.hostID, spec.ExpectedGeneration)
		if err != nil {
			return sessionbackend.SessionRef{}, err
		}
		if existed {
			if op.HostID != h.hostID {
				return sessionbackend.SessionRef{
					SessionID:      op.SessionID,
					Backend:        sessionbackend.BackendNative,
					HostInstanceID: op.HostID,
					Reused:         true,
				}, nil
			}
			if op.State == OpStateSucceeded && op.SessionID != "" {
				return h.sessionRef(op.SessionID, true)
			}
			return sessionbackend.SessionRef{}, fmt.Errorf("operation %s in state %s", op.OperationID, op.State)
		}
		claimed, err := h.coord.ClaimStart(spec.OperationID, h.hostID)
		if err != nil {
			return sessionbackend.SessionRef{}, err
		}
		if !claimed {
			return sessionbackend.SessionRef{}, fmt.Errorf("operation %s already claimed", spec.OperationID)
		}
	} else if h.draining.Load() {
		return sessionbackend.SessionRef{}, sessionbackend.ErrStaleGeneration
	} else if h.coord != nil {
		// Reject ad-hoc creates once host_pointer moves on so draining hosts can actually drain.
		ptr, err := h.coord.Pointer()
		if err != nil {
			return sessionbackend.SessionRef{}, err
		}
		if ptr.CurrentHost != h.hostID || (spec.ExpectedGeneration > 0 && ptr.Generation != spec.ExpectedGeneration) {
			return sessionbackend.SessionRef{}, sessionbackend.ErrStaleGeneration
		}
	}

	sessionID := spec.SessionID
	if sessionID == "" {
		sessionID = fmt.Sprintf("%s-%04x", time.Now().Format("2006-0102-1504"), h.seq.Add(1)&0xffff)
	}
	cols, rows := spec.Cols, spec.Rows
	if cols == 0 {
		cols = terminal.DefaultCols
	}
	if rows == 0 {
		rows = terminal.DefaultRows
	}

	winID := h.nextID("w")
	nodeID := h.nextID("n")
	paneID := h.nextID("p")
	pane, err := h.spawnPane(ctx, sessionID, paneID, terminal.LaunchSpec{
		Exe:        spec.Exe,
		Args:       spec.Args,
		Cwd:        spec.Dir,
		Env:        spec.Env,
		Cols:       cols,
		Rows:       rows,
		LoginShell: spec.LoginShell,
	})
	if err != nil {
		if h.coord != nil && spec.OperationID != "" {
			_ = h.coord.CompleteOperation(spec.OperationID, "", err.Error())
		}
		return sessionbackend.SessionRef{}, err
	}

	win := sessionbackend.NewSinglePaneWindow(winID, "main", nodeID, paneID)
	label := spec.Label
	if label == "" {
		label = sessionID
	}
	sess := &managedSession{
		id:             sessionID,
		label:          label,
		dir:            spec.Dir,
		createdAt:      time.Now(),
		activeWindowID: winID,
		windows:        []sessionbackend.Window{win},
		panes:          map[string]*managedPane{paneID: pane},
	}

	h.mu.Lock()
	if _, exists := h.sessions[sessionID]; exists {
		h.mu.Unlock()
		_ = pane.terminate(context.Background())
		if h.coord != nil && spec.OperationID != "" {
			_ = h.coord.CompleteOperation(spec.OperationID, "", "SESSION_EXISTS")
		}
		return sessionbackend.SessionRef{}, fmt.Errorf("session %s already exists", sessionID)
	}
	h.sessions[sessionID] = sess
	h.mu.Unlock()

	if h.coord != nil && spec.OperationID != "" {
		_ = h.coord.CompleteOperation(spec.OperationID, sessionID, "")
	}

	return sessionbackend.SessionRef{
		SessionID:      sessionID,
		Label:          label,
		Backend:        sessionbackend.BackendNative,
		HostInstanceID: h.hostID,
		WindowID:       winID,
		PaneID:         paneID,
		RunGeneration:  pane.paneGen,
		PID:            pane.term.PID(),
		ProcessID:      pane.processID,
	}, nil
}

func (h *Host) sessionRef(sessionID string, reused bool) (sessionbackend.SessionRef, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return sessionbackend.SessionRef{}, sessionbackend.ErrSessionNotFound
	}
	win, pane := h.activePaneLocked(s)
	ref := sessionbackend.SessionRef{
		SessionID:      s.id,
		Label:          s.label,
		Backend:        sessionbackend.BackendNative,
		HostInstanceID: h.hostID,
		Reused:         reused,
	}
	if win != nil {
		ref.WindowID = win.ID
	}
	if pane != nil {
		ref.PaneID = pane.id
		ref.RunGeneration = pane.paneGen
		ref.PID = pane.term.PID()
		ref.ProcessID = pane.processID
	}
	return ref, nil
}

func (h *Host) spawnPane(ctx context.Context, sessionID, paneID string, spec terminal.LaunchSpec) (*managedPane, error) {
	spec.Env = append(spec.Env, "ROAMI_SESSION="+sessionID, "ROAMI_PANE="+paneID)
	term, err := h.backend.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	procID := ""
	if insp, ok := h.backend.(terminal.ProcessInspector); ok {
		procID, _ = insp.ProcessIdentity(term.PID())
	}
	var outputLog io.WriteCloser
	if h.logs.Dir != "" {
		maxBytes := terminallog.DefaultMaxBytes
		if h.logMaxBytes != nil {
			maxBytes = h.logMaxBytes()
		}
		outputLog, err = h.logs.Open(sessionID, maxBytes)
		if err != nil {
			log.Printf("roami-term: open output log for %s: %v", sessionID, err)
		}
	}
	cols, rows := spec.Cols, spec.Rows
	if cols == 0 {
		cols = terminal.DefaultCols
	}
	if rows == 0 {
		rows = terminal.DefaultRows
	}
	p := newManagedPane(sessionID, paneID, int64(h.seq.Add(1)), term, procID, spec.Cwd, outputLog, cols, rows, h.notifyIdle)
	p.terminateGrace = h.terminateGrace
	return p, nil
}

func (h *Host) activePaneLocked(s *managedSession) (*sessionbackend.Window, *managedPane) {
	for i := range s.windows {
		if s.windows[i].ID == s.activeWindowID {
			w := &s.windows[i]
			return w, s.panes[w.ActivePaneID]
		}
	}
	if len(s.windows) > 0 {
		w := &s.windows[0]
		return w, s.panes[w.ActivePaneID]
	}
	return nil, nil
}

func (h *Host) resolvePane(target sessionbackend.Target) (*managedPane, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s, ok := h.sessions[target.SessionID]
	if !ok {
		return nil, sessionbackend.ErrSessionNotFound
	}
	if target.PaneID != "" {
		p, ok := s.panes[target.PaneID]
		if !ok {
			return nil, sessionbackend.ErrPaneNotFound
		}
		return p, nil
	}
	if target.WindowID != "" {
		for i := range s.windows {
			if s.windows[i].ID == target.WindowID {
				p := s.panes[s.windows[i].ActivePaneID]
				if p == nil {
					return nil, sessionbackend.ErrPaneNotFound
				}
				return p, nil
			}
		}
		return nil, sessionbackend.ErrWindowNotFound
	}
	_, p := h.activePaneLocked(s)
	if p == nil {
		return nil, sessionbackend.ErrPaneNotFound
	}
	return p, nil
}

func (h *Host) Observe(_ context.Context, sessionID string) (sessionbackend.SessionState, error) {
	h.mu.RLock()
	s, ok := h.sessions[sessionID]
	if !ok {
		h.mu.RUnlock()
		return sessionbackend.SessionState{
			SessionID:      sessionID,
			Backend:        sessionbackend.BackendNative,
			HostInstanceID: h.hostID,
			Status:         sessionbackend.StatusExited,
		}, sessionbackend.ErrSessionNotFound
	}
	wins := make([]sessionbackend.Window, len(s.windows))
	for i := range s.windows {
		wins[i] = s.windows[i].Clone()
	}
	_, activePane := h.activePaneLocked(s)
	panes := make([]*managedPane, 0, len(s.panes))
	for _, p := range s.panes {
		panes = append(panes, p)
	}
	state := sessionbackend.SessionState{
		SessionID:      s.id,
		Label:          s.label,
		Backend:        sessionbackend.BackendNative,
		HostInstanceID: h.hostID,
		ActiveWindowID: s.activeWindowID,
		Windows:        wins,
		Cwd:            s.dir,
		HomeDir:        s.dir,
		CreatedAt:      s.createdAt,
		LastActivityAt: s.createdAt,
	}
	h.mu.RUnlock()

	anyAlive := false
	totalAttached := 0
	var lastExit *terminal.ExitResult
	for _, p := range panes {
		alive, exit, att, act := p.status()
		totalAttached += att
		if act.After(state.LastActivityAt) {
			state.LastActivityAt = act
		}
		if alive {
			anyAlive = true
			state.PaneProcesses = append(state.PaneProcesses, sessionbackend.PaneProcess{PaneID: p.id, PID: p.term.PID(), ProcessID: p.processID})
		} else {
			ex := exit
			lastExit = &ex
		}
	}
	state.Attached = totalAttached
	if activePane != nil {
		state.ActivePaneID = activePane.id
		state.PID = activePane.term.PID()
		state.ProcessID = activePane.processID
		if c := activePane.cwd(); c != "" {
			state.Cwd = c
		}
	}
	if anyAlive {
		state.Status = sessionbackend.StatusAlive
	} else {
		state.Status = sessionbackend.StatusExited
		if lastExit != nil {
			code := lastExit.ExitCode
			state.ExitCode = &code
			state.Signal = lastExit.Signal
			if lastExit.Unknown {
				state.Status = sessionbackend.StatusUnknown
				state.Reason = lastExit.Reason
			}
		}
	}
	return state, nil
}

func (h *Host) List(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
	h.mu.RLock()
	ids := make([]string, 0, len(h.sessions))
	for id := range h.sessions {
		ids = append(ids, id)
	}
	h.mu.RUnlock()
	sort.Strings(ids)

	out := make([]sessionbackend.SessionSummary, 0, len(ids))
	for _, id := range ids {
		st, err := h.Observe(ctx, id)
		if err != nil {
			continue
		}
		out = append(out, sessionbackend.SessionSummary{
			ID:             st.SessionID,
			Label:          st.Label,
			Backend:        st.Backend,
			HostInstanceID: st.HostInstanceID,
			Status:         st.Status,
			Windows:        len(st.Windows),
			CreatedAt:      st.CreatedAt,
			LastActivityAt: st.LastActivityAt,
			Attached:       st.Attached,
			Dir:            st.Cwd,
			HomeDir:        st.HomeDir,
			PID:            st.PID,
		})
	}
	return out, nil
}

func (h *Host) Close(ctx context.Context, sessionID string) error {
	h.paneOps.RLock()
	defer h.paneOps.RUnlock()
	s := h.lockSessionLayout(sessionID)
	if s == nil {
		return sessionbackend.ErrSessionNotFound
	}
	defer s.layoutMu.Unlock()
	var firstErr error
	for _, p := range s.panes {
		if err := p.terminate(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return firstErr
	}
	h.mu.Lock()
	if h.sessions[sessionID] == s {
		delete(h.sessions, sessionID)
	}
	h.mu.Unlock()
	h.notifyIdle()
	return nil
}

func (h *Host) Rename(_ context.Context, sessionID, label string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return sessionbackend.ErrSessionNotFound
	}
	s.label = label
	return nil
}

func (h *Host) Attach(_ context.Context, target sessionbackend.Target, opts sessionbackend.AttachOpts) (sessionbackend.PaneStream, error) {
	p, err := h.resolvePane(target)
	if err != nil {
		return nil, err
	}
	return p.attach(opts), nil
}

func (h *Host) ClaimControl(_ context.Context, target sessionbackend.Target, clientID string) (sessionbackend.ControlLease, error) {
	p, err := h.resolvePane(target)
	if err != nil {
		return sessionbackend.ControlLease{}, err
	}
	return p.claimControl(clientID), nil
}

func (h *Host) ReleaseControl(_ context.Context, target sessionbackend.Target, clientID string, controlGen uint64) error {
	p, err := h.resolvePane(target)
	if err != nil {
		return err
	}
	return p.releaseControl(clientID, controlGen)
}

func (h *Host) WriteInput(_ context.Context, target sessionbackend.Target, controlGen uint64, data []byte) error {
	p, err := h.resolvePane(target)
	if err != nil {
		return err
	}
	return p.writeInput(controlGen, data)
}

func (h *Host) Submit(_ context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	p, err := h.resolvePane(target)
	if err != nil {
		return sessionbackend.SubmitReceipt{}, err
	}
	return p.submit(req)
}

func (h *Host) Resize(_ context.Context, target sessionbackend.Target, controlGen uint64, cols, rows uint16) error {
	p, err := h.resolvePane(target)
	if err != nil {
		return err
	}
	return p.resize(controlGen, cols, rows)
}

func (h *Host) MoveCursor(_ context.Context, target sessionbackend.Target, controlGen uint64, col, row int) error {
	p, err := h.resolvePane(target)
	if err != nil {
		return err
	}
	return p.moveCursor(controlGen, col, row)
}

func (h *Host) Capture(_ context.Context, target sessionbackend.Target, opts sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	p, err := h.resolvePane(target)
	if err != nil {
		return sessionbackend.CaptureResult{}, err
	}
	return p.capture(opts), nil
}

// ── LayoutBackend (multi-window and horizontal/vertical split support) ──────

// Serialize pane ownership changes without holding the host lock during process shutdown.
func (h *Host) lockSessionLayout(sessionID string) *managedSession {
	h.mu.RLock()
	s := h.sessions[sessionID]
	h.mu.RUnlock()
	if s == nil {
		return nil
	}
	s.layoutMu.Lock()
	h.mu.RLock()
	current := h.sessions[sessionID]
	h.mu.RUnlock()
	if current != s {
		s.layoutMu.Unlock()
		return nil
	}
	return s
}

func (h *Host) NewWindow(ctx context.Context, sessionID string, spec sessionbackend.WindowSpec) (sessionbackend.Window, error) {
	h.paneOps.RLock()
	defer h.paneOps.RUnlock()
	if h.retiring {
		return sessionbackend.Window{}, sessionbackend.ErrStaleGeneration
	}
	s := h.lockSessionLayout(sessionID)
	if s == nil {
		return sessionbackend.Window{}, sessionbackend.ErrSessionNotFound
	}
	defer s.layoutMu.Unlock()

	dir := spec.Dir
	if dir == "" {
		dir = s.dir
	}
	winID := h.nextID("w")
	nodeID := h.nextID("n")
	paneID := h.nextID("p")
	pane, err := h.spawnPane(ctx, sessionID, paneID, terminal.LaunchSpec{
		Exe: spec.Exe, Args: spec.Args, Cwd: dir, Env: spec.Env,
		Cols: spec.Cols, Rows: spec.Rows, LoginShell: spec.LoginShell,
	})
	if err != nil {
		return sessionbackend.Window{}, err
	}

	name := spec.Name
	if name == "" {
		name = winID
	}
	win := sessionbackend.NewSinglePaneWindow(winID, name, nodeID, paneID)

	h.mu.Lock()
	if h.sessions[sessionID] != s {
		h.mu.Unlock()
		_ = pane.terminate(context.Background())
		return sessionbackend.Window{}, sessionbackend.ErrSessionNotFound
	}
	s.panes[paneID] = pane
	s.windows = append(s.windows, win)
	s.activeWindowID = winID
	updated := win.Clone()
	notify := make([]*managedPane, 0, len(s.panes))
	for _, p := range s.panes {
		notify = append(notify, p)
	}
	h.mu.Unlock()
	for _, p := range notify {
		p.broadcastLayout(updated)
	}
	return updated, nil
}

func (h *Host) ListWindows(_ context.Context, sessionID string) ([]sessionbackend.Window, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return nil, sessionbackend.ErrSessionNotFound
	}
	out := make([]sessionbackend.Window, len(s.windows))
	for i := range s.windows {
		out[i] = s.windows[i].Clone()
	}
	return out, nil
}

func (h *Host) SelectWindow(_ context.Context, sessionID, windowID string) error {
	h.mu.Lock()
	s, ok := h.sessions[sessionID]
	if !ok {
		h.mu.Unlock()
		return sessionbackend.ErrSessionNotFound
	}
	var updated sessionbackend.Window
	found := false
	for i := range s.windows {
		if s.windows[i].ID == windowID {
			s.activeWindowID = windowID
			updated = s.windows[i].Clone()
			found = true
			break
		}
	}
	if !found {
		h.mu.Unlock()
		return sessionbackend.ErrWindowNotFound
	}
	notify := make([]*managedPane, 0, len(s.panes))
	for _, p := range s.panes {
		notify = append(notify, p)
	}
	h.mu.Unlock()
	for _, p := range notify {
		p.broadcastLayout(updated)
	}
	return nil
}

func (h *Host) CloseWindow(ctx context.Context, sessionID, windowID string) error {
	h.paneOps.RLock()
	defer h.paneOps.RUnlock()
	s := h.lockSessionLayout(sessionID)
	if s == nil {
		return sessionbackend.ErrSessionNotFound
	}
	defer s.layoutMu.Unlock()
	h.mu.RLock()
	idx := -1
	for i := range s.windows {
		if s.windows[i].ID == windowID {
			idx = i
			break
		}
	}
	if idx < 0 {
		h.mu.RUnlock()
		return sessionbackend.ErrWindowNotFound
	}
	paneIDs := s.windows[idx].Layout.PaneIDs()
	h.mu.RUnlock()
	var firstErr error
	for _, pid := range paneIDs {
		if p := s.panes[pid]; p != nil {
			if err := p.terminate(ctx); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	if firstErr != nil {
		return firstErr
	}
	h.mu.Lock()
	if h.sessions[sessionID] != s {
		h.mu.Unlock()
		return sessionbackend.ErrSessionNotFound
	}
	for _, pid := range paneIDs {
		delete(s.panes, pid)
	}
	s.windows = append(s.windows[:idx], s.windows[idx+1:]...)
	var updated *sessionbackend.Window
	var notify []*managedPane
	if len(s.windows) == 0 {
		delete(h.sessions, sessionID)
	} else {
		if s.activeWindowID == windowID {
			nextIdx := idx
			if nextIdx >= len(s.windows) {
				nextIdx = len(s.windows) - 1
			}
			s.activeWindowID = s.windows[nextIdx].ID
		}
		for i := range s.windows {
			if s.windows[i].ID == s.activeWindowID {
				cp := s.windows[i].Clone()
				updated = &cp
				break
			}
		}
		for _, p := range s.panes {
			notify = append(notify, p)
		}
	}
	h.mu.Unlock()

	if updated != nil {
		for _, p := range notify {
			p.broadcastLayout(*updated)
		}
	}
	h.notifyIdle()
	return nil
}

func (h *Host) SplitPane(ctx context.Context, sessionID, paneID string, spec sessionbackend.SplitSpec) (sessionbackend.Window, string, error) {
	h.paneOps.RLock()
	defer h.paneOps.RUnlock()
	if h.retiring {
		return sessionbackend.Window{}, "", sessionbackend.ErrStaleGeneration
	}
	s := h.lockSessionLayout(sessionID)
	if s == nil {
		return sessionbackend.Window{}, "", sessionbackend.ErrSessionNotFound
	}
	defer s.layoutMu.Unlock()
	h.mu.RLock()
	if paneID == "" {
		if _, p := h.activePaneLocked(s); p != nil {
			paneID = p.id
		}
	}
	origPane := s.panes[paneID]
	if origPane == nil {
		h.mu.RUnlock()
		return sessionbackend.Window{}, "", sessionbackend.ErrPaneNotFound
	}
	defaultDir := origPane.cwd()
	h.mu.RUnlock()

	cwd := spec.Cwd
	if cwd == "" {
		cwd = defaultDir
	}
	newPaneID := h.nextID("p")
	splitNodeID := h.nextID("s")
	leafNodeID := h.nextID("n")
	newPane, err := h.spawnPane(ctx, sessionID, newPaneID, terminal.LaunchSpec{
		Exe: spec.Exe, Args: spec.Args, Cwd: cwd, Env: spec.Env,
		Cols: spec.Cols, Rows: spec.Rows, LoginShell: spec.LoginShell,
	})
	if err != nil {
		return sessionbackend.Window{}, "", err
	}

	h.mu.Lock()
	if h.sessions[sessionID] != s {
		h.mu.Unlock()
		_ = newPane.terminate(context.Background())
		return sessionbackend.Window{}, "", sessionbackend.ErrSessionNotFound
	}
	var updated sessionbackend.Window
	var notify []*managedPane
	found := false
	for i := range s.windows {
		if s.windows[i].Layout.ContainsPane(paneID) {
			if err := s.windows[i].Split(paneID, spec.Dir, spec.Ratio, splitNodeID, leafNodeID, newPaneID); err != nil {
				h.mu.Unlock()
				_ = newPane.terminate(context.Background())
				return sessionbackend.Window{}, "", err
			}
			s.panes[newPaneID] = newPane
			updated = s.windows[i].Clone()
			for _, pid := range updated.Layout.PaneIDs() {
				if p := s.panes[pid]; p != nil {
					notify = append(notify, p)
				}
			}
			found = true
			break
		}
	}
	h.mu.Unlock()
	if !found {
		_ = newPane.terminate(context.Background())
		return sessionbackend.Window{}, "", sessionbackend.ErrPaneNotFound
	}
	for _, p := range notify {
		p.broadcastLayout(updated)
	}
	return updated, newPaneID, nil
}

func (h *Host) ResizeSplit(_ context.Context, sessionID, windowID, nodeID string, ratio float64, expectedVersion int64) (sessionbackend.Window, error) {
	h.mu.Lock()
	s, ok := h.sessions[sessionID]
	if !ok {
		h.mu.Unlock()
		return sessionbackend.Window{}, sessionbackend.ErrSessionNotFound
	}
	var updated sessionbackend.Window
	var notify []*managedPane
	found := false
	for i := range s.windows {
		if s.windows[i].ID == windowID {
			if err := s.windows[i].ResizeSplit(nodeID, ratio, expectedVersion); err != nil {
				h.mu.Unlock()
				return sessionbackend.Window{}, err
			}
			updated = s.windows[i].Clone()
			for _, pid := range updated.Layout.PaneIDs() {
				if p := s.panes[pid]; p != nil {
					notify = append(notify, p)
				}
			}
			found = true
			break
		}
	}
	h.mu.Unlock()
	if !found {
		return sessionbackend.Window{}, sessionbackend.ErrWindowNotFound
	}
	for _, p := range notify {
		p.broadcastLayout(updated)
	}
	return updated, nil
}

func (h *Host) FocusPane(_ context.Context, sessionID, windowID, paneID string) (sessionbackend.Window, error) {
	h.mu.Lock()
	s, ok := h.sessions[sessionID]
	if !ok {
		h.mu.Unlock()
		return sessionbackend.Window{}, sessionbackend.ErrSessionNotFound
	}
	var updated sessionbackend.Window
	var notify []*managedPane
	found := false
	for i := range s.windows {
		if (windowID == "" || s.windows[i].ID == windowID) && s.windows[i].Layout.ContainsPane(paneID) {
			s.windows[i].ActivePaneID = paneID
			s.windows[i].Version++
			s.activeWindowID = s.windows[i].ID
			updated = s.windows[i].Clone()
			for _, pid := range updated.Layout.PaneIDs() {
				if p := s.panes[pid]; p != nil {
					notify = append(notify, p)
				}
			}
			found = true
			break
		}
	}
	h.mu.Unlock()
	if !found {
		return sessionbackend.Window{}, sessionbackend.ErrPaneNotFound
	}
	for _, p := range notify {
		p.broadcastLayout(updated)
	}
	return updated, nil
}

func (h *Host) ClosePane(ctx context.Context, sessionID, paneID string) (*sessionbackend.Window, error) {
	h.paneOps.RLock()
	defer h.paneOps.RUnlock()
	s := h.lockSessionLayout(sessionID)
	if s == nil {
		return nil, sessionbackend.ErrSessionNotFound
	}
	defer s.layoutMu.Unlock()
	pane := s.panes[paneID]
	if pane == nil {
		return nil, sessionbackend.ErrPaneNotFound
	}
	if err := pane.terminate(ctx); err != nil {
		return nil, err
	}
	h.mu.Lock()
	if h.sessions[sessionID] != s {
		h.mu.Unlock()
		return nil, sessionbackend.ErrSessionNotFound
	}
	var updated *sessionbackend.Window
	var notify []*managedPane
	for i := range s.windows {
		if !s.windows[i].Layout.ContainsPane(paneID) {
			continue
		}
		empty, err := s.windows[i].RemovePane(paneID)
		if err != nil {
			h.mu.Unlock()
			return nil, err
		}
		delete(s.panes, paneID)
		if empty {
			winID := s.windows[i].ID
			s.windows = append(s.windows[:i], s.windows[i+1:]...)
			if len(s.windows) == 0 {
				delete(h.sessions, sessionID)
			} else {
				if s.activeWindowID == winID {
					nextIdx := i
					if nextIdx >= len(s.windows) {
						nextIdx = len(s.windows) - 1
					}
					s.activeWindowID = s.windows[nextIdx].ID
				}
				for j := range s.windows {
					if s.windows[j].ID == s.activeWindowID {
						cp := s.windows[j].Clone()
						updated = &cp
						break
					}
				}
				for _, p := range s.panes {
					notify = append(notify, p)
				}
			}
		} else {
			cp := s.windows[i].Clone()
			updated = &cp
			for _, pid := range cp.Layout.PaneIDs() {
				if p := s.panes[pid]; p != nil {
					notify = append(notify, p)
				}
			}
		}
		break
	}
	h.mu.Unlock()

	if updated != nil {
		for _, p := range notify {
			p.broadcastLayout(*updated)
		}
	}
	h.notifyIdle()
	return updated, nil
}

// Shutdown terminates all panes owned by this host.
func (h *Host) Shutdown(ctx context.Context) {
	h.mu.Lock()
	var panes []*managedPane
	for id, s := range h.sessions {
		for _, p := range s.panes {
			panes = append(panes, p)
		}
		delete(h.sessions, id)
	}
	h.mu.Unlock()
	for _, p := range panes {
		_ = p.terminate(ctx)
	}
}
