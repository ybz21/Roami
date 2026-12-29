package townrelay

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const (
	defaultHeartbeatInterval = 30 * time.Second
	defaultHostTimeout       = 90 * time.Second
	defaultWriteTimeout      = 10 * time.Second
	defaultSnapshotCacheTTL  = 60 * time.Second
	defaultSnapshotReqWait   = 5 * time.Second
	defaultHelloWait         = 10 * time.Second
	defaultReactWindow       = 10 * time.Second
	defaultReactMaxPerWindow = 5
	defaultReactMinInterval  = 500 * time.Millisecond

	maxHostMessageBytes    = 2 * 1024 * 1024 // 2 MB cap for city.snapshot
	maxVisitorMessageBytes = 4 * 1024        // 4 KB cap for visit.join / visit.react
	maxCityIDLen           = 64
	maxCityNameLen         = 64
	maxHandleLen           = 48
)

// Config tunes timers and rate limits for the stateless in-memory relay.
type Config struct {
	HeartbeatInterval  time.Duration
	HostTimeout        time.Duration
	WriteTimeout       time.Duration
	SnapshotCacheTTL   time.Duration
	SnapshotReqTimeout time.Duration
	HelloTimeout       time.Duration
	ReactWindow        time.Duration
	ReactMaxPerWindow  int
	ReactMinInterval   time.Duration
	CheckOrigin        func(r *http.Request) bool
}

// Relay is a lightweight, zero-persistence in-memory WSS relay and online public city directory.
// Cities disappear immediately when their host tunnel disconnects.
type Relay struct {
	cfg      Config
	upgrader websocket.Upgrader

	mu           sync.RWMutex
	rooms        map[string]*cityRoom
	inviteFailMu sync.Mutex
	inviteFails  map[string][]time.Time
	closed       bool
	stopCh       chan struct{}
	closeOnce    sync.Once
	wg           sync.WaitGroup
}

// NewRelay creates a new in-memory Relay and starts its liveness reaper.
func NewRelay(cfg Config) *Relay {
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = defaultHeartbeatInterval
	}
	if cfg.HostTimeout <= 0 {
		cfg.HostTimeout = defaultHostTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultWriteTimeout
	}
	if cfg.SnapshotCacheTTL <= 0 {
		cfg.SnapshotCacheTTL = defaultSnapshotCacheTTL
	}
	if cfg.SnapshotReqTimeout <= 0 {
		cfg.SnapshotReqTimeout = defaultSnapshotReqWait
	}
	if cfg.HelloTimeout <= 0 {
		cfg.HelloTimeout = defaultHelloWait
	}
	if cfg.ReactWindow <= 0 {
		cfg.ReactWindow = defaultReactWindow
	}
	if cfg.ReactMaxPerWindow <= 0 {
		cfg.ReactMaxPerWindow = defaultReactMaxPerWindow
	}
	if cfg.ReactMinInterval == 0 {
		cfg.ReactMinInterval = defaultReactMinInterval
	}
	checkOrigin := cfg.CheckOrigin
	if checkOrigin == nil {
		// Stateless public city-visiting relay uses zero host cookies/auth; allow browser visitors cross-origin.
		checkOrigin = func(*http.Request) bool { return true }
	}

	r := &Relay{
		cfg: cfg,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 8192,
			CheckOrigin:     checkOrigin,
		},
		rooms:       make(map[string]*cityRoom),
		inviteFails: make(map[string][]time.Time),
		stopCh:      make(chan struct{}),
	}

	r.wg.Add(1)
	go r.reapLoop()
	return r
}

// Mount attaches /city-relay/* onto an existing /api router group.
func (r *Relay) Mount(apiGroup *gin.RouterGroup) {
	if apiGroup == nil || r == nil {
		return
	}
	g := apiGroup.Group("/city-relay")
	g.GET("/cities", r.HandleListCities)
	g.GET("/host/register", r.HandleHostRegister)
	g.GET("/visit/:cityId", r.HandleVisit)
}

// Handler returns a standalone http.Handler serving /api/city-relay/*.
func (r *Relay) Handler() http.Handler {
	engine := gin.New()
	engine.Use(gin.Recovery())
	r.Mount(engine.Group("/api"))
	return engine
}

// Close shuts down the reaper and disconnects all live hosts and visitors.
func (r *Relay) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		close(r.stopCh)
		r.mu.Lock()
		r.closed = true
		rooms := make([]*cityRoom, 0, len(r.rooms))
		for _, rm := range r.rooms {
			rooms = append(rooms, rm)
		}
		r.rooms = make(map[string]*cityRoom)
		r.mu.Unlock()

		for _, rm := range rooms {
			rm.closeRoom("relay shutting down")
		}
		r.wg.Wait()
	})
}

// ListPublicCities returns a deterministic snapshot of currently online public cities.
// Invite-only cities are strictly omitted.
func (r *Relay) ListPublicCities() []PublicCityEntry {
	r.mu.RLock()
	rooms := make([]*cityRoom, 0, len(r.rooms))
	for _, rm := range r.rooms {
		rooms = append(rooms, rm)
	}
	r.mu.RUnlock()

	entries := make([]PublicCityEntry, 0, len(rooms))
	for _, rm := range rooms {
		if entry, ok := rm.publicEntry(); ok {
			entries = append(entries, entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].VisitorCount != entries[j].VisitorCount {
			return entries[i].VisitorCount > entries[j].VisitorCount
		}
		if entries[i].CityLevel != entries[j].CityLevel {
			return entries[i].CityLevel > entries[j].CityLevel
		}
		return entries[i].CityID < entries[j].CityID
	})
	return entries
}

// HandleListCities serves GET /api/city-relay/cities.
func (r *Relay) HandleListCities(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Access-Control-Allow-Origin", "*")
	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{
			"cities": r.ListPublicCities(),
		},
	})
}

// HandleHostRegister serves GET /api/city-relay/host/register (outbound reverse WS from a local node).
func (r *Relay) HandleHostRegister(c *gin.Context) {
	if r.isClosed() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "RELAY_CLOSED", "message": "relay is shutting down"}})
		return
	}
	conn, err := r.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(maxHostMessageBytes)
	peer := newWSPeer(conn, r.cfg.WriteTimeout)

	// Require host.hello within HelloTimeout.
	_ = conn.SetReadDeadline(time.Now().Add(r.cfg.HelloTimeout))
	msgType, raw, err := conn.ReadMessage()
	if err != nil || msgType != websocket.TextMessage {
		peer.closeNow()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	var hello hostMessageEnvelope
	if err := json.Unmarshal(raw, &hello); err != nil || hello.Type != MsgHostHello {
		peer.sendAndClose(relayErrorMsg{
			Type:    MsgRelayError,
			Code:    "EXPECTED_HOST_HELLO",
			Message: "first message must be host.hello",
		}, websocket.ClosePolicyViolation, "expected host.hello")
		return
	}

	hello.CityID = strings.TrimSpace(hello.CityID)
	hello.Mode = strings.ToLower(strings.TrimSpace(hello.Mode))
	hello.CityName = trimToLen(strings.TrimSpace(hello.CityName), maxCityNameLen)
	hello.Handle = trimToLen(strings.TrimSpace(hello.Handle), maxHandleLen)
	if hello.CityID == "" || len(hello.CityID) > maxCityIDLen {
		peer.sendAndClose(relayErrorMsg{
			Type:    MsgRelayError,
			Code:    "INVALID_CITY_ID",
			Message: "cityId is required",
		}, websocket.ClosePolicyViolation, "invalid cityId")
		return
	}
	if hello.Mode != ModePublic && hello.Mode != ModeInvite {
		peer.sendAndClose(relayErrorMsg{
			Type:    MsgRelayError,
			Code:    "INVALID_MODE",
			Message: "mode must be public or invite",
		}, websocket.ClosePolicyViolation, "invalid mode")
		return
	}
	if hello.Mode == ModeInvite && strings.TrimSpace(hello.InviteCode) == "" {
		peer.sendAndClose(relayErrorMsg{
			Type:    MsgRelayError,
			Code:    "MISSING_INVITE_CODE",
			Message: "invite mode requires inviteCode",
		}, websocket.ClosePolicyViolation, "missing inviteCode")
		return
	}

	now := time.Now()
	room := newCityRoom(hello, peer, now)

	var replaced *cityRoom
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		peer.closeNow()
		return
	}
	if existing, exists := r.rooms[hello.CityID]; exists {
		if !existing.tokenMatches(hello.Token) {
			r.mu.Unlock()
			peer.sendAndClose(relayErrorMsg{
				Type:    MsgRelayError,
				Code:    "CITY_ID_IN_USE",
				Message: "cityId is already registered by another host",
			}, websocket.ClosePolicyViolation, "cityId in use")
			return
		}
		replaced = existing
	}
	r.rooms[hello.CityID] = room
	r.mu.Unlock()

	if replaced != nil {
		replaced.closeRoom("host reconnected")
	}

	defer func() {
		r.removeRoomIfSame(hello.CityID, room)
		room.closeRoom("host disconnected")
	}()

	_ = peer.enqueueJSON(relayWelcomeMsg{
		Type:                 MsgRelayWelcome,
		CityID:               hello.CityID,
		HeartbeatIntervalSec: int(r.cfg.HeartbeatInterval / time.Second),
	})

	// Host read loop: handles host.heartbeat, city.snapshot, city.delta.
	for {
		_ = conn.SetReadDeadline(time.Now().Add(r.cfg.HostTimeout))
		mt, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if mt != websocket.TextMessage {
			continue
		}
		var env hostMessageEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		now := time.Now()
		switch env.Type {
		case MsgHostHeartbeat:
			room.touchHeartbeat(env.Version, env.CityLevel, env.Livability, now)
			_ = peer.enqueueJSON(relayPongMsg{Type: MsgRelayPong, TS: now.Unix()})
		case MsgCitySnapshot:
			if len(env.Snapshot) == 0 {
				continue
			}
			sanitizedSnap, _, _, err := sanitizeSnapshotPayload(env.Snapshot)
			if err != nil {
				continue
			}
			clean, err := json.Marshal(cleanSnapshotBroadcast{
				Type:     MsgCitySnapshot,
				Version:  env.Version,
				Snapshot: sanitizedSnap,
			})
			if err != nil {
				continue
			}
			room.onHostSnapshot(env.Version, clean, now)
		case MsgCityDelta:
			clean, err := sanitizeDeltaBroadcast(env)
			if err != nil {
				continue
			}
			room.onHostDelta(env.Version, env.CityLevel, env.Livability, clean, now)
		}
	}
}

// HandleVisit serves GET /api/city-relay/visit/:cityId (read-only visitor WebSocket).
func (r *Relay) HandleVisit(c *gin.Context) {
	if r.isClosed() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "RELAY_CLOSED", "message": "relay is shutting down"}})
		return
	}
	cityID := strings.TrimSpace(c.Param("cityId"))
	room := r.getRoom(cityID)
	if room == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "CITY_OFFLINE", "message": "city is offline or does not exist"}})
		return
	}

	inviteCode := strings.TrimSpace(c.Query("inviteCode"))
	if inviteCode == "" {
		inviteCode = strings.TrimSpace(c.Query("invite"))
	}
	if inviteCode == "" {
		inviteCode = strings.TrimSpace(c.Query("code"))
	}
	if inviteCode == "" {
		inviteCode = strings.TrimSpace(c.GetHeader("X-Invite-Code"))
	}

	clientIP := c.ClientIP()
	if !r.allowInviteAttempt(clientIP, time.Now()) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": gin.H{"code": "RATE_LIMITED", "message": "too many invalid invite attempts"}})
		return
	}

	if ok, code, status := room.checkAccess(inviteCode); !ok {
		msg := "cannot join city"
		switch code {
		case "INVALID_INVITE_CODE":
			r.recordInviteFailure(clientIP, time.Now())
			msg = "invalid or missing invite code"
		case "CITY_FULL":
			msg = "city has reached its maximum visitor limit"
		case "CITY_OFFLINE":
			msg = "city is offline"
		}
		c.JSON(status, gin.H{"error": gin.H{"code": code, "message": msg}})
		return
	}

	conn, err := r.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(maxVisitorMessageBytes)
	const visitorIdleTimeout = 120 * time.Second
	_ = conn.SetReadDeadline(time.Now().Add(visitorIdleTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(visitorIdleTimeout))
	})
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(visitorIdleTimeout))
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(r.cfg.WriteTimeout))
	})
	peer := newWSPeer(conn, r.cfg.WriteTimeout)
	vp := &visitorPeer{peer: peer}

	joined, errCode := room.addVisitor(vp, time.Now(), r.cfg.SnapshotCacheTTL, r.cfg.SnapshotReqTimeout)
	if !joined {
		closeCode := CloseCodeCityFull
		if errCode == "CITY_OFFLINE" {
			closeCode = CloseCodeCityOffline
		}
		peer.sendAndClose(relayErrorMsg{
			Type:    MsgRelayError,
			Code:    errCode,
			Message: "unable to join city",
		}, closeCode, errCode)
		return
	}

	defer func() {
		room.removeVisitor(vp)
		peer.closeNow()
	}()

	// Visitor read loop: strictly read-only. Accepts visit.join and rate-limited visit.react.
	// Any write command or unknown frame is rejected and NEVER forwarded to the host.
	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(visitorIdleTimeout))
		if mt != websocket.TextMessage {
			_ = peer.enqueueJSON(relayErrorMsg{
				Type:    MsgRelayError,
				Code:    "READ_ONLY_VISITOR",
				Message: "visitors can only send JSON visit.join or visit.react messages",
			})
			continue
		}
		var env visitorMessageEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			_ = peer.enqueueJSON(relayErrorMsg{
				Type:    MsgRelayError,
				Code:    "BAD_JSON",
				Message: "invalid message payload",
			})
			continue
		}
		switch env.Type {
		case MsgVisitJoin:
			joinCode := strings.TrimSpace(env.InviteCode)
			if joinCode == "" {
				joinCode = strings.TrimSpace(env.Invite)
			}
			if joinCode == "" {
				joinCode = inviteCode
			}
			if room.mode == ModeInvite {
				room.mu.Lock()
				match := subtle.ConstantTimeCompare([]byte(room.inviteCode), []byte(joinCode)) == 1
				room.mu.Unlock()
				if !match {
					r.recordInviteFailure(clientIP, time.Now())
					peer.sendAndClose(relayErrorMsg{
						Type:    MsgRelayError,
						Code:    "INVALID_INVITE_CODE",
						Message: "invalid invite code",
					}, CloseCodeInvalidInvite, "invalid invite code")
					return
				}
			}
			cityName, handle, count := room.joinSummary()
			_ = peer.enqueueJSON(relayJoinedMsg{
				Type:         MsgRelayJoined,
				CityID:       cityID,
				CityName:     cityName,
				Handle:       handle,
				VisitorCount: count,
			})
		case MsgVisitReact:
			kind, ok := normalizeReactKind(env.Kind)
			if !ok {
				_ = peer.enqueueJSON(relayErrorMsg{
					Type:    MsgRelayError,
					Code:    "INVALID_REACT_KIND",
					Message: "unsupported reaction kind",
				})
				continue
			}
			now := time.Now()
			if !vp.allowReact(now, r.cfg.ReactWindow, r.cfg.ReactMaxPerWindow, r.cfg.ReactMinInterval) {
				_ = peer.enqueueJSON(relayErrorMsg{
					Type:    MsgRelayError,
					Code:    "RATE_LIMITED",
					Message: "too many reactions; please slow down",
				})
				continue
			}
			rawReact, err := json.Marshal(cleanReactBroadcast{
				Type:   MsgVisitReact,
				CityID: cityID,
				Kind:   kind,
				X:      env.X,
				Z:      env.Z,
				TS:     now.Unix(),
			})
			if err == nil {
				room.broadcastReact(rawReact)
			}
		default:
			_ = peer.enqueueJSON(relayErrorMsg{
				Type:    MsgRelayError,
				Code:    "READ_ONLY_VISITOR",
				Message: "visiting channel is strictly read-only",
			})
		}
	}
}

func (r *Relay) getRoom(cityID string) *cityRoom {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.rooms[cityID]
}

func (r *Relay) removeRoomIfSame(cityID string, target *cityRoom) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rooms[cityID] == target {
		delete(r.rooms, cityID)
	}
}

func (r *Relay) isClosed() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.closed
}

func (r *Relay) reapLoop() {
	defer r.wg.Done()
	interval := r.cfg.HostTimeout / 3
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	if interval > 15*time.Second {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stopCh:
			return
		case now := <-ticker.C:
			r.reapExpired(now)
		}
	}
}

func (r *Relay) reapExpired(now time.Time) {
	r.mu.Lock()
	var expired []*cityRoom
	for id, rm := range r.rooms {
		if rm.isExpired(now, r.cfg.HostTimeout) {
			delete(r.rooms, id)
			expired = append(expired, rm)
		}
	}
	r.mu.Unlock()

	for _, rm := range expired {
		rm.closeRoom("host heartbeat timeout")
	}
}

func (r *Relay) allowInviteAttempt(ip string, now time.Time) bool {
	if ip == "" {
		return true
	}
	const maxFails = 10
	const window = time.Minute
	r.inviteFailMu.Lock()
	defer r.inviteFailMu.Unlock()
	list := r.inviteFails[ip]
	kept := list[:0]
	for _, ts := range list {
		if now.Sub(ts) < window {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(r.inviteFails, ip)
		return true
	}
	r.inviteFails[ip] = kept
	return len(kept) < maxFails
}

func (r *Relay) recordInviteFailure(ip string, now time.Time) {
	if ip == "" {
		return
	}
	r.inviteFailMu.Lock()
	defer r.inviteFailMu.Unlock()
	r.inviteFails[ip] = append(r.inviteFails[ip], now)
}

func trimToLen(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Trim on rune boundary.
	runes := []rune(s)
	for len(string(runes)) > maxBytes && len(runes) > 0 {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}
