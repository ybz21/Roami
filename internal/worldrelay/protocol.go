package worldrelay

import (
	"encoding/json"
	"strings"
)

// Protocol message types shared between Roami host tunnels, the relay, and visitors.
const (
	// Host -> Relay
	MsgHostHello     = "host.hello"
	MsgHostHeartbeat = "host.heartbeat"
	MsgHostReject    = "host.reject"
	MsgCitySnapshot  = "city.snapshot"
	MsgCityDelta     = "city.delta"

	// Relay -> Host (strict zero-trust read-only allowlist)
	MsgRelayWelcome      = "relay.welcome"
	MsgRelaySnapshotReq  = "relay.snapshot_req"
	MsgRelayVisitorCount = "relay.visitor_count"
	MsgRelayPong         = "relay.pong"
	MsgRelayError        = "relay.error"

	// Visitor -> Relay
	MsgVisitJoin  = "visit.join"
	MsgVisitPing  = "visit.ping"
	MsgVisitReact = "visit.react"

	// Relay -> Visitor
	MsgRelayJoined   = "relay.joined"
	MsgVisitPresence = "visit.presence"
	MsgVisitPong     = "visit.pong"
	MsgVisitError    = "visit.error"
	MsgHostOffline   = "host.offline"
)

// WebSocket application close codes matching frontend/src/features/town/visiting/visit-client.ts.
const (
	CloseInviteRejected = 4003
	CloseCityOffline    = 4004
	CloseCityFull       = 4029
)

// Access modes accepted from hosts.
const (
	ModePublic = "public"
	ModeInvite = "invite"
)

// Limits enforced by the relay.
const (
	HostReadLimitBytes    = 4 << 20 // 4MB for full city snapshots
	VisitorReadLimitBytes = 16 << 10
	DefaultMaxCities      = 500
	DefaultMaxVisitors    = 100
	DefaultCityMaxCap     = 20
)

// IsAllowedHostOutboundType enforces the zero-trust read-only guarantee:
// the relay may ONLY ever send these five message types to a host tunnel.
func IsAllowedHostOutboundType(msgType string) bool {
	switch msgType {
	case MsgRelayWelcome, MsgRelaySnapshotReq, MsgRelayVisitorCount, MsgRelayPong, MsgRelayError:
		return true
	default:
		return false
	}
}

// IsValidReactKind reports whether kind is an accepted ephemeral visitor reaction.
func IsValidReactKind(kind string) bool {
	switch kind {
	case "applause", "sparkle", "heart", "firework":
		return true
	default:
		return false
	}
}

// IsValidMode reports whether a host visiting mode is accepted by the relay.
func IsValidMode(mode string) bool {
	return mode == ModePublic || mode == ModeInvite
}

// HostHelloMsg is the first frame sent by a Roami host tunnel upon connecting.
type HostHelloMsg struct {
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

// HostInboundMsg covers the common envelope fields sent by a host after hello.
type HostInboundMsg struct {
	Type                string            `json:"type"`
	CityID              string            `json:"cityId,omitempty"`
	RequestID           string            `json:"requestId,omitempty"`
	Version             int64             `json:"version,omitempty"`
	CityLevel           int               `json:"cityLevel,omitempty"`
	Livability          int               `json:"livability,omitempty"`
	TS                  int64             `json:"ts,omitempty"`
	Snapshot            json.RawMessage   `json:"snapshot,omitempty"`
	UnlockedDistricts   []string          `json:"unlockedDistricts,omitempty"`
	AddedPlacements     []json.RawMessage `json:"addedPlacements,omitempty"`
	RemovedPlacementIDs []string          `json:"removedPlacementIds,omitempty"`
}

// SnapshotMeta extracts public summary counters from a raw city.snapshot body.
type SnapshotMeta struct {
	CityName          string            `json:"cityName"`
	Handle            string            `json:"handle"`
	CityLevel         int               `json:"cityLevel"`
	Level             int               `json:"level"`
	Livability        int               `json:"livability"`
	UnlockedDistricts []string          `json:"unlockedDistricts"`
	Placements        []json.RawMessage `json:"placements"`
}

// RelayWelcomeMsg acknowledges a host registration.
type RelayWelcomeMsg struct {
	Type   string `json:"type"`
	CityID string `json:"cityId"`
}

// RelaySnapshotReqMsg asks the host tunnel for a fresh sanitized snapshot.
type RelaySnapshotReqMsg struct {
	Type      string `json:"type"`
	RequestID string `json:"requestId"`
}

// RelayVisitorCountMsg notifies the host of the active visitor count.
type RelayVisitorCountMsg struct {
	Type         string `json:"type"`
	VisitorCount int    `json:"visitorCount"`
}

// RelayPongMsg responds to host.heartbeat.
type RelayPongMsg struct {
	Type string `json:"type"`
}

// RelayErrorMsg reports a protocol or registration error to a host.
type RelayErrorMsg struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// VisitorInboundMsg parses visitor frames on /api/city-relay/visit/{cityId}.
type VisitorInboundMsg struct {
	Type       string `json:"type"`
	CityID     string `json:"cityId,omitempty"`
	InviteCode string `json:"inviteCode,omitempty"`
	Invite     string `json:"invite,omitempty"`
	Kind       string `json:"kind,omitempty"`
	TS         int64  `json:"ts,omitempty"`
}

// RelayJoinedMsg acknowledges an accepted visitor join.
type RelayJoinedMsg struct {
	Type         string `json:"type"`
	CityID       string `json:"cityId"`
	CityName     string `json:"cityName"`
	Handle       string `json:"handle"`
	VisitorCount int    `json:"visitorCount"`
}

// VisitPresenceMsg broadcasts active visitor counts to visitors of a city.
type VisitPresenceMsg struct {
	Type         string `json:"type"`
	CityID       string `json:"cityId"`
	VisitorCount int    `json:"visitorCount"`
	MaxVisitors  int    `json:"maxVisitors"`
}

// VisitSnapshotMsg delivers a cached or freshly fetched snapshot to a visitor.
type VisitSnapshotMsg struct {
	Type     string          `json:"type"`
	Version  int64           `json:"version"`
	Snapshot json.RawMessage `json:"snapshot"`
}

// VisitReactMsg broadcasts an ephemeral reaction to all visitors of a city.
type VisitReactMsg struct {
	Type   string `json:"type"`
	CityID string `json:"cityId"`
	Kind   string `json:"kind"`
	TS     int64  `json:"ts"`
}

// VisitPongMsg replies to visit.ping.
type VisitPongMsg struct {
	Type string `json:"type"`
	TS   int64  `json:"ts"`
}

// VisitErrorMsg reports a rejection or error to a visitor.
type VisitErrorMsg struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// HostOfflineMsg notifies visitors when a city is offline or disconnects.
type HostOfflineMsg struct {
	Type   string `json:"type"`
	CityID string `json:"cityId,omitempty"`
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason"`
}

// PublicCitySummary matches frontend PublicCitySummary and never includes token or inviteCode.
type PublicCitySummary struct {
	CityID                string `json:"cityId"`
	CityName              string `json:"cityName"`
	Handle                string `json:"handle"`
	Level                 int    `json:"level"`
	Livability            int    `json:"livability"`
	UnlockedDistrictCount int    `json:"unlockedDistrictCount"`
	BuildingCount         int    `json:"buildingCount"`
	VisitorCount          int    `json:"visitorCount"`
	MaxVisitors           int    `json:"maxVisitors"`
	AccessMode            string `json:"accessMode"`
	Online                bool   `json:"online"`
	UpdatedAt             int64  `json:"updatedAt"`
}

// CitiesResponse is the JSON body for GET /api/city-relay/cities.
type CitiesResponse struct {
	Cities []PublicCitySummary `json:"cities"`
}

// HealthResponse is the JSON body for GET /healthz.
type HealthResponse struct {
	OK            bool   `json:"ok"`
	Service       string `json:"service"`
	OnlineCities  int    `json:"onlineCities"`
	PublicCities  int    `json:"publicCities"`
	TotalVisitors int    `json:"totalVisitors"`
	UptimeSec     int64  `json:"uptimeSec"`
}

func sanitizeCityName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "Roami City"
	}
	return trimmed
}

func sanitizeHandle(handle string) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(handle), "@"))
	if trimmed == "" {
		return "mayor"
	}
	return trimmed
}
