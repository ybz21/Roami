package sessionipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/ybz21/Roami/internal/session/backend"
)

// Client connects to a roami-term instance over yamux and implements both
// SessionBackend and LayoutBackend transparently.
type Client struct {
	desc    EndpointDescriptor
	paneEnv []string

	mu   sync.Mutex
	mux  *yamux.Session
	caps sessionbackend.CapabilitySet
}

var (
	_ sessionbackend.SessionBackend = (*Client)(nil)
	_ sessionbackend.LayoutBackend  = (*Client)(nil)
)

func Dial(ctx context.Context, desc EndpointDescriptor) (*Client, error) {
	c := &Client{desc: desc}
	if _, err := c.ensureMux(ctx); err != nil {
		return nil, err
	}
	var h healthReply
	if err := c.call(ctx, "health", nil, &h); err != nil {
		_ = c.CloseConn()
		return nil, err
	}
	c.caps = h.Caps
	return c, nil
}

func (c *Client) ensureMux(ctx context.Context) (*yamux.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mux != nil && !c.mux.IsClosed() {
		return c.mux, nil
	}
	var d net.Dialer
	d.Timeout = 5 * time.Second
	conn, err := d.DialContext(ctx, c.desc.Network, c.desc.Address)
	if err != nil {
		return nil, err
	}
	if _, err := clientHandshake(conn, c.desc.Token); err != nil {
		_ = conn.Close()
		return nil, err
	}
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	mux, err := yamux.Client(conn, cfg)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	c.mux = mux
	return mux, nil
}

func (c *Client) isConnected() bool {
	c.mu.Lock()
	ok := c.mux != nil && !c.mux.IsClosed()
	c.mu.Unlock()
	return ok
}

func (c *Client) CloseConn() error {
	c.mu.Lock()
	mux := c.mux
	c.mux = nil
	c.mu.Unlock()
	if mux != nil {
		return mux.Close()
	}
	return nil
}

func (c *Client) call(ctx context.Context, method string, in any, out any) error {
	mux, err := c.ensureMux(ctx)
	if err != nil {
		return err
	}
	stream, err := mux.Open()
	if err != nil {
		return err
	}
	defer stream.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = stream.SetDeadline(dl)
	}
	var payload json.RawMessage
	if in != nil {
		payload, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	if err := writeJSONFrame(stream, rpcRequest{Method: method, Payload: payload}); err != nil {
		return err
	}
	var resp rpcResponse
	if err := readJSONFrame(stream, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return decodeError(resp.Code, resp.Error)
	}
	if out != nil && len(resp.Payload) > 0 && string(resp.Payload) != "null" {
		return json.Unmarshal(resp.Payload, out)
	}
	return nil
}

func (c *Client) Kind() sessionbackend.BackendKind { return sessionbackend.BackendNative }

func (c *Client) Capabilities() sessionbackend.CapabilitySet {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if health, err := c.Health(ctx); err == nil {
		return health.Caps
	}
	caps := c.caps
	caps.MemoryLimit = false
	return caps
}

func (c *Client) Health(ctx context.Context) (healthReply, error) {
	var h healthReply
	err := c.call(ctx, "health", nil, &h)
	return h, err
}

func (c *Client) Drain(ctx context.Context) (healthReply, error) {
	var h healthReply
	err := c.call(ctx, "drain", nil, &h)
	return h, err
}

func (c *Client) Create(ctx context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	spec.Env = c.withPaneEnv(spec.Env)
	var ref sessionbackend.SessionRef
	err := c.call(ctx, "create", spec, &ref)
	return ref, err
}

func (c *Client) withPaneEnv(env []string) []string {
	if len(c.paneEnv) == 0 {
		return env
	}
	return slices.Concat(env, c.paneEnv)
}

func (c *Client) Observe(ctx context.Context, sessionID string) (sessionbackend.SessionState, error) {
	var st sessionbackend.SessionState
	err := c.call(ctx, "observe", sessionIDReq{SessionID: sessionID}, &st)
	if err != nil && st.Status == "" {
		status := sessionbackend.StatusUnknown
		if errors.Is(err, sessionbackend.ErrSessionNotFound) {
			status = sessionbackend.StatusExited
		}
		st = sessionbackend.SessionState{
			SessionID:      sessionID,
			Backend:        sessionbackend.BackendNative,
			HostInstanceID: c.desc.HostID,
			Status:         status,
			Reason:         err.Error(),
		}
	}
	return st, err
}

func (c *Client) List(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
	var list []sessionbackend.SessionSummary
	err := c.call(ctx, "list", nil, &list)
	return list, err
}

func (c *Client) Close(ctx context.Context, sessionID string) error {
	return c.call(ctx, "close", sessionIDReq{SessionID: sessionID}, nil)
}

func (c *Client) Rename(ctx context.Context, sessionID, label string) error {
	return c.call(ctx, "rename", renameReq{SessionID: sessionID, Label: label}, nil)
}

func (c *Client) ClaimControl(ctx context.Context, target sessionbackend.Target, clientID string) (sessionbackend.ControlLease, error) {
	var lease sessionbackend.ControlLease
	err := c.call(ctx, "claim", claimReq{Target: target, ClientID: clientID}, &lease)
	return lease, err
}

func (c *Client) ReleaseControl(ctx context.Context, target sessionbackend.Target, clientID string, controlGen uint64) error {
	return c.call(ctx, "release", releaseReq{Target: target, ClientID: clientID, ControlGen: controlGen}, nil)
}

func (c *Client) WriteInput(ctx context.Context, target sessionbackend.Target, controlGen uint64, data []byte) error {
	return c.call(ctx, "input", inputReq{Target: target, ControlGen: controlGen, Data: data}, nil)
}

func (c *Client) Submit(ctx context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	var rec sessionbackend.SubmitReceipt
	method := "submit"
	if req.RequireForegroundApplication {
		// Older hosts reject this method instead of ignoring the required guard.
		method = "submit_foreground"
	}
	err := c.call(ctx, method, submitReq{Target: target, Req: req}, &rec)
	if err == nil && !rec.Duplicate && !rec.SubmitVerified && req.SubmitEnter && req.BracketedPaste && len(req.Payload) > 0 && !req.RequireForegroundApplication {
		c.confirmLegacySubmitEnter(ctx, target, req.Payload)
	}
	return rec, err
}

// confirmLegacySubmitEnter protects live sessions still hosted by older roami-term daemons
// whose submit() slept only 15ms before sending Enter. It only sends a guarded follow-up Enter
// if the captured screen confirms the pasted draft is still unsubmitted and no newer input arrived.
func (c *Client) confirmLegacySubmitEnter(ctx context.Context, target sessionbackend.Target, payload string) {
	waits := []time.Duration{250 * time.Millisecond, 350 * time.Millisecond}
	var prevText string
	for i, wait := range waits {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		capRes, err := c.Capture(ctx, target, sessionbackend.CaptureOpts{
			Lines:               24,
			IncludeInputVersion: true,
		})
		if err != nil || !capRes.Mode.BracketedPaste {
			return
		}
		var pending bool
		if i == 0 {
			pending = sessionbackend.LegacySubmitDraftPending(capRes.Text, payload)
		} else {
			pending = sessionbackend.SubmitDraftStillPending(prevText, capRes.Text, payload)
		}
		if !pending {
			return
		}
		prevText = capRes.Text
		var followRec sessionbackend.SubmitReceipt
		if err := c.call(ctx, "submit", submitReq{
			Target: target,
			Req: sessionbackend.SubmitReq{
				Payload:              "",
				SubmitEnter:          true,
				ExpectedInputVersion: capRes.InputVersion,
			},
		}, &followRec); err != nil {
			return
		}
	}
}

func (c *Client) Resize(ctx context.Context, target sessionbackend.Target, controlGen uint64, cols, rows uint16) error {
	return c.call(ctx, "resize", resizeReq{Target: target, ControlGen: controlGen, Cols: cols, Rows: rows}, nil)
}

func (c *Client) MoveCursor(ctx context.Context, target sessionbackend.Target, controlGen uint64, col, row int) error {
	return c.call(ctx, "move_cursor", moveCursorReq{Target: target, ControlGen: controlGen, Col: col, Row: row}, nil)
}

func (c *Client) Capture(ctx context.Context, target sessionbackend.Target, opts sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	var res sessionbackend.CaptureResult
	err := c.call(ctx, "capture", captureReq{Target: target, Opts: opts}, &res)
	return res, err
}

type ipcPaneStream struct {
	stream net.Conn
	ch     chan sessionbackend.StreamEvent
	once   sync.Once
}

func (s *ipcPaneStream) Events() <-chan sessionbackend.StreamEvent { return s.ch }

func (s *ipcPaneStream) Close() error {
	var err error
	s.once.Do(func() {
		err = s.stream.Close()
	})
	return err
}

func (c *Client) Attach(ctx context.Context, target sessionbackend.Target, opts sessionbackend.AttachOpts) (sessionbackend.PaneStream, error) {
	mux, err := c.ensureMux(ctx)
	if err != nil {
		return nil, err
	}
	stream, err := mux.Open()
	if err != nil {
		return nil, err
	}
	// Only the attach handshake has a deadline. The caller owns the stream lifetime.
	deadline := time.Now().Add(5 * time.Second)
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	_ = stream.SetDeadline(deadline)
	payload, _ := json.Marshal(attachReq{Target: target, Opts: opts})
	if err := writeJSONFrame(stream, rpcRequest{Method: "attach", Payload: payload}); err != nil {
		_ = stream.Close()
		return nil, err
	}
	var resp rpcResponse
	if err := readJSONFrame(stream, &resp); err != nil {
		_ = stream.Close()
		return nil, err
	}
	if !resp.OK {
		_ = stream.Close()
		return nil, decodeError(resp.Code, resp.Error)
	}

	_ = stream.SetDeadline(time.Time{})
	ps := &ipcPaneStream{
		stream: stream,
		ch:     make(chan sessionbackend.StreamEvent, 128),
	}
	go func() {
		defer close(ps.ch)
		defer stream.Close()
		for {
			var ev sessionbackend.StreamEvent
			if err := readJSONFrame(stream, &ev); err != nil {
				return
			}
			select {
			case ps.ch <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ps, nil
}

// ── LayoutBackend over IPC ──────────────────────────────────────────────────

func (c *Client) NewWindow(ctx context.Context, sessionID string, spec sessionbackend.WindowSpec) (sessionbackend.Window, error) {
	spec.Env = c.withPaneEnv(spec.Env)
	var w sessionbackend.Window
	err := c.call(ctx, "new_window", newWindowReq{SessionID: sessionID, Spec: spec}, &w)
	return w, err
}

func (c *Client) ListWindows(ctx context.Context, sessionID string) ([]sessionbackend.Window, error) {
	var list []sessionbackend.Window
	err := c.call(ctx, "list_windows", sessionIDReq{SessionID: sessionID}, &list)
	return list, err
}

func (c *Client) SelectWindow(ctx context.Context, sessionID, windowID string) error {
	return c.call(ctx, "select_window", windowIDReq{SessionID: sessionID, WindowID: windowID}, nil)
}

func (c *Client) CloseWindow(ctx context.Context, sessionID, windowID string) error {
	return c.call(ctx, "close_window", windowIDReq{SessionID: sessionID, WindowID: windowID}, nil)
}

func (c *Client) SplitPane(ctx context.Context, sessionID, paneID string, spec sessionbackend.SplitSpec) (sessionbackend.Window, string, error) {
	spec.Env = c.withPaneEnv(spec.Env)
	var reply splitPaneReply
	err := c.call(ctx, "split_pane", splitPaneReq{SessionID: sessionID, PaneID: paneID, Spec: spec}, &reply)
	return reply.Window, reply.PaneID, err
}

func (c *Client) ResizeSplit(ctx context.Context, sessionID, windowID, nodeID string, ratio float64, expectedVersion int64) (sessionbackend.Window, error) {
	var w sessionbackend.Window
	err := c.call(ctx, "resize_split", resizeSplitReq{
		SessionID: sessionID, WindowID: windowID, NodeID: nodeID, Ratio: ratio, ExpectedVersion: expectedVersion,
	}, &w)
	return w, err
}

func (c *Client) FocusPane(ctx context.Context, sessionID, windowID, paneID string) (sessionbackend.Window, error) {
	var w sessionbackend.Window
	err := c.call(ctx, "focus_pane", focusPaneReq{SessionID: sessionID, WindowID: windowID, PaneID: paneID}, &w)
	return w, err
}

func (c *Client) ClosePane(ctx context.Context, sessionID, paneID string) (*sessionbackend.Window, error) {
	var w *sessionbackend.Window
	err := c.call(ctx, "close_pane", closePaneReq{SessionID: sessionID, PaneID: paneID}, &w)
	return w, err
}

func (c *Client) String() string {
	return fmt.Sprintf("sessionipc.Client(%s@%s)", c.desc.HostID, c.desc.Address)
}
