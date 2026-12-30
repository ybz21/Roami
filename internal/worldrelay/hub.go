package worldrelay

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	defaultWriteTimeout      = 10 * time.Second
	defaultSendBufferSize    = 64
	defaultHeartbeatTimeout  = 90 * time.Second
	defaultDeltaSnapThrottle = 2 * time.Second
	defaultReactCooldown     = 1 * time.Second
	defaultHelloReadTimeout  = 10 * time.Second
	defaultInviteReadTimeout = 5 * time.Second
)

var (
	errCityIDInUse    = errors.New("CITY_ID_IN_USE")
	errRelayFull      = errors.New("RELAY_FULL")
	errCityOffline    = errors.New("CITY_OFFLINE")
	errInviteRejected = errors.New("INVITE_REJECTED")
	errCityFull       = errors.New("CITY_FULL")
	errHubClosed      = errors.New("HUB_CLOSED")
)

// HubConfig tunes capacity and timeout limits for a RelayHub.
type HubConfig struct {
	MaxCities          int
	MaxVisitorsPerCity int
	HeartbeatTimeout   time.Duration
	DeltaSnapThrottle  time.Duration
	ReactCooldown      time.Duration
	HelloReadTimeout   time.Duration
	InviteReadTimeout  time.Duration
	WriteTimeout       time.Duration
	SweeperInterval    time.Duration
	Now                func() time.Time
}

func (c *HubConfig) applyDefaults() {
	if c.MaxCities <= 0 {
		c.MaxCities = DefaultMaxCities
	}
	if c.MaxVisitorsPerCity <= 0 {
		c.MaxVisitorsPerCity = DefaultMaxVisitors
	}
	if c.HeartbeatTimeout <= 0 {
		c.HeartbeatTimeout = defaultHeartbeatTimeout
	}
	if c.DeltaSnapThrottle <= 0 {
		c.DeltaSnapThrottle = defaultDeltaSnapThrottle
	}
	if c.ReactCooldown <= 0 {
		c.ReactCooldown = defaultReactCooldown
	}
	if c.HelloReadTimeout <= 0 {
		c.HelloReadTimeout = defaultHelloReadTimeout
	}
	if c.InviteReadTimeout <= 0 {
		c.InviteReadTimeout = defaultInviteReadTimeout
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = defaultWriteTimeout
	}
	if c.SweeperInterval <= 0 {
		iv := c.HeartbeatTimeout / 3
		if iv > 5*time.Second {
			iv = 5 * time.Second
		}
		if iv < 50*time.Millisecond {
			iv = 50 * time.Millisecond
		}
		c.SweeperInterval = iv
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}

type outboundFrame struct {
	data       []byte
	closeAfter bool
	closeCode  int
	closeText  string
}

// wsPeer wraps one WebSocket connection with a serialized non-blocking writer goroutine.
type wsPeer struct {
	conn         *websocket.Conn
	writeTimeout time.Duration
	send         chan outboundFrame
	done         chan struct{}
	closeOnce    sync.Once
}

func newWSPeer(conn *websocket.Conn, writeTimeout time.Duration) *wsPeer {
	p := &wsPeer{
		conn:         conn,
		writeTimeout: writeTimeout,
		send:         make(chan outboundFrame, defaultSendBufferSize),
		done:         make(chan struct{}),
	}
	go p.writeLoop()
	return p
}

func (p *wsPeer) writeLoop() {
	defer func() {
		p.signalDone()
		_ = p.conn.Close()
	}()

	writeClose := func(code int, text string) {
		_ = p.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = p.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, text))
	}

	for {
		select {
		case <-p.done:
			return
		case frame := <-p.send:
			if len(frame.data) > 0 {
				_ = p.conn.SetWriteDeadline(time.Now().Add(p.writeTimeout))
				if err := p.conn.WriteMessage(websocket.TextMessage, frame.data); err != nil {
					return
				}
			}
			if frame.closeAfter {
				writeClose(frame.closeCode, frame.closeText)
				return
			}
		}
	}
}

func (p *wsPeer) enqueueRaw(data []byte) bool {
	select {
	case <-p.done:
		return false
	case p.send <- outboundFrame{data: data}:
		return true
	default:
		return false
	}
}

func (p *wsPeer) enqueueJSON(v any) bool {
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return p.enqueueRaw(raw)
}

func (p *wsPeer) sendAndClose(v any, closeCode int, closeText string) {
	var raw []byte
	if v != nil {
		raw, _ = json.Marshal(v)
	}
	frame := outboundFrame{
		data:       raw,
		closeAfter: true,
		closeCode:  closeCode,
		closeText:  closeText,
	}
	select {
	case <-p.done:
		return
	case p.send <- frame:
		return
	default:
		// If the peer's buffer is saturated, force-close immediately to avoid blocking the hub.
		p.forceClose()
	}
}

func (p *wsPeer) forceClose() {
	p.signalDone()
	_ = p.conn.Close()
}

func (p *wsPeer) signalDone() {
	p.closeOnce.Do(func() {
		close(p.done)
	})
}

// hostPeer wraps a host tunnel connection and enforces the zero-trust read-only outbound allowlist.
type hostPeer struct {
	*wsPeer
}

func (h *hostPeer) sendAllowed(msgType string, payload any) bool {
	if h == nil || !IsAllowedHostOutboundType(msgType) {
		return false
	}
	return h.enqueueJSON(payload)
}

type visitorPeer struct {
	*wsPeer
	id          uint64
	gotSnapshot bool
	lastReactAt time.Time
}

type cityRoom struct {
	id                    string
	token                 string
	cityName              string
	handle                string
	level                 int
	livability            int
	mode                  string
	inviteCode            string
	maxVisitors           int
	version               int64
	unlockedDistrictCount int
	buildingCount         int
	updatedAt             int64
	lastSeen              time.Time

	host *hostPeer

	snapshot         json.RawMessage
	snapshotVersion  int64
	lastSnapReqAt    time.Time
	pendingSnapTimer *time.Timer

	visitors map[uint64]*visitorPeer
}

// HubStats holds point-in-time counters for /healthz.
type HubStats struct {
	OnlineCities  int
	PublicCities  int
	TotalVisitors int
	UptimeSec     int64
}

// RelayHub manages all online Roami World host tunnels and read-only visitor rooms.
type RelayHub struct {
	cfg       HubConfig
	startedAt time.Time
	seq       atomic.Uint64

	mu     sync.RWMutex
	closed bool
	cities map[string]*cityRoom

	stopCh      chan struct{}
	sweeperDone chan struct{}
	closeOnce   sync.Once
}

// NewRelayHub creates a RelayHub and starts its background heartbeat sweeper.
func NewRelayHub(cfg HubConfig) *RelayHub {
	cfg.applyDefaults()
	h := &RelayHub{
		cfg:         cfg,
		startedAt:   cfg.Now(),
		cities:      make(map[string]*cityRoom),
		stopCh:      make(chan struct{}),
		sweeperDone: make(chan struct{}),
	}
	go h.runSweeper()
	return h
}

// Close stops the heartbeat sweeper and disconnects all active hosts and visitors cleanly.
func (h *RelayHub) Close() {
	h.closeOnce.Do(func() {
		close(h.stopCh)
		<-h.sweeperDone

		h.mu.Lock()
		h.closed = true
		rooms := make([]*cityRoom, 0, len(h.cities))
		for _, room := range h.cities {
			if room.pendingSnapTimer != nil {
				room.pendingSnapTimer.Stop()
				room.pendingSnapTimer = nil
			}
			rooms = append(rooms, room)
		}
		h.cities = make(map[string]*cityRoom)
		h.mu.Unlock()

		for _, room := range rooms {
			for _, v := range room.visitors {
				v.sendAndClose(HostOfflineMsg{
					Type:   MsgHostOffline,
					CityID: room.id,
					Reason: "relay shutting down",
				}, CloseCityOffline, "relay shutting down")
			}
			if room.host != nil {
				room.host.sendAndClose(nil, websocket.CloseGoingAway, "relay shutting down")
			}
		}
	})
}

func (h *RelayHub) nextID(prefix string) string {
	n := h.seq.Add(1)
	return fmt.Sprintf("%s-%d", prefix, n)
}

func (h *RelayHub) runSweeper() {
	defer close(h.sweeperDone)
	ticker := time.NewTicker(h.cfg.SweeperInterval)
	defer ticker.Stop()

	for {
		select {
		case <-h.stopCh:
			return
		case <-ticker.C:
			h.sweepExpiredHosts()
		}
	}
}

func (h *RelayHub) sweepExpiredHosts() {
	now := h.cfg.Now()

	type evicted struct {
		room *cityRoom
		host *hostPeer
	}
	var expired []evicted

	h.mu.Lock()
	for id, room := range h.cities {
		if now.Sub(room.lastSeen) > h.cfg.HeartbeatTimeout {
			if room.pendingSnapTimer != nil {
				room.pendingSnapTimer.Stop()
				room.pendingSnapTimer = nil
			}
			expired = append(expired, evicted{room: room, host: room.host})
			delete(h.cities, id)
		}
	}
	h.mu.Unlock()

	for _, ev := range expired {
		if ev.host != nil {
			ev.host.sendAndClose(RelayErrorMsg{
				Type:    MsgRelayError,
				Code:    "HEARTBEAT_TIMEOUT",
				Message: "host heartbeat timed out",
			}, websocket.CloseGoingAway, "heartbeat timeout")
		}
		for _, v := range ev.room.visitors {
			v.sendAndClose(HostOfflineMsg{
				Type:   MsgHostOffline,
				CityID: ev.room.id,
				Reason: "host disconnected",
			}, CloseCityOffline, "host disconnected")
		}
	}
}

func (h *RelayHub) clampMaxVisitors(requested int) int {
	if requested <= 0 {
		requested = DefaultCityMaxCap
	}
	if requested > h.cfg.MaxVisitorsPerCity {
		requested = h.cfg.MaxVisitorsPerCity
	}
	if requested < 1 {
		requested = 1
	}
	return requested
}

// RegisterHost registers or replaces a host connection after validating host.hello.
// On error, conn is left open so the caller can send a structured relay.error frame and close it.
func (h *RelayHub) RegisterHost(hello HostHelloMsg, conn *websocket.Conn) (*hostPeer, error) {
	cityID := strings.TrimSpace(hello.CityID)
	token := strings.TrimSpace(hello.Token)
	mode := strings.ToLower(strings.TrimSpace(hello.Mode))
	now := h.cfg.Now()

	var hp *hostPeer
	var replacedHost *hostPeer
	var existingVisitors int

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, errHubClosed
	}

	if existing, ok := h.cities[cityID]; ok {
		if subtle.ConstantTimeCompare([]byte(existing.token), []byte(token)) != 1 {
			h.mu.Unlock()
			return nil, errCityIDInUse
		}
		hp = &hostPeer{wsPeer: newWSPeer(conn, h.cfg.WriteTimeout)}
		// Same token reconnecting: cleanly swap the host socket without kicking visitors.
		replacedHost = existing.host
		existing.host = hp
		existing.cityName = sanitizeCityName(hello.CityName)
		existing.handle = sanitizeHandle(hello.Handle)
		if hello.CityLevel > 0 {
			existing.level = hello.CityLevel
		}
		if hello.Livability > 0 {
			existing.livability = hello.Livability
		}
		existing.mode = mode
		existing.inviteCode = strings.TrimSpace(hello.InviteCode)
		existing.maxVisitors = h.clampMaxVisitors(hello.MaxVisitors)
		if hello.Version > 0 {
			existing.version = hello.Version
		}
		existing.lastSeen = now
		existing.updatedAt = now.Unix()
		existing.lastSnapReqAt = now
		existingVisitors = len(existing.visitors)
	} else {
		if len(h.cities) >= h.cfg.MaxCities {
			h.mu.Unlock()
			return nil, errRelayFull
		}
		hp = &hostPeer{wsPeer: newWSPeer(conn, h.cfg.WriteTimeout)}
		level := hello.CityLevel
		if level <= 0 {
			level = 1
		}
		livability := hello.Livability
		if livability <= 0 {
			livability = 68
		}
		h.cities[cityID] = &cityRoom{
			id:                    cityID,
			token:                 token,
			cityName:              sanitizeCityName(hello.CityName),
			handle:                sanitizeHandle(hello.Handle),
			level:                 level,
			livability:            livability,
			mode:                  mode,
			inviteCode:            strings.TrimSpace(hello.InviteCode),
			maxVisitors:           h.clampMaxVisitors(hello.MaxVisitors),
			version:               hello.Version,
			unlockedDistrictCount: 1,
			buildingCount:         0,
			updatedAt:             now.Unix(),
			lastSeen:              now,
			host:                  hp,
			lastSnapReqAt:         now,
			visitors:              make(map[uint64]*visitorPeer),
		}
	}
	h.mu.Unlock()

	if replacedHost != nil {
		replacedHost.sendAndClose(nil, websocket.CloseNormalClosure, "replaced by reconnect")
	}

	hp.sendAllowed(MsgRelayWelcome, RelayWelcomeMsg{
		Type:   MsgRelayWelcome,
		CityID: cityID,
	})
	hp.sendAllowed(MsgRelaySnapshotReq, RelaySnapshotReqMsg{
		Type:      MsgRelaySnapshotReq,
		RequestID: h.nextID("init"),
	})
	if existingVisitors > 0 {
		hp.sendAllowed(MsgRelayVisitorCount, RelayVisitorCountMsg{
			Type:         MsgRelayVisitorCount,
			VisitorCount: existingVisitors,
		})
	}
	return hp, nil
}

// HandleHostHeartbeat refreshes lastSeen and summary metadata, then replies relay.pong.
func (h *RelayHub) HandleHostHeartbeat(cityID string, hp *hostPeer, msg HostInboundMsg) {
	now := h.cfg.Now()

	h.mu.Lock()
	room, ok := h.cities[cityID]
	if ok && room.host == hp {
		room.lastSeen = now
		room.updatedAt = now.Unix()
		if msg.Version > 0 {
			room.version = msg.Version
		}
		if msg.CityLevel > 0 {
			room.level = msg.CityLevel
		}
		if msg.Livability > 0 {
			room.livability = msg.Livability
		}
	}
	h.mu.Unlock()

	if ok {
		hp.sendAllowed(MsgRelayPong, RelayPongMsg{Type: MsgRelayPong})
	}
}

// HandleCitySnapshot caches the latest sanitized snapshot and delivers it to waiting visitors.
func (h *RelayHub) HandleCitySnapshot(cityID string, hp *hostPeer, msg HostInboundMsg) {
	if len(msg.Snapshot) == 0 {
		return
	}
	var meta SnapshotMeta
	_ = json.Unmarshal(msg.Snapshot, &meta)

	now := h.cfg.Now()
	var waiting []*visitorPeer
	var snapVersion int64
	snapCopy := append(json.RawMessage(nil), msg.Snapshot...)

	h.mu.Lock()
	room, ok := h.cities[cityID]
	if ok && room.host == hp {
		room.lastSeen = now
		room.updatedAt = now.Unix()
		room.snapshot = snapCopy
		if msg.Version > 0 {
			room.version = msg.Version
			room.snapshotVersion = msg.Version
		} else if room.snapshotVersion == 0 {
			room.snapshotVersion = room.version
		}
		snapVersion = room.snapshotVersion

		if meta.CityName != "" {
			room.cityName = sanitizeCityName(meta.CityName)
		}
		if meta.Handle != "" {
			room.handle = sanitizeHandle(meta.Handle)
		}
		lvl := meta.CityLevel
		if lvl <= 0 {
			lvl = meta.Level
		}
		if lvl > 0 {
			room.level = lvl
		}
		if meta.Livability > 0 {
			room.livability = meta.Livability
		}
		if len(meta.UnlockedDistricts) > 0 {
			room.unlockedDistrictCount = len(meta.UnlockedDistricts)
		}
		if meta.Placements != nil {
			room.buildingCount = len(meta.Placements)
		}

		for _, v := range room.visitors {
			if !v.gotSnapshot {
				v.gotSnapshot = true
				waiting = append(waiting, v)
			}
		}
	}
	h.mu.Unlock()

	if len(waiting) == 0 {
		return
	}
	frame, err := json.Marshal(VisitSnapshotMsg{
		Type:     MsgCitySnapshot,
		Version:  snapVersion,
		Snapshot: snapCopy,
	})
	if err != nil {
		return
	}
	for _, v := range waiting {
		v.enqueueRaw(frame)
	}
}

// HandleCityDelta updates room metadata, broadcasts the delta frame to visitors,
// and schedules a throttled relay.snapshot_req so new visitors receive fresh snapshots.
func (h *RelayHub) HandleCityDelta(cityID string, hp *hostPeer, msg HostInboundMsg, rawFrame []byte) {
	now := h.cfg.Now()
	var targets []*visitorPeer
	var sendSnapNow bool

	h.mu.Lock()
	room, ok := h.cities[cityID]
	if ok && room.host == hp {
		room.lastSeen = now
		room.updatedAt = now.Unix()
		if msg.Version > 0 {
			room.version = msg.Version
		}
		if msg.CityLevel > 0 {
			room.level = msg.CityLevel
		}
		if msg.Livability > 0 {
			room.livability = msg.Livability
		}
		if len(msg.UnlockedDistricts) > 0 {
			room.unlockedDistrictCount = len(msg.UnlockedDistricts)
		}
		if len(msg.AddedPlacements) > 0 || len(msg.RemovedPlacementIDs) > 0 {
			nextCount := room.buildingCount + len(msg.AddedPlacements) - len(msg.RemovedPlacementIDs)
			if nextCount < 0 {
				nextCount = 0
			}
			room.buildingCount = nextCount
		}

		targets = make([]*visitorPeer, 0, len(room.visitors))
		for _, v := range room.visitors {
			targets = append(targets, v)
		}

		elapsed := now.Sub(room.lastSnapReqAt)
		if elapsed >= h.cfg.DeltaSnapThrottle {
			room.lastSnapReqAt = now
			if room.pendingSnapTimer != nil {
				room.pendingSnapTimer.Stop()
				room.pendingSnapTimer = nil
			}
			sendSnapNow = true
		} else if room.pendingSnapTimer == nil {
			delay := h.cfg.DeltaSnapThrottle - elapsed
			hostRef := hp
			room.pendingSnapTimer = time.AfterFunc(delay, func() {
				h.fireScheduledSnapshotReq(cityID, hostRef)
			})
		}
	}
	h.mu.Unlock()

	if !ok {
		return
	}
	frameCopy := append([]byte(nil), rawFrame...)
	for _, v := range targets {
		v.enqueueRaw(frameCopy)
	}
	if sendSnapNow {
		hp.sendAllowed(MsgRelaySnapshotReq, RelaySnapshotReqMsg{
			Type:      MsgRelaySnapshotReq,
			RequestID: h.nextID("delta"),
		})
	}
}

func (h *RelayHub) fireScheduledSnapshotReq(cityID string, expectedHost *hostPeer) {
	now := h.cfg.Now()
	var send bool

	h.mu.Lock()
	if !h.closed {
		if room, ok := h.cities[cityID]; ok && room.host == expectedHost {
			room.pendingSnapTimer = nil
			room.lastSnapReqAt = now
			send = true
		}
	}
	h.mu.Unlock()

	if send {
		expectedHost.sendAllowed(MsgRelaySnapshotReq, RelaySnapshotReqMsg{
			Type:      MsgRelaySnapshotReq,
			RequestID: h.nextID("delta"),
		})
	}
}

// UnregisterHost takes a city offline when its active host disconnects and notifies visitors.
func (h *RelayHub) UnregisterHost(cityID string, hp *hostPeer) {
	var visitors []*visitorPeer

	h.mu.Lock()
	room, ok := h.cities[cityID]
	if ok && room.host == hp {
		if room.pendingSnapTimer != nil {
			room.pendingSnapTimer.Stop()
			room.pendingSnapTimer = nil
		}
		visitors = make([]*visitorPeer, 0, len(room.visitors))
		for _, v := range room.visitors {
			visitors = append(visitors, v)
		}
		delete(h.cities, cityID)
	}
	h.mu.Unlock()

	hp.forceClose()

	for _, v := range visitors {
		v.sendAndClose(HostOfflineMsg{
			Type:   MsgHostOffline,
			CityID: cityID,
			Reason: "host disconnected",
		}, CloseCityOffline, "host disconnected")
	}
}

// CityAccessCheck inspects whether a city is online and requires an invite code.
func (h *RelayHub) CityAccessCheck(cityID string) (online bool, requiresInvite bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	room, ok := h.cities[cityID]
	if !ok {
		return false, false
	}
	return true, room.mode == ModeInvite
}

// JoinVisitor validates invite & capacity, registers a visitor, notifies host & peers,
// and delivers the cached snapshot (or requests one from the host).
// On error, conn is left open so the caller can send a structured error frame and close code.
func (h *RelayHub) JoinVisitor(cityID, inviteCode string, conn *websocket.Conn) (*visitorPeer, error) {
	var vp *visitorPeer
	var host *hostPeer
	var cityName, handle string
	var visitorCount, maxVisitors int
	var allVisitors []*visitorPeer
	var snapCopy json.RawMessage
	var snapVersion int64
	var requestSnapshot bool

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, errHubClosed
	}
	room, ok := h.cities[cityID]
	if !ok {
		h.mu.Unlock()
		return nil, errCityOffline
	}
	if room.mode == ModeInvite {
		expected := room.inviteCode
		provided := strings.TrimSpace(inviteCode)
		if expected == "" || provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			h.mu.Unlock()
			return nil, errInviteRejected
		}
	}
	if len(room.visitors) >= room.maxVisitors {
		h.mu.Unlock()
		return nil, errCityFull
	}

	vp = &visitorPeer{
		wsPeer: newWSPeer(conn, h.cfg.WriteTimeout),
		id:     h.seq.Add(1),
	}
	room.visitors[vp.id] = vp
	host = room.host
	cityName = room.cityName
	handle = room.handle
	visitorCount = len(room.visitors)
	maxVisitors = room.maxVisitors

	allVisitors = make([]*visitorPeer, 0, len(room.visitors))
	for _, peer := range room.visitors {
		allVisitors = append(allVisitors, peer)
	}

	if len(room.snapshot) > 0 {
		vp.gotSnapshot = true
		snapCopy = append(json.RawMessage(nil), room.snapshot...)
		snapVersion = room.snapshotVersion
	} else {
		requestSnapshot = true
	}

	// Enqueue initial frames for the joining visitor before unlocking so they always precede future deltas.
	vp.enqueueJSON(RelayJoinedMsg{
		Type:         MsgRelayJoined,
		CityID:       cityID,
		CityName:     cityName,
		Handle:       handle,
		VisitorCount: visitorCount,
	})
	presenceRaw, _ := json.Marshal(VisitPresenceMsg{
		Type:         MsgVisitPresence,
		CityID:       cityID,
		VisitorCount: visitorCount,
		MaxVisitors:  maxVisitors,
	})
	vp.enqueueRaw(presenceRaw)
	if len(snapCopy) > 0 {
		vp.enqueueJSON(VisitSnapshotMsg{
			Type:     MsgCitySnapshot,
			Version:  snapVersion,
			Snapshot: snapCopy,
		})
	}
	h.mu.Unlock()

	if host != nil {
		host.sendAllowed(MsgRelayVisitorCount, RelayVisitorCountMsg{
			Type:         MsgRelayVisitorCount,
			VisitorCount: visitorCount,
		})
		if requestSnapshot {
			host.sendAllowed(MsgRelaySnapshotReq, RelaySnapshotReqMsg{
				Type:      MsgRelaySnapshotReq,
				RequestID: h.nextID("visit"),
			})
		}
	}
	for _, peer := range allVisitors {
		if peer == vp {
			continue
		}
		peer.enqueueRaw(presenceRaw)
	}
	return vp, nil
}

// HandleVisitorJoinAck sends an idempotent relay.joined + visit.presence ack to an already joined visitor.
func (h *RelayHub) HandleVisitorJoinAck(cityID string, vp *visitorPeer) {
	h.mu.RLock()
	room, ok := h.cities[cityID]
	if !ok {
		h.mu.RUnlock()
		return
	}
	joined := RelayJoinedMsg{
		Type:         MsgRelayJoined,
		CityID:       cityID,
		CityName:     room.cityName,
		Handle:       room.handle,
		VisitorCount: len(room.visitors),
	}
	presence := VisitPresenceMsg{
		Type:         MsgVisitPresence,
		CityID:       cityID,
		VisitorCount: len(room.visitors),
		MaxVisitors:  room.maxVisitors,
	}
	h.mu.RUnlock()

	vp.enqueueJSON(joined)
	vp.enqueueJSON(presence)
}

// HandleVisitorReact validates, rate-limits (1s cooldown per visitor), and broadcasts visit.react
// exclusively to visitors in that city room (NEVER to the host tunnel).
func (h *RelayHub) HandleVisitorReact(cityID string, vp *visitorPeer, kind string, ts int64) bool {
	if !IsValidReactKind(kind) {
		return false
	}
	now := h.cfg.Now()

	var targets []*visitorPeer
	h.mu.Lock()
	room, ok := h.cities[cityID]
	if !ok {
		h.mu.Unlock()
		return false
	}
	if _, exists := room.visitors[vp.id]; !exists {
		h.mu.Unlock()
		return false
	}
	if !vp.lastReactAt.IsZero() && now.Sub(vp.lastReactAt) < h.cfg.ReactCooldown {
		h.mu.Unlock()
		return false
	}
	vp.lastReactAt = now
	targets = make([]*visitorPeer, 0, len(room.visitors))
	for _, peer := range room.visitors {
		targets = append(targets, peer)
	}
	h.mu.Unlock()

	if ts <= 0 {
		ts = now.UnixMilli()
	}
	raw, err := json.Marshal(VisitReactMsg{
		Type:   MsgVisitReact,
		CityID: cityID,
		Kind:   kind,
		TS:     ts,
	})
	if err != nil {
		return false
	}
	for _, peer := range targets {
		peer.enqueueRaw(raw)
	}
	return true
}

// LeaveVisitor removes a visitor and updates host visitor count + remaining visitors' presence.
func (h *RelayHub) LeaveVisitor(cityID string, vp *visitorPeer) {
	var host *hostPeer
	var remaining []*visitorPeer
	var visitorCount, maxVisitors int

	h.mu.Lock()
	if room, ok := h.cities[cityID]; ok {
		if _, exists := room.visitors[vp.id]; exists {
			delete(room.visitors, vp.id)
			host = room.host
			visitorCount = len(room.visitors)
			maxVisitors = room.maxVisitors
			remaining = make([]*visitorPeer, 0, len(room.visitors))
			for _, peer := range room.visitors {
				remaining = append(remaining, peer)
			}
		}
	}
	h.mu.Unlock()

	vp.forceClose()

	if host != nil {
		host.sendAllowed(MsgRelayVisitorCount, RelayVisitorCountMsg{
			Type:         MsgRelayVisitorCount,
			VisitorCount: visitorCount,
		})
	}
	if len(remaining) > 0 {
		presenceRaw, _ := json.Marshal(VisitPresenceMsg{
			Type:         MsgVisitPresence,
			CityID:       cityID,
			VisitorCount: visitorCount,
			MaxVisitors:  maxVisitors,
		})
		for _, peer := range remaining {
			peer.enqueueRaw(presenceRaw)
		}
	}
}

// PublicCities returns a deterministically sorted list of currently online public cities.
// Invite-only cities, host tokens, and invite codes are NEVER exposed.
func (h *RelayHub) PublicCities() []PublicCitySummary {
	h.mu.RLock()
	out := make([]PublicCitySummary, 0, len(h.cities))
	for _, room := range h.cities {
		if room.mode != ModePublic {
			continue
		}
		out = append(out, PublicCitySummary{
			CityID:                room.id,
			CityName:              room.cityName,
			Handle:                room.handle,
			Level:                 room.level,
			Livability:            room.livability,
			UnlockedDistrictCount: room.unlockedDistrictCount,
			BuildingCount:         room.buildingCount,
			VisitorCount:          len(room.visitors),
			MaxVisitors:           room.maxVisitors,
			AccessMode:            ModePublic,
			Online:                true,
			UpdatedAt:             room.updatedAt,
		})
	}
	h.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].VisitorCount != out[j].VisitorCount {
			return out[i].VisitorCount > out[j].VisitorCount
		}
		if out[i].Level != out[j].Level {
			return out[i].Level > out[j].Level
		}
		return out[i].CityID < out[j].CityID
	})
	return out
}

// Stats returns point-in-time counters for healthz and UI badges.
func (h *RelayHub) Stats() HubStats {
	h.mu.RLock()
	online := len(h.cities)
	public := 0
	visitors := 0
	for _, room := range h.cities {
		if room.mode == ModePublic {
			public++
		}
		visitors += len(room.visitors)
	}
	h.mu.RUnlock()

	uptime := int64(h.cfg.Now().Sub(h.startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}
	return HubStats{
		OnlineCities:  online,
		PublicCities:  public,
		TotalVisitors: visitors,
		UptimeSec:     uptime,
	}
}
