package worldrelay

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// ServerOptions configures the HTTP and WebSocket relay server.
type ServerOptions struct {
	PublicURL string
	HubConfig HubConfig
}

// Server exposes the Roami World visiting relay HTTP API, WebSocket endpoints,
// and the embedded Plaza & Live Visitor web app.
type Server struct {
	hub       *RelayHub
	publicURL string
	upgrader  websocket.Upgrader
	mux       *http.ServeMux
	web       *embeddedWeb
}

// NewServer constructs a standalone relay server and its underlying RelayHub.
func NewServer(opts ServerOptions) *Server {
	hub := NewRelayHub(opts.HubConfig)
	return NewServerWithHub(hub, opts.PublicURL)
}

// NewServerWithHub wires an existing RelayHub to HTTP/WS handlers.
func NewServerWithHub(hub *RelayHub, publicURL string) *Server {
	s := &Server{
		hub:       hub,
		publicURL: strings.TrimRight(strings.TrimSpace(publicURL), "/"),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  8192,
			WriteBufferSize: 8192,
			CheckOrigin: func(r *http.Request) bool {
				return true
			},
		},
		mux: http.NewServeMux(),
		web: newEmbeddedWeb(strings.TrimRight(strings.TrimSpace(publicURL), "/")),
	}
	s.registerRoutes()
	return s
}

// Hub returns the underlying RelayHub.
func (s *Server) Hub() *RelayHub {
	return s.hub
}

// Close shuts down the hub and disconnects all active sockets cleanly.
func (s *Server) Close() {
	if s != nil && s.hub != nil {
		s.hub.Close()
	}
}

// ServeHTTP applies permissive CORS headers and routes incoming HTTP/WS requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isWebSocketUpgrade(r) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/healthz", s.handleHealthz)
	s.mux.HandleFunc("/api/city-relay/cities", s.handleCities)
	s.mux.HandleFunc("/city-relay/cities", s.handleCities)
	s.mux.HandleFunc("/api/city-relay/host/register", s.handleHostRegister)
	s.mux.HandleFunc("/city-relay/host/register", s.handleHostRegister)
	s.mux.HandleFunc("/api/city-relay/visit/", s.handleVisitorWS)
	s.mux.HandleFunc("/city-relay/visit/", s.handleVisitorWS)
	s.mux.HandleFunc("/assets/", s.web.handleAsset)
	s.mux.HandleFunc("/", s.web.handleIndex)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	stats := s.hub.Stats()
	writeJSON(w, http.StatusOK, HealthResponse{
		OK:            true,
		Service:       "roami-world-server",
		OnlineCities:  stats.OnlineCities,
		PublicCities:  stats.PublicCities,
		TotalVisitors: stats.TotalVisitors,
		UptimeSec:     stats.UptimeSec,
	})
}

func (s *Server) handleCities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cities := s.hub.PublicCities()
	if cities == nil {
		cities = []PublicCitySummary{}
	}
	writeJSON(w, http.StatusOK, CitiesResponse{Cities: cities})
}

func (s *Server) handleHostRegister(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(HostReadLimitBytes)

	_ = conn.SetReadDeadline(time.Now().Add(s.hub.cfg.HelloReadTimeout))
	msgType, raw, err := conn.ReadMessage()
	if err != nil || msgType != websocket.TextMessage {
		writePreJoinErrorAndClose(conn, RelayErrorMsg{
			Type:    MsgRelayError,
			Code:    "INVALID_HELLO",
			Message: "expected host.hello text frame within deadline",
		}, websocket.ClosePolicyViolation, "invalid hello")
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	var hello HostHelloMsg
	if err := json.Unmarshal(raw, &hello); err != nil {
		writePreJoinErrorAndClose(conn, RelayErrorMsg{
			Type:    MsgRelayError,
			Code:    "INVALID_HELLO",
			Message: "malformed host.hello JSON",
		}, websocket.ClosePolicyViolation, "malformed hello")
		return
	}
	hello.CityID = strings.TrimSpace(hello.CityID)
	hello.Token = strings.TrimSpace(hello.Token)
	hello.Mode = strings.ToLower(strings.TrimSpace(hello.Mode))
	if hello.Type != MsgHostHello || hello.CityID == "" || hello.Token == "" || !IsValidMode(hello.Mode) {
		writePreJoinErrorAndClose(conn, RelayErrorMsg{
			Type:    MsgRelayError,
			Code:    "INVALID_HELLO",
			Message: "host.hello requires non-empty cityId, token, and mode in {public, invite}",
		}, websocket.ClosePolicyViolation, "invalid hello fields")
		return
	}

	hp, err := s.hub.RegisterHost(hello, conn)
	if err != nil {
		switch {
		case errors.Is(err, errCityIDInUse):
			writePreJoinErrorAndClose(conn, RelayErrorMsg{
				Type:    MsgRelayError,
				Code:    "CITY_ID_IN_USE",
				Message: "cityId is already registered by another host",
			}, websocket.ClosePolicyViolation, "cityId in use")
		case errors.Is(err, errRelayFull):
			writePreJoinErrorAndClose(conn, RelayErrorMsg{
				Type:    MsgRelayError,
				Code:    "RELAY_FULL",
				Message: "relay city capacity reached",
			}, websocket.CloseTryAgainLater, "relay full")
		default:
			writePreJoinErrorAndClose(conn, RelayErrorMsg{
				Type:    MsgRelayError,
				Code:    "RELAY_UNAVAILABLE",
				Message: "relay unavailable",
			}, websocket.CloseGoingAway, "relay unavailable")
		}
		return
	}

	cityID := hello.CityID
	defer s.hub.UnregisterHost(cityID, hp)

	for {
		mt, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if mt != websocket.TextMessage {
			continue
		}
		var env HostInboundMsg
		if err := json.Unmarshal(payload, &env); err != nil {
			continue
		}
		switch env.Type {
		case MsgHostHeartbeat:
			s.hub.HandleHostHeartbeat(cityID, hp, env)
		case MsgCitySnapshot:
			s.hub.HandleCitySnapshot(cityID, hp, env)
		case MsgCityDelta:
			s.hub.HandleCityDelta(cityID, hp, env, payload)
		default:
			// Ignore host.reject or unknown frames safely.
		}
	}
}

func (s *Server) handleVisitorWS(w http.ResponseWriter, r *http.Request) {
	cityID := extractVisitCityID(r.URL.Path)

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(VisitorReadLimitBytes)

	if cityID == "" {
		writePreJoinErrorAndClose(conn, HostOfflineMsg{
			Type:   MsgHostOffline,
			Code:   "CITY_OFFLINE",
			Reason: "city is offline",
		}, CloseCityOffline, "city is offline")
		return
	}

	online, requiresInvite := s.hub.CityAccessCheck(cityID)
	if !online {
		writePreJoinErrorAndClose(conn, HostOfflineMsg{
			Type:   MsgHostOffline,
			CityID: cityID,
			Code:   "CITY_OFFLINE",
			Reason: "city is offline",
		}, CloseCityOffline, "city is offline")
		return
	}

	inviteCode := strings.TrimSpace(r.URL.Query().Get("inviteCode"))
	if inviteCode == "" {
		inviteCode = strings.TrimSpace(r.URL.Query().Get("invite"))
	}

	if requiresInvite && inviteCode == "" {
		_ = conn.SetReadDeadline(time.Now().Add(s.hub.cfg.InviteReadTimeout))
		mt, raw, err := conn.ReadMessage()
		_ = conn.SetReadDeadline(time.Time{})
		if err != nil || mt != websocket.TextMessage {
			writePreJoinErrorAndClose(conn, VisitErrorMsg{
				Type:    MsgVisitError,
				Code:    "INVITE_REJECTED",
				Message: "invalid invite code",
			}, CloseInviteRejected, "invalid invite code")
			return
		}
		var joinMsg VisitorInboundMsg
		if err := json.Unmarshal(raw, &joinMsg); err != nil || joinMsg.Type != MsgVisitJoin {
			writePreJoinErrorAndClose(conn, VisitErrorMsg{
				Type:    MsgVisitError,
				Code:    "INVITE_REJECTED",
				Message: "invalid invite code",
			}, CloseInviteRejected, "invalid invite code")
			return
		}
		inviteCode = strings.TrimSpace(joinMsg.InviteCode)
		if inviteCode == "" {
			inviteCode = strings.TrimSpace(joinMsg.Invite)
		}
	}

	vp, err := s.hub.JoinVisitor(cityID, inviteCode, conn)
	if err != nil {
		switch {
		case errors.Is(err, errCityOffline), errors.Is(err, errHubClosed):
			writePreJoinErrorAndClose(conn, HostOfflineMsg{
				Type:   MsgHostOffline,
				CityID: cityID,
				Code:   "CITY_OFFLINE",
				Reason: "city is offline",
			}, CloseCityOffline, "city is offline")
		case errors.Is(err, errInviteRejected):
			writePreJoinErrorAndClose(conn, VisitErrorMsg{
				Type:    MsgVisitError,
				Code:    "INVITE_REJECTED",
				Message: "invalid invite code",
			}, CloseInviteRejected, "invalid invite code")
		case errors.Is(err, errCityFull):
			writePreJoinErrorAndClose(conn, VisitErrorMsg{
				Type:    MsgVisitError,
				Code:    "CITY_FULL",
				Message: "city is full",
			}, CloseCityFull, "city is full")
		default:
			writePreJoinErrorAndClose(conn, VisitErrorMsg{
				Type:    MsgVisitError,
				Code:    "VISIT_ERROR",
				Message: "unable to join city",
			}, websocket.CloseGoingAway, "unable to join city")
		}
		return
	}

	defer s.hub.LeaveVisitor(cityID, vp)

	for {
		mt, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if mt != websocket.TextMessage {
			continue
		}
		var msg VisitorInboundMsg
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case MsgVisitJoin:
			s.hub.HandleVisitorJoinAck(cityID, vp)
		case MsgVisitPing:
			ts := msg.TS
			if ts <= 0 {
				ts = s.hub.cfg.Now().UnixMilli()
			}
			vp.enqueueJSON(VisitPongMsg{
				Type: MsgVisitPong,
				TS:   ts,
			})
		case MsgVisitReact:
			s.hub.HandleVisitorReact(cityID, vp, strings.TrimSpace(msg.Kind), msg.TS)
		default:
			// Ignore unknown frames safely.
		}
	}
}

func extractVisitCityID(rawPath string) string {
	for _, prefix := range []string{"/api/city-relay/visit/", "/city-relay/visit/"} {
		if strings.HasPrefix(rawPath, prefix) {
			rest := strings.TrimPrefix(rawPath, prefix)
			rest = strings.Trim(rest, "/")
			if rest == "" || strings.Contains(rest, "/") {
				return ""
			}
			decoded, err := url.PathUnescape(rest)
			if err != nil {
				return strings.TrimSpace(rest)
			}
			return strings.TrimSpace(decoded)
		}
	}
	return ""
}

func writePreJoinErrorAndClose(conn *websocket.Conn, payload any, closeCode int, closeText string) {
	if raw, err := json.Marshal(payload); err == nil {
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = conn.WriteMessage(websocket.TextMessage, raw)
	}
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(closeCode, closeText))
	_ = conn.Close()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}
