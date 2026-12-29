package townrelay

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	peerSendBufSize    = 64
	defaultCloseWait   = 2 * time.Second
	defaultMaxVisitors = 20
	maxAllowedVisitors = 100
)

type peerFrame struct {
	msgType    int
	data       []byte
	closeAfter bool
	closeCode  int
	closeText  string
}

// wsPeer wraps a gorilla/websocket connection with a single dedicated writer goroutine
// so concurrent fan-out broadcasts, pings, and close frames never race.
type wsPeer struct {
	conn         *websocket.Conn
	send         chan peerFrame
	done         chan struct{}
	writeTimeout time.Duration
	closeOnce    sync.Once
}

func newWSPeer(conn *websocket.Conn, writeTimeout time.Duration) *wsPeer {
	if writeTimeout <= 0 {
		writeTimeout = 10 * time.Second
	}
	p := &wsPeer{
		conn:         conn,
		send:         make(chan peerFrame, peerSendBufSize),
		done:         make(chan struct{}),
		writeTimeout: writeTimeout,
	}
	go p.writeLoop()
	return p
}

func (p *wsPeer) writeLoop() {
	defer func() {
		p.signalDone()
		_ = p.conn.Close()
	}()
	for {
		select {
		case <-p.done:
			// Drain one final control/error frame if queued right before close.
			for {
				select {
				case frame := <-p.send:
					_ = p.conn.SetWriteDeadline(time.Now().Add(defaultCloseWait))
					_ = p.conn.WriteMessage(frame.msgType, frame.data)
					if frame.closeAfter {
						_ = p.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(frame.closeCode, frame.closeText))
						return
					}
				default:
					return
				}
			}
		case frame := <-p.send:
			_ = p.conn.SetWriteDeadline(time.Now().Add(p.writeTimeout))
			if err := p.conn.WriteMessage(frame.msgType, frame.data); err != nil {
				return
			}
			if frame.closeAfter {
				_ = p.conn.SetWriteDeadline(time.Now().Add(defaultCloseWait))
				_ = p.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(frame.closeCode, frame.closeText))
				return
			}
		}
	}
}

func (p *wsPeer) enqueueRaw(raw []byte) bool {
	select {
	case <-p.done:
		return false
	case p.send <- peerFrame{msgType: websocket.TextMessage, data: raw}:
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

func (p *wsPeer) sendAndClose(v any, code int, reason string) {
	if v != nil {
		if raw, err := json.Marshal(v); err == nil {
			select {
			case <-p.done:
			case p.send <- peerFrame{
				msgType:    websocket.TextMessage,
				data:       raw,
				closeAfter: true,
				closeCode:  code,
				closeText:  reason,
			}:
				return
			default:
			}
		}
	}
	p.closeWith(code, reason)
}

func (p *wsPeer) closeWith(code int, reason string) {
	select {
	case <-p.done:
		return
	case p.send <- peerFrame{
		msgType:    websocket.CloseMessage,
		data:       websocket.FormatCloseMessage(code, reason),
		closeAfter: true,
		closeCode:  code,
		closeText:  reason,
	}:
		return
	default:
		p.signalDone()
		_ = p.conn.Close()
	}
}

func (p *wsPeer) signalDone() {
	p.closeOnce.Do(func() {
		close(p.done)
	})
}

func (p *wsPeer) closeNow() {
	p.signalDone()
	_ = p.conn.Close()
}

type visitorPeer struct {
	peer       *wsPeer
	reactMu    sync.Mutex
	reactTimes []time.Time
}

func (vp *visitorPeer) allowReact(now time.Time, window time.Duration, maxPerWindow int, minInterval time.Duration) bool {
	vp.reactMu.Lock()
	defer vp.reactMu.Unlock()

	if len(vp.reactTimes) > 0 && minInterval > 0 {
		if now.Sub(vp.reactTimes[len(vp.reactTimes)-1]) < minInterval {
			return false
		}
	}
	cutoff := now.Add(-window)
	kept := vp.reactTimes[:0]
	for _, ts := range vp.reactTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	vp.reactTimes = kept
	if len(vp.reactTimes) >= maxPerWindow {
		return false
	}
	vp.reactTimes = append(vp.reactTimes, now)
	return true
}

// cityRoom holds all ephemeral in-memory routing and snapshot cache state for one live city.
// Zero state is ever written to disk.
type cityRoom struct {
	mu                  sync.Mutex
	cityID              string
	token               string
	mode                string // "public" | "invite"
	inviteCode          string
	cityName            string
	handle              string
	cityLevel           int
	livability          int
	maxVisitors         int
	version             int64
	onlineSince         int64
	lastSeen            time.Time
	host                *wsPeer
	visitors            map[*visitorPeer]struct{}
	cachedSnapshot      []byte
	cachedVersion       int64
	cachedAt            time.Time
	snapshotReqInFlight bool
	snapshotReqAt       time.Time
	pendingWaiters      []*visitorPeer
	closed              bool
}

func newCityRoom(hello hostMessageEnvelope, host *wsPeer, now time.Time) *cityRoom {
	mv := hello.MaxVisitors
	if mv <= 0 {
		mv = defaultMaxVisitors
	} else if mv > maxAllowedVisitors {
		mv = maxAllowedVisitors
	}
	lv := hello.CityLevel
	if lv <= 0 {
		lv = 1
	}
	liv := hello.Livability
	if liv < 0 {
		liv = 0
	} else if liv > 100 {
		liv = 100
	}
	inviteCode := ""
	if hello.Mode == ModeInvite {
		inviteCode = hello.InviteCode
	}
	return &cityRoom{
		cityID:      hello.CityID,
		token:       hello.Token,
		mode:        hello.Mode,
		inviteCode:  inviteCode,
		cityName:    hello.CityName,
		handle:      hello.Handle,
		cityLevel:   lv,
		livability:  liv,
		maxVisitors: mv,
		version:     hello.Version,
		onlineSince: now.Unix(),
		lastSeen:    now,
		host:        host,
		visitors:    make(map[*visitorPeer]struct{}),
	}
}

func (r *cityRoom) tokenMatches(tok string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.token == "" || tok == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(r.token), []byte(tok)) == 1
}

func (r *cityRoom) checkAccess(inviteCode string) (ok bool, code string, httpStatus int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false, "CITY_OFFLINE", 404
	}
	if r.mode == ModeInvite {
		if r.inviteCode == "" || subtle.ConstantTimeCompare([]byte(r.inviteCode), []byte(inviteCode)) != 1 {
			return false, "INVALID_INVITE_CODE", 403
		}
	}
	if len(r.visitors) >= r.maxVisitors {
		return false, "CITY_FULL", 429
	}
	return true, "", 200
}

func (r *cityRoom) publicEntry() (PublicCityEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.mode != ModePublic {
		return PublicCityEntry{}, false
	}
	return PublicCityEntry{
		CityID:       r.cityID,
		CityName:     r.cityName,
		Handle:       r.handle,
		CityLevel:    r.cityLevel,
		Livability:   r.livability,
		VisitorCount: len(r.visitors),
		MaxVisitors:  r.maxVisitors,
		Version:      r.version,
		OnlineSince:  r.onlineSince,
	}, true
}

func (r *cityRoom) joinSummary() (cityName, handle string, visitorCount int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cityName, r.handle, len(r.visitors)
}

func (r *cityRoom) touchHeartbeat(version int64, level, livability int, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.lastSeen = now
	if version > r.version {
		r.version = version
		r.cachedSnapshot = nil
		r.cachedVersion = 0
	}
	if level > 0 {
		r.cityLevel = level
	}
	if livability > 0 && livability <= 100 {
		r.livability = livability
	}
}

func (r *cityRoom) isExpired(now time.Time, timeout time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.closed && now.Sub(r.lastSeen) > timeout
}

// addVisitor registers a visitor and either delivers a cached snapshot immediately
// or coalesces a single relay.snapshot_req to the host.
func (r *cityRoom) addVisitor(vp *visitorPeer, now time.Time, cacheTTL, reqTimeout time.Duration) (joined bool, errCode string) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return false, "CITY_OFFLINE"
	}
	if len(r.visitors) >= r.maxVisitors {
		r.mu.Unlock()
		return false, "CITY_FULL"
	}
	r.visitors[vp] = struct{}{}
	visitorCount := len(r.visitors)
	maxVisitors := r.maxVisitors
	cityID := r.cityID
	host := r.host
	targets := make([]*visitorPeer, 0, len(r.visitors))
	for v := range r.visitors {
		targets = append(targets, v)
	}

	var cached []byte
	var needReq bool
	if len(r.cachedSnapshot) > 0 && r.cachedVersion == r.version && now.Sub(r.cachedAt) < cacheTTL {
		cached = r.cachedSnapshot
	} else {
		r.pendingWaiters = append(r.pendingWaiters, vp)
		if !r.snapshotReqInFlight || now.Sub(r.snapshotReqAt) > reqTimeout {
			r.snapshotReqInFlight = true
			r.snapshotReqAt = now
			needReq = true
		}
	}
	r.mu.Unlock()

	if len(cached) > 0 {
		_ = vp.peer.enqueueRaw(cached)
	} else if needReq && host != nil {
		_ = host.enqueueJSON(relaySnapshotReqMsg{
			Type:      MsgRelaySnapshotReq,
			RequestID: newRequestID(),
		})
	}
	if host != nil {
		_ = host.enqueueJSON(relayVisitorCountMsg{
			Type:         MsgRelayVisitorCount,
			VisitorCount: visitorCount,
		})
	}
	if rawPresence, err := json.Marshal(visitPresenceMsg{
		Type:         MsgVisitPresence,
		CityID:       cityID,
		VisitorCount: visitorCount,
		MaxVisitors:  maxVisitors,
		TS:           now.Unix(),
	}); err == nil {
		for _, v := range targets {
			_ = v.peer.enqueueRaw(rawPresence)
		}
	}
	return true, ""
}

func (r *cityRoom) removeVisitor(vp *visitorPeer) {
	r.mu.Lock()
	if _, existed := r.visitors[vp]; !existed {
		r.mu.Unlock()
		return
	}
	delete(r.visitors, vp)
	if len(r.pendingWaiters) > 0 {
		kept := r.pendingWaiters[:0]
		for _, w := range r.pendingWaiters {
			if w != vp {
				kept = append(kept, w)
			}
		}
		r.pendingWaiters = kept
	}
	visitorCount := len(r.visitors)
	maxVisitors := r.maxVisitors
	cityID := r.cityID
	host := r.host
	closed := r.closed
	targets := make([]*visitorPeer, 0, len(r.visitors))
	if !closed {
		for v := range r.visitors {
			targets = append(targets, v)
		}
	}
	r.mu.Unlock()

	if !closed && host != nil {
		_ = host.enqueueJSON(relayVisitorCountMsg{
			Type:         MsgRelayVisitorCount,
			VisitorCount: visitorCount,
		})
	}
	if !closed && len(targets) > 0 {
		if rawPresence, err := json.Marshal(visitPresenceMsg{
			Type:         MsgVisitPresence,
			CityID:       cityID,
			VisitorCount: visitorCount,
			MaxVisitors:  maxVisitors,
			TS:           time.Now().Unix(),
		}); err == nil {
			for _, v := range targets {
				_ = v.peer.enqueueRaw(rawPresence)
			}
		}
	}
}

// onHostSnapshot caches the clean snapshot in memory and fans it out to all waiting visitors.
func (r *cityRoom) onHostSnapshot(version int64, rawBroadcast []byte, now time.Time) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.lastSeen = now
	r.cachedSnapshot = rawBroadcast
	r.cachedVersion = version
	r.cachedAt = now
	if version > r.version {
		r.version = version
	}
	r.snapshotReqInFlight = false
	waiters := r.pendingWaiters
	r.pendingWaiters = nil
	r.mu.Unlock()

	for _, vp := range waiters {
		if !vp.peer.enqueueRaw(rawBroadcast) {
			vp.peer.closeWith(websocket.CloseGoingAway, "slow visitor")
		}
	}
}

// onHostDelta invalidates stale snapshot cache and fans out city.delta to every connected visitor.
func (r *cityRoom) onHostDelta(version int64, level, livability int, rawBroadcast []byte, now time.Time) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.lastSeen = now
	if version > r.version {
		r.version = version
	}
	if level > 0 {
		r.cityLevel = level
	}
	if livability > 0 && livability <= 100 {
		r.livability = livability
	}
	// Cached snapshot is now behind the latest delta version; next new visitor fetches fresh snapshot.
	r.cachedSnapshot = nil
	r.cachedVersion = 0

	targets := make([]*visitorPeer, 0, len(r.visitors))
	for vp := range r.visitors {
		targets = append(targets, vp)
	}
	r.mu.Unlock()

	for _, vp := range targets {
		if !vp.peer.enqueueRaw(rawBroadcast) {
			vp.peer.closeWith(websocket.CloseGoingAway, "slow visitor")
		}
	}
}

// broadcastReact fans out a rate-limited ephemeral reaction among visitors in memory (never persisted, never sent to host).
func (r *cityRoom) broadcastReact(rawBroadcast []byte) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	targets := make([]*visitorPeer, 0, len(r.visitors))
	for vp := range r.visitors {
		targets = append(targets, vp)
	}
	r.mu.Unlock()

	for _, vp := range targets {
		_ = vp.peer.enqueueRaw(rawBroadcast)
	}
}

// closeRoom tears down the room, notifies all visitors that the city went offline, and closes all sockets.
func (r *cityRoom) closeRoom(reason string) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	host := r.host
	r.host = nil
	visitors := make([]*visitorPeer, 0, len(r.visitors))
	for vp := range r.visitors {
		visitors = append(visitors, vp)
	}
	r.visitors = nil
	r.pendingWaiters = nil
	r.cachedSnapshot = nil
	cityID := r.cityID
	r.mu.Unlock()

	offlineMsg := relayCityOfflineMsg{
		Type:   MsgRelayCityOffline,
		CityID: cityID,
		Reason: reason,
	}
	for _, vp := range visitors {
		vp.peer.sendAndClose(offlineMsg, CloseCodeCityOffline, reason)
	}
	if host != nil {
		host.closeWith(websocket.CloseGoingAway, reason)
	}
}

func newRequestID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "req-" + hex.EncodeToString(b[:])
}
