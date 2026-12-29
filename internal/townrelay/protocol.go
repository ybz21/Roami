package townrelay

import (
	"encoding/json"
	"strings"
)

const (
	ModePublic = "public"
	ModeInvite = "invite"

	MsgHostHello         = "host.hello"
	MsgHostHeartbeat     = "host.heartbeat"
	MsgHostReject        = "host.reject"
	MsgCitySnapshot      = "city.snapshot"
	MsgCityDelta         = "city.delta"
	MsgRelayWelcome      = "relay.welcome"
	MsgRelaySnapshotReq  = "relay.snapshot_req"
	MsgRelayVisitorCount = "relay.visitor_count"
	MsgRelayPong         = "relay.pong"
	MsgRelayJoined       = "relay.joined"
	MsgRelayCityOffline  = "relay.city_offline"
	MsgRelayError        = "relay.error"
	MsgVisitJoin         = "visit.join"
	MsgVisitReact        = "visit.react"
)

var allowedReactKinds = map[string]bool{
	"like":     true,
	"firework": true,
	"clap":     true,
	"heart":    true,
	"sparkle":  true,
}

// PublicCityEntry is the public online directory record returned by GET /api/city-relay/cities.
// Deliberately excludes invite cities, inviteCode, host tokens, IP addresses, and any private data.
type PublicCityEntry struct {
	CityID       string `json:"cityId"`
	CityName     string `json:"cityName"`
	Handle       string `json:"handle"`
	CityLevel    int    `json:"cityLevel"`
	Livability   int    `json:"livability"`
	VisitorCount int    `json:"visitorCount"`
	MaxVisitors  int    `json:"maxVisitors"`
	Version      int64  `json:"version"`
	OnlineSince  int64  `json:"onlineSince"`
}

type hostMessageEnvelope struct {
	Type        string          `json:"type"`
	CityID      string          `json:"cityId,omitempty"`
	Token       string          `json:"token,omitempty"`
	CityName    string          `json:"cityName,omitempty"`
	Handle      string          `json:"handle,omitempty"`
	CityLevel   int             `json:"cityLevel,omitempty"`
	Livability  int             `json:"livability,omitempty"`
	Mode        string          `json:"mode,omitempty"`
	InviteCode  string          `json:"inviteCode,omitempty"`
	MaxVisitors int             `json:"maxVisitors,omitempty"`
	Version     int64           `json:"version,omitempty"`
	RequestID   string          `json:"requestId,omitempty"`
	Snapshot    json.RawMessage `json:"snapshot,omitempty"`
	TS          int64           `json:"ts,omitempty"`

	// Delta payload fields forwarded verbatim after envelope validation.
	UnlockedDistricts   json.RawMessage `json:"unlockedDistricts,omitempty"`
	AddedPlacements     json.RawMessage `json:"addedPlacements,omitempty"`
	UpdatedPlacements   json.RawMessage `json:"updatedPlacements,omitempty"`
	RemovedPlacementIDs json.RawMessage `json:"removedPlacementIds,omitempty"`
	AddedRoads          json.RawMessage `json:"addedRoads,omitempty"`
	RemovedRoads        json.RawMessage `json:"removedRoads,omitempty"`
}

type visitorMessageEnvelope struct {
	Type       string `json:"type"`
	CityID     string `json:"cityId,omitempty"`
	InviteCode string `json:"inviteCode,omitempty"`
	Kind       string `json:"kind,omitempty"`
	X          int    `json:"x,omitempty"`
	Z          int    `json:"z,omitempty"`
}

type relayWelcomeMsg struct {
	Type                 string `json:"type"`
	CityID               string `json:"cityId"`
	HeartbeatIntervalSec int    `json:"heartbeatIntervalSec"`
}

type relaySnapshotReqMsg struct {
	Type      string `json:"type"`
	RequestID string `json:"requestId"`
}

type relayVisitorCountMsg struct {
	Type         string `json:"type"`
	VisitorCount int    `json:"visitorCount"`
}

type relayPongMsg struct {
	Type string `json:"type"`
	TS   int64  `json:"ts"`
}

type relayJoinedMsg struct {
	Type         string `json:"type"`
	CityID       string `json:"cityId"`
	CityName     string `json:"cityName"`
	Handle       string `json:"handle"`
	VisitorCount int    `json:"visitorCount"`
}

type relayCityOfflineMsg struct {
	Type   string `json:"type"`
	CityID string `json:"cityId"`
	Reason string `json:"reason"`
}

type relayErrorMsg struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type cleanSnapshotBroadcast struct {
	Type     string          `json:"type"`
	Version  int64           `json:"version"`
	Snapshot json.RawMessage `json:"snapshot"`
}

type cleanDeltaBroadcast struct {
	Type                string          `json:"type"`
	Version             int64           `json:"version"`
	CityLevel           int             `json:"cityLevel"`
	Livability          int             `json:"livability"`
	UnlockedDistricts   json.RawMessage `json:"unlockedDistricts,omitempty"`
	AddedPlacements     json.RawMessage `json:"addedPlacements,omitempty"`
	UpdatedPlacements   json.RawMessage `json:"updatedPlacements,omitempty"`
	RemovedPlacementIDs json.RawMessage `json:"removedPlacementIds,omitempty"`
	AddedRoads          json.RawMessage `json:"addedRoads,omitempty"`
	RemovedRoads        json.RawMessage `json:"removedRoads,omitempty"`
	TS                  int64           `json:"ts,omitempty"`
}

type cleanReactBroadcast struct {
	Type   string `json:"type"`
	CityID string `json:"cityId"`
	Kind   string `json:"kind"`
	X      int    `json:"x,omitempty"`
	Z      int    `json:"z,omitempty"`
	TS     int64  `json:"ts"`
}

func normalizeReactKind(raw string) (string, bool) {
	k := strings.ToLower(strings.TrimSpace(raw))
	if k == "" {
		k = "like"
	}
	return k, allowedReactKinds[k]
}
