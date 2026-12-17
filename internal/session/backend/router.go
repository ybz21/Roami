package sessionbackend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"sync"
)

// HostProvider supplies live native hosts dynamically so Router never freezes a stale host snapshot.
type HostProvider interface {
	ActiveHost(ctx context.Context) (key string, backend SessionBackend, err error)
	LiveHosts(ctx context.Context) (backends map[string]SessionBackend, err error)
}

// Router dispatches new sessions to the active host while routing existing sessions
// across live/draining native hosts and registered non-native backends (e.g. agent-api).
type Router struct {
	mu             sync.RWMutex
	defaultBackend string
	backends       map[string]SessionBackend
	owners         map[string]string // sessionID -> backendKey
	provider       HostProvider
}

var (
	_ SessionBackend = (*Router)(nil)
	_ LayoutBackend  = (*Router)(nil)
)

func NewRouter(defaultKey string, backends map[string]SessionBackend) *Router {
	cp := make(map[string]SessionBackend, len(backends))
	for k, v := range backends {
		cp[k] = v
	}
	return &Router{
		defaultBackend: defaultKey,
		backends:       cp,
		owners:         make(map[string]string),
	}
}

// NewDynamicRouter delegates native host discovery and active-host selection to provider.
func NewDynamicRouter(provider HostProvider) *Router {
	r := NewRouter("", nil)
	r.provider = provider
	return r
}

func (r *Router) syncNativeHosts(ctx context.Context) error {
	if r.provider == nil {
		return nil
	}
	live, err := r.provider.LiveHosts(ctx)
	r.mu.Lock()
	for k, v := range r.backends {
		if v != nil && v.Kind() == BackendNative {
			if _, ok := live[k]; !ok {
				delete(r.backends, k)
			}
		}
	}
	for k, v := range live {
		r.backends[k] = v
	}
	for sid, owner := range r.owners {
		if _, ok := r.backends[owner]; !ok {
			delete(r.owners, sid)
		}
	}
	r.mu.Unlock()
	return err
}

func (r *Router) Register(key string, backend SessionBackend) {
	r.mu.Lock()
	r.backends[key] = backend
	r.mu.Unlock()
}

func (r *Router) SetDefault(key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.backends[key]; !ok {
		return fmt.Errorf("sessionbackend: unknown default backend %q", key)
	}
	r.defaultBackend = key
	return nil
}

func (r *Router) BindSession(sessionID, backendKey string) {
	r.mu.Lock()
	r.owners[sessionID] = backendKey
	r.mu.Unlock()
}

func (r *Router) unbindSession(sessionID, backendKey string) {
	r.mu.Lock()
	if r.owners[sessionID] == backendKey {
		delete(r.owners, sessionID)
	}
	r.mu.Unlock()
}

func (r *Router) Kind() BackendKind {
	r.mu.RLock()
	b := r.backends[r.defaultBackend]
	r.mu.RUnlock()
	if b != nil {
		return b.Kind()
	}
	return BackendNative
}

func (r *Router) Capabilities() CapabilitySet {
	r.mu.RLock()
	b := r.backends[r.defaultBackend]
	if b == nil {
		for _, candidate := range r.backends {
			if candidate != nil && candidate.Kind() == BackendNative {
				b = candidate
				break
			}
		}
	}
	r.mu.RUnlock()
	if b != nil {
		return b.Capabilities()
	}
	return CapabilitySet{}
}

func (r *Router) CapabilitiesFor(ctx context.Context, sessionID string) (CapabilitySet, error) {
	_, b, err := r.resolve(ctx, sessionID)
	if err != nil {
		return CapabilitySet{}, err
	}
	return b.Capabilities(), nil
}

func (r *Router) CreateWithBackend(ctx context.Context, backendKey string, spec CreateSpec) (SessionRef, error) {
	if backendKey == "" {
		return r.Create(ctx, spec)
	}
	r.mu.RLock()
	b := r.backends[backendKey]
	r.mu.RUnlock()
	if b == nil {
		return SessionRef{}, fmt.Errorf("sessionbackend: backend %q not registered", backendKey)
	}
	ref, err := b.Create(ctx, spec)
	if err != nil {
		return SessionRef{}, err
	}
	r.BindSession(ref.SessionID, backendKey)
	return ref, nil
}

func (r *Router) resolve(ctx context.Context, sessionID string) (string, SessionBackend, error) {
	r.mu.RLock()
	if key, ok := r.owners[sessionID]; ok {
		if b, exists := r.backends[key]; exists {
			r.mu.RUnlock()
			return key, b, nil
		}
	}
	r.mu.RUnlock()

	syncErr := r.syncNativeHosts(ctx)

	r.mu.RLock()
	keys := make([]string, 0, len(r.backends))
	for k := range r.backends {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	backends := make(map[string]SessionBackend, len(r.backends))
	for k, v := range r.backends {
		backends[k] = v
	}
	r.mu.RUnlock()

	var observeErr error
	var retainedKey string
	for _, k := range keys {
		st, err := backends[k].Observe(ctx, sessionID)
		if err != nil && !errors.Is(err, ErrSessionNotFound) {
			observeErr = err
		}
		if err == nil && st.Status == StatusAlive {
			r.BindSession(sessionID, k)
			return k, backends[k], nil
		}
		if err == nil && st.SessionID == sessionID && st.Backend == BackendNative && st.HostInstanceID != "" {
			retainedKey = k
		}
	}
	if observeErr != nil {
		return "", nil, observeErr
	}
	if retainedKey != "" {
		r.BindSession(sessionID, retainedKey)
		return retainedKey, backends[retainedKey], nil
	}
	if syncErr != nil {
		return "", nil, syncErr
	}
	return "", nil, ErrSessionNotFound
}

func shouldRetryCreate(err error, spec CreateSpec) bool {
	if errors.Is(err, ErrStaleGeneration) {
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

func (r *Router) Create(ctx context.Context, spec CreateSpec) (SessionRef, error) {
	if r.provider != nil {
		for attempt := 0; attempt < 2; attempt++ {
			key, b, err := r.provider.ActiveHost(ctx)
			if err != nil {
				return SessionRef{}, err
			}
			r.mu.Lock()
			r.defaultBackend = key
			r.backends[key] = b
			r.mu.Unlock()
			ref, err := b.Create(ctx, spec)
			if err == nil {
				r.BindSession(ref.SessionID, key)
				return ref, nil
			}
			if attempt == 0 && shouldRetryCreate(err, spec) {
				continue
			}
			return SessionRef{}, err
		}
		return SessionRef{}, ErrStaleGeneration
	}
	r.mu.RLock()
	key := r.defaultBackend
	b := r.backends[key]
	r.mu.RUnlock()
	if b == nil {
		return SessionRef{}, fmt.Errorf("sessionbackend: default backend %q not registered", key)
	}
	ref, err := b.Create(ctx, spec)
	if err != nil {
		return SessionRef{}, err
	}
	r.BindSession(ref.SessionID, key)
	return ref, nil
}

func (r *Router) Observe(ctx context.Context, sessionID string) (SessionState, error) {
	r.mu.RLock()
	_, cached := r.owners[sessionID]
	r.mu.RUnlock()
	key, b, err := r.resolve(ctx, sessionID)
	if err != nil {
		status := StatusUnknown
		if errors.Is(err, ErrSessionNotFound) {
			status = StatusExited
		}
		return SessionState{SessionID: sessionID, Status: status}, err
	}
	st, err := b.Observe(ctx, sessionID)
	if errors.Is(err, ErrSessionNotFound) {
		r.unbindSession(sessionID, key)
		if cached {
			if _, other, resolveErr := r.resolve(ctx, sessionID); resolveErr == nil {
				return other.Observe(ctx, sessionID)
			} else if !errors.Is(resolveErr, ErrSessionNotFound) {
				return SessionState{SessionID: sessionID, Status: StatusUnknown}, resolveErr
			}
		}
		if st.Status == "" || st.Status == StatusUnknown {
			st.Status = StatusExited
		}
		return st, err
	}
	if err != nil && r.provider != nil {
		r.unbindSession(sessionID, key)
		if _, fresh, rerr := r.resolve(ctx, sessionID); rerr == nil && fresh != b {
			return fresh.Observe(ctx, sessionID)
		}
	}
	return st, err
}

// ListStrict requires a complete snapshot across every registered backend.
func (r *Router) ListStrict(ctx context.Context) ([]SessionSummary, error) {
	return r.list(ctx, "", true)
}

func (r *Router) List(ctx context.Context) ([]SessionSummary, error) {
	return r.list(ctx, "", false)
}

// ListByKind requires a complete snapshot of the selected backend kind.
func (r *Router) ListByKind(ctx context.Context, kind BackendKind) ([]SessionSummary, error) {
	return r.list(ctx, kind, true)
}

func (r *Router) list(ctx context.Context, kind BackendKind, strict bool) ([]SessionSummary, error) {
	var firstErr error
	if r.provider != nil && (kind == "" || kind == BackendNative) {
		firstErr = r.syncNativeHosts(ctx)
	}
	r.mu.RLock()
	entries := make(map[string]SessionBackend, len(r.backends))
	for k, v := range r.backends {
		entries[k] = v
	}
	r.mu.RUnlock()

	var all []SessionSummary
	succeeded := 0
	for k, b := range entries {
		if kind != "" && b.Kind() != kind {
			continue
		}
		rows, err := b.List(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		succeeded++
		for _, row := range rows {
			r.BindSession(row.ID, k)
			all = append(all, row)
		}
	}
	if firstErr != nil && (strict || succeeded == 0) {
		return nil, firstErr
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return all, nil
}

func (r *Router) Close(ctx context.Context, sessionID string) error {
	key, b, err := r.resolve(ctx, sessionID)
	if err != nil {
		return err
	}
	err = b.Close(ctx, sessionID)
	if err == nil || errors.Is(err, ErrSessionNotFound) {
		r.unbindSession(sessionID, key)
	}
	return err
}

func (r *Router) Rename(ctx context.Context, sessionID, label string) error {
	_, b, err := r.resolve(ctx, sessionID)
	if err != nil {
		return err
	}
	return b.Rename(ctx, sessionID, label)
}

func (r *Router) Attach(ctx context.Context, target Target, opts AttachOpts) (PaneStream, error) {
	_, b, err := r.resolve(ctx, target.SessionID)
	if err != nil {
		return nil, err
	}
	return b.Attach(ctx, target, opts)
}

func (r *Router) ClaimControl(ctx context.Context, target Target, clientID string) (ControlLease, error) {
	_, b, err := r.resolve(ctx, target.SessionID)
	if err != nil {
		return ControlLease{}, err
	}
	return b.ClaimControl(ctx, target, clientID)
}

func (r *Router) ReleaseControl(ctx context.Context, target Target, clientID string, controlGen uint64) error {
	_, b, err := r.resolve(ctx, target.SessionID)
	if err != nil {
		return err
	}
	return b.ReleaseControl(ctx, target, clientID, controlGen)
}

func (r *Router) WriteInput(ctx context.Context, target Target, controlGen uint64, data []byte) error {
	_, b, err := r.resolve(ctx, target.SessionID)
	if err != nil {
		return err
	}
	return b.WriteInput(ctx, target, controlGen, data)
}

func (r *Router) Submit(ctx context.Context, target Target, req SubmitReq) (SubmitReceipt, error) {
	_, b, err := r.resolve(ctx, target.SessionID)
	if err != nil {
		return SubmitReceipt{}, err
	}
	return b.Submit(ctx, target, req)
}

func (r *Router) Resize(ctx context.Context, target Target, controlGen uint64, cols, rows uint16) error {
	_, b, err := r.resolve(ctx, target.SessionID)
	if err != nil {
		return err
	}
	return b.Resize(ctx, target, controlGen, cols, rows)
}

func (r *Router) MoveCursor(ctx context.Context, target Target, controlGen uint64, col, row int) error {
	_, b, err := r.resolve(ctx, target.SessionID)
	if err != nil {
		return err
	}
	return b.MoveCursor(ctx, target, controlGen, col, row)
}

func (r *Router) Capture(ctx context.Context, target Target, opts CaptureOpts) (CaptureResult, error) {
	_, b, err := r.resolve(ctx, target.SessionID)
	if err != nil {
		return CaptureResult{}, err
	}
	return b.Capture(ctx, target, opts)
}

// ── LayoutBackend forwarding ────────────────────────────────────────────────

func (r *Router) resolveLayout(ctx context.Context, sessionID string) (LayoutBackend, error) {
	_, b, err := r.resolve(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	lb, ok := b.(LayoutBackend)
	if !ok {
		return nil, ErrUnsupported
	}
	return lb, nil
}

func (r *Router) NewWindow(ctx context.Context, sessionID string, spec WindowSpec) (Window, error) {
	lb, err := r.resolveLayout(ctx, sessionID)
	if err != nil {
		return Window{}, err
	}
	return lb.NewWindow(ctx, sessionID, spec)
}

func (r *Router) ListWindows(ctx context.Context, sessionID string) ([]Window, error) {
	lb, err := r.resolveLayout(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return lb.ListWindows(ctx, sessionID)
}

func (r *Router) SelectWindow(ctx context.Context, sessionID, windowID string) error {
	lb, err := r.resolveLayout(ctx, sessionID)
	if err != nil {
		return err
	}
	return lb.SelectWindow(ctx, sessionID, windowID)
}

func (r *Router) CloseWindow(ctx context.Context, sessionID, windowID string) error {
	lb, err := r.resolveLayout(ctx, sessionID)
	if err != nil {
		return err
	}
	return lb.CloseWindow(ctx, sessionID, windowID)
}

func (r *Router) SplitPane(ctx context.Context, sessionID, paneID string, spec SplitSpec) (Window, string, error) {
	lb, err := r.resolveLayout(ctx, sessionID)
	if err != nil {
		return Window{}, "", err
	}
	return lb.SplitPane(ctx, sessionID, paneID, spec)
}

func (r *Router) ResizeSplit(ctx context.Context, sessionID, windowID, nodeID string, ratio float64, expectedVersion int64) (Window, error) {
	lb, err := r.resolveLayout(ctx, sessionID)
	if err != nil {
		return Window{}, err
	}
	return lb.ResizeSplit(ctx, sessionID, windowID, nodeID, ratio, expectedVersion)
}

func (r *Router) FocusPane(ctx context.Context, sessionID, windowID, paneID string) (Window, error) {
	lb, err := r.resolveLayout(ctx, sessionID)
	if err != nil {
		return Window{}, err
	}
	return lb.FocusPane(ctx, sessionID, windowID, paneID)
}

func (r *Router) ClosePane(ctx context.Context, sessionID, paneID string) (*Window, error) {
	lb, err := r.resolveLayout(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return lb.ClosePane(ctx, sessionID, paneID)
}
