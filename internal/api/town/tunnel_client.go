package town

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	msgHostHello         = "host.hello"
	msgHostHeartbeat     = "host.heartbeat"
	msgHostReject        = "host.reject"
	msgCitySnapshot      = "city.snapshot"
	msgCityDelta         = "city.delta"
	msgRelayWelcome      = "relay.welcome"
	msgRelaySnapshotReq  = "relay.snapshot_req"
	msgRelayVisitorCount = "relay.visitor_count"
	msgRelayPong         = "relay.pong"
	msgRelayError        = "relay.error"

	defaultTunnelHeartbeat   = 30 * time.Second
	defaultTunnelWriteWait   = 10 * time.Second
	defaultTunnelReadLimit   = 64 * 1024
	defaultTunnelSendBufSize = 64
	defaultReconnectMin      = 500 * time.Millisecond
	defaultReconnectMax      = 15 * time.Second
)

type outboundFrame struct {
	msgType    int
	data       []byte
	closeAfter bool
	closeCode  int
	closeText  string
}

type outboundHelloMsg struct {
	Type        string `json:"type"`
	CityID      string `json:"cityId"`
	Token       string `json:"token"`
	CityName    string `json:"cityName"`
	Handle      string `json:"handle"`
	CityLevel   int    `json:"cityLevel"`
	Livability  int    `json:"livability"`
	Mode        string `json:"mode"`
	InviteCode  string `json:"inviteCode,omitempty"`
	MaxVisitors int    `json:"maxVisitors"`
	Version     int64  `json:"version"`
}

type outboundHeartbeatMsg struct {
	Type       string `json:"type"`
	CityID     string `json:"cityId"`
	Version    int64  `json:"version"`
	CityLevel  int    `json:"cityLevel"`
	Livability int    `json:"livability"`
	TS         int64  `json:"ts"`
}

type outboundSnapshotMsg struct {
	Type      string             `json:"type"`
	RequestID string             `json:"requestId,omitempty"`
	Version   int64              `json:"version"`
	Snapshot  PublicCitySnapshot `json:"snapshot"`
}

type outboundDeltaMsg struct {
	Type                string            `json:"type"`
	Version             int64             `json:"version"`
	CityLevel           int               `json:"cityLevel"`
	Livability          int               `json:"livability"`
	UnlockedDistricts   []string          `json:"unlockedDistricts,omitempty"`
	AddedPlacements     []PublicPlacement `json:"addedPlacements,omitempty"`
	UpdatedPlacements   []PublicPlacement `json:"updatedPlacements,omitempty"`
	RemovedPlacementIDs []string          `json:"removedPlacementIds,omitempty"`
	AddedRoads          []RoadCell        `json:"addedRoads,omitempty"`
	RemovedRoads        []RoadCoord       `json:"removedRoads,omitempty"`
	TS                  int64             `json:"ts"`
}

type outboundRejectMsg struct {
	Type         string `json:"type"`
	Code         string `json:"code"`
	RejectedType string `json:"rejectedType,omitempty"`
	Message      string `json:"message"`
}

type relayInboundEnvelope struct {
	Type         string `json:"type"`
	RequestID    string `json:"requestId,omitempty"`
	VisitorCount int    `json:"visitorCount,omitempty"`
	Code         string `json:"code,omitempty"`
	Message      string `json:"message,omitempty"`
}

type tunnelConn struct {
	conn      *websocket.Conn
	send      chan outboundFrame
	done      chan struct{}
	closeOnce sync.Once
}

func newTunnelConn(conn *websocket.Conn) *tunnelConn {
	return &tunnelConn{
		conn: conn,
		send: make(chan outboundFrame, defaultTunnelSendBufSize),
		done: make(chan struct{}),
	}
}

func (c *tunnelConn) enqueue(frame outboundFrame) bool {
	select {
	case <-c.done:
		return false
	case c.send <- frame:
		return true
	default:
		return false
	}
}

func (c *tunnelConn) enqueueJSON(v any) bool {
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return c.enqueue(outboundFrame{msgType: websocket.TextMessage, data: raw})
}

func (c *tunnelConn) closeSignal() {
	c.closeOnce.Do(func() {
		close(c.done)
	})
}

// TunnelClient maintains at most one outbound read-only WebSocket tunnel to a city relay.
// It is strictly isolated from host /api/* and rejects any write or unknown command.
type TunnelClient struct {
	store             *Store
	dialer            *websocket.Dialer
	heartbeatInterval time.Duration
	writeTimeout      time.Duration
	reconnectMin      time.Duration
	reconnectMax      time.Duration

	reconcileMu sync.Mutex

	mu               sync.Mutex
	hostToken        string
	cfg              VisitingConfig
	cancel           context.CancelFunc
	loopDone         chan struct{}
	activeConn       *tunnelConn
	lastSnap         *PublicCitySnapshot
	connected        bool
	visitorCount     int
	lastError        string
	connectedAt      int64
	rejectedCommands int64
}

// NewTunnelClient creates a TunnelClient backed by a read-only snapshot view of store.
func NewTunnelClient(store *Store) *TunnelClient {
	return &TunnelClient{
		store: store,
		dialer: &websocket.Dialer{
			HandshakeTimeout: 10 * time.Second,
		},
		heartbeatInterval: defaultTunnelHeartbeat,
		writeTimeout:      defaultTunnelWriteWait,
		reconnectMin:      defaultReconnectMin,
		reconnectMax:      defaultReconnectMax,
		hostToken:         newHostSessionToken(),
		cfg:               DefaultVisitingConfig(),
	}
}

// Reconcile converges the outbound tunnel to match cfg.
// Switching to "off" disconnects immediately and waits until the loop stops;
// switching to "invite" or "public" opens a single outbound WSS connection.
func (tc *TunnelClient) Reconcile(cfg VisitingConfig) {
	if tc == nil {
		return
	}
	normalizeVisitingConfig(&cfg)

	tc.reconcileMu.Lock()
	defer tc.reconcileMu.Unlock()

	tc.stopCurrentLoop()

	tc.mu.Lock()
	tc.cfg = cfg
	tc.connected = false
	tc.visitorCount = 0
	tc.connectedAt = 0
	tc.lastSnap = nil
	if cfg.Mode == VisitingModeOff || cfg.RelayURL == "" {
		tc.lastError = ""
		tc.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	tc.cancel = cancel
	tc.loopDone = done
	tc.mu.Unlock()

	go tc.runLoop(ctx, cfg, done)
}

// Close disconnects the outbound tunnel immediately and stops all background goroutines.
func (tc *TunnelClient) Close() {
	if tc == nil {
		return
	}
	tc.reconcileMu.Lock()
	defer tc.reconcileMu.Unlock()
	tc.stopCurrentLoop()
	tc.mu.Lock()
	tc.cfg.Mode = VisitingModeOff
	tc.connected = false
	tc.visitorCount = 0
	tc.connectedAt = 0
	tc.lastSnap = nil
	tc.mu.Unlock()
}

func (tc *TunnelClient) stopCurrentLoop() {
	tc.mu.Lock()
	cancel := tc.cancel
	done := tc.loopDone
	tc.cancel = nil
	tc.loopDone = nil
	tc.activeConn = nil
	tc.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

// Status returns a thread-safe snapshot of the tunnel connection state.
func (tc *TunnelClient) Status() VisitingStatus {
	if tc == nil {
		return VisitingStatus{Mode: VisitingModeOff}
	}
	tc.mu.Lock()
	defer tc.mu.Unlock()
	return VisitingStatus{
		Connected:        tc.connected,
		Mode:             tc.cfg.Mode,
		CityID:           tc.cfg.CityID,
		RelayURL:         tc.cfg.RelayURL,
		VisitorCount:     tc.visitorCount,
		LastError:        tc.lastError,
		ConnectedAt:      tc.connectedAt,
		RejectedCommands: tc.rejectedCommands,
	}
}

// NotifyStateChanged computes a strictly sanitized delta and pushes city.delta when connected.
func (tc *TunnelClient) NotifyStateChanged(st TownState) {
	if tc == nil {
		return
	}
	tc.mu.Lock()
	conn := tc.activeConn
	cfg := tc.cfg
	prev := tc.lastSnap
	if conn == nil || !tc.connected || cfg.Mode == VisitingModeOff {
		tc.mu.Unlock()
		return
	}
	next := ExportPublicSnapshot(st, cfg.CityName, cfg.Handle)
	if prev == nil {
		snapCopy := next
		tc.lastSnap = &snapCopy
		tc.mu.Unlock()
		_ = conn.enqueueJSON(outboundSnapshotMsg{
			Type:     msgCitySnapshot,
			Version:  st.Version,
			Snapshot: next,
		})
		return
	}
	delta := ComputePublicDelta(*prev, next, st.Version)
	if !delta.HasChanges() {
		tc.mu.Unlock()
		return
	}
	snapCopy := next
	tc.lastSnap = &snapCopy
	tc.mu.Unlock()

	_ = conn.enqueueJSON(outboundDeltaMsg{
		Type:                msgCityDelta,
		Version:             delta.Version,
		CityLevel:           delta.CityLevel,
		Livability:          delta.Livability,
		UnlockedDistricts:   delta.UnlockedDistricts,
		AddedPlacements:     delta.AddedPlacements,
		UpdatedPlacements:   delta.UpdatedPlacements,
		RemovedPlacementIDs: delta.RemovedPlacementIDs,
		AddedRoads:          delta.AddedRoads,
		RemovedRoads:        delta.RemovedRoads,
		TS:                  time.Now().Unix(),
	})
}

func (tc *TunnelClient) runLoop(ctx context.Context, cfg VisitingConfig, done chan struct{}) {
	defer close(done)
	backoff := tc.reconnectMin
	if backoff <= 0 {
		backoff = defaultReconnectMin
	}
	maxBackoff := tc.reconnectMax
	if maxBackoff < backoff {
		maxBackoff = defaultReconnectMax
	}

	for {
		if ctx.Err() != nil {
			return
		}
		connectedOnce := tc.serveOneConnection(ctx, cfg)
		if ctx.Err() != nil {
			return
		}
		if connectedOnce {
			backoff = tc.reconnectMin
			if backoff <= 0 {
				backoff = defaultReconnectMin
			}
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (tc *TunnelClient) serveOneConnection(ctx context.Context, cfg VisitingConfig) bool {
	dialer := tc.dialer
	if dialer == nil {
		dialer = websocket.DefaultDialer
	}
	wsConn, _, err := dialer.DialContext(ctx, cfg.RelayURL, nil)
	if err != nil {
		tc.setLastError(err.Error())
		return false
	}

	wsConn.SetReadLimit(defaultTunnelReadLimit)
	tconn := newTunnelConn(wsConn)

	// Load read-only city state to build sanitized host.hello registration.
	st, err := tc.store.Snapshot()
	if err != nil {
		_ = wsConn.Close()
		tc.setLastError(err.Error())
		return false
	}
	snap := ExportPublicSnapshot(st, cfg.CityName, cfg.Handle)
	inviteCode := ""
	if cfg.Mode == VisitingModeInvite {
		inviteCode = cfg.InviteCode
	}
	tc.mu.Lock()
	token := tc.hostToken
	tc.mu.Unlock()

	hello := outboundHelloMsg{
		Type:        msgHostHello,
		CityID:      cfg.CityID,
		Token:       token,
		CityName:    snap.CityName,
		Handle:      snap.Handle,
		CityLevel:   snap.CityLevel,
		Livability:  snap.Livability,
		Mode:        cfg.Mode,
		InviteCode:  inviteCode,
		MaxVisitors: cfg.MaxVisitors,
		Version:     st.Version,
	}
	if !tconn.enqueueJSON(hello) {
		_ = wsConn.Close()
		return false
	}

	tc.mu.Lock()
	tc.activeConn = tconn
	snapCopy := snap
	tc.lastSnap = &snapCopy
	tc.visitorCount = 0
	tc.lastError = ""
	tc.mu.Unlock()

	defer func() {
		tconn.closeSignal()
		_ = wsConn.Close()
		tc.mu.Lock()
		if tc.activeConn == tconn {
			tc.activeConn = nil
		}
		tc.connected = false
		tc.visitorCount = 0
		tc.mu.Unlock()
	}()

	writeDone := make(chan struct{})
	go tc.writeLoop(ctx, tconn, cfg, writeDone)

	// Close underlying socket promptly on context cancellation to unblock ReadMessage immediately.
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			tconn.closeSignal()
			_ = wsConn.Close()
		case <-stopWatch:
		}
	}()

	welcomed := tc.readLoop(tconn, cfg)
	close(stopWatch)
	tconn.closeSignal()
	<-writeDone
	return welcomed
}

func (tc *TunnelClient) writeLoop(ctx context.Context, tconn *tunnelConn, cfg VisitingConfig, done chan struct{}) {
	defer close(done)
	hbInterval := tc.heartbeatInterval
	if hbInterval <= 0 {
		hbInterval = defaultTunnelHeartbeat
	}
	writeWait := tc.writeTimeout
	if writeWait <= 0 {
		writeWait = defaultTunnelWriteWait
	}
	ticker := time.NewTicker(hbInterval)
	defer ticker.Stop()

	writeClose := func(code int, text string) {
		_ = tconn.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = tconn.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, text))
		_ = tconn.conn.Close()
	}

	for {
		select {
		case <-ctx.Done():
			writeClose(websocket.CloseNormalClosure, "visiting disabled")
			return
		case <-tconn.done:
			// Drain any final rejection frame queued right before closeSignal.
			for {
				select {
				case frame := <-tconn.send:
					_ = tconn.conn.SetWriteDeadline(time.Now().Add(writeWait))
					_ = tconn.conn.WriteMessage(frame.msgType, frame.data)
					if frame.closeAfter {
						writeClose(frame.closeCode, frame.closeText)
						return
					}
				default:
					_ = tconn.conn.Close()
					return
				}
			}
		case frame := <-tconn.send:
			_ = tconn.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := tconn.conn.WriteMessage(frame.msgType, frame.data); err != nil {
				tconn.closeSignal()
				_ = tconn.conn.Close()
				return
			}
			if frame.closeAfter {
				writeClose(frame.closeCode, frame.closeText)
				tconn.closeSignal()
				return
			}
		case <-ticker.C:
			st, err := tc.store.Snapshot()
			if err != nil {
				continue
			}
			hb := outboundHeartbeatMsg{
				Type:       msgHostHeartbeat,
				CityID:     cfg.CityID,
				Version:    st.Version,
				CityLevel:  st.CityLevel,
				Livability: ComputeLivability(st),
				TS:         time.Now().Unix(),
			}
			raw, err := json.Marshal(hb)
			if err != nil {
				continue
			}
			_ = tconn.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := tconn.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				tconn.closeSignal()
				_ = tconn.conn.Close()
				return
			}
		}
	}
}

func (tc *TunnelClient) readLoop(tconn *tunnelConn, cfg VisitingConfig) bool {
	var welcomed bool
	var lastSnapReq time.Time
	for {
		msgType, raw, err := tconn.conn.ReadMessage()
		if err != nil {
			return welcomed
		}
		if msgType != websocket.TextMessage {
			tc.rejectAndClose(tconn, "binary", "only JSON text messages are allowed on read-only tunnel")
			return welcomed
		}
		ok, isWelcome := tc.handleReadOnlyRelayMessage(tconn, cfg, raw, &lastSnapReq)
		if isWelcome {
			welcomed = true
		}
		if !ok {
			return welcomed
		}
	}
}

// handleReadOnlyRelayMessage is the zero-trust read-only PublicCityFeed handler.
// It ONLY serves relay.snapshot_req and read-only status frames; every write command
// or unknown message type is rejected and immediately disconnects the tunnel.
func (tc *TunnelClient) handleReadOnlyRelayMessage(tconn *tunnelConn, cfg VisitingConfig, raw []byte, lastSnapReq *time.Time) (bool, bool) {
	var env relayInboundEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || strings.TrimSpace(env.Type) == "" {
		tc.rejectAndClose(tconn, "", "malformed message on read-only tunnel")
		return false, false
	}

	switch env.Type {
	case msgRelayWelcome:
		tc.mu.Lock()
		if tc.activeConn == tconn {
			tc.connected = true
			tc.lastError = ""
			tc.connectedAt = time.Now().Unix()
		}
		tc.mu.Unlock()
		return true, true
	case msgRelayPong:
		return true, false
	case msgRelayVisitorCount:
		count := env.VisitorCount
		if count < 0 {
			count = 0
		}
		tc.mu.Lock()
		tc.visitorCount = count
		tc.mu.Unlock()
		return true, false
	case msgRelaySnapshotReq:
		now := time.Now()
		if lastSnapReq != nil && !lastSnapReq.IsZero() && now.Sub(*lastSnapReq) < time.Second {
			tc.mu.Lock()
			cached := tc.lastSnap
			tc.mu.Unlock()
			if cached != nil {
				_ = tconn.enqueueJSON(outboundSnapshotMsg{
					Type:      msgCitySnapshot,
					RequestID: env.RequestID,
					Snapshot:  *cached,
				})
				return true, false
			}
		}
		if lastSnapReq != nil {
			*lastSnapReq = now
		}
		st, err := tc.store.Snapshot()
		if err != nil {
			tc.setLastError(err.Error())
			return true, false
		}
		snap := ExportPublicSnapshot(st, cfg.CityName, cfg.Handle)
		tc.mu.Lock()
		snapCopy := snap
		tc.lastSnap = &snapCopy
		tc.mu.Unlock()
		_ = tconn.enqueueJSON(outboundSnapshotMsg{
			Type:      msgCitySnapshot,
			RequestID: env.RequestID,
			Version:   st.Version,
			Snapshot:  snap,
		})
		return true, false
	case msgRelayError:
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = env.Code
		}
		tc.setLastError(msg)
		return false, false
	default:
		tc.rejectAndClose(tconn, env.Type, "outbound visiting tunnel is strictly read-only")
		return false, false
	}
}

func (tc *TunnelClient) rejectAndClose(tconn *tunnelConn, rejectedType, reason string) {
	tc.mu.Lock()
	tc.rejectedCommands++
	if rejectedType != "" {
		tc.lastError = "rejected command: " + rejectedType
	} else {
		tc.lastError = reason
	}
	tc.mu.Unlock()

	raw, err := json.Marshal(outboundRejectMsg{
		Type:         msgHostReject,
		Code:         "READ_ONLY_TUNNEL",
		RejectedType: rejectedType,
		Message:      reason,
	})
	if err == nil {
		_ = tconn.enqueue(outboundFrame{
			msgType:    websocket.TextMessage,
			data:       raw,
			closeAfter: true,
			closeCode:  websocket.ClosePolicyViolation,
			closeText:  reason,
		})
	}
	tconn.closeSignal()
}

func (tc *TunnelClient) setLastError(msg string) {
	tc.mu.Lock()
	tc.lastError = msg
	tc.mu.Unlock()
}
