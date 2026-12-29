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
	MsgVisitPresence     = "visit.presence"

	CloseCodeProtocolError = 4001
	CloseCodeInvalidInvite = 4003
	CloseCodeCityOffline   = 4004
	CloseCodeCityFull      = 4029
)

var allowedReactKinds = map[string]bool{
	"applause": true,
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
	Invite     string `json:"invite,omitempty"`
	Kind       string `json:"kind,omitempty"`
	X          int    `json:"x,omitempty"`
	Z          int    `json:"z,omitempty"`
}

type visitPresenceMsg struct {
	Type         string `json:"type"`
	CityID       string `json:"cityId"`
	VisitorCount int    `json:"visitorCount"`
	MaxVisitors  int    `json:"maxVisitors"`
	TS           int64  `json:"ts"`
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
		k = "applause"
	}
	return k, allowedReactKinds[k]
}

// Strict schema whitelist structs for relay-side re-marshaling (prevents unwhitelisted host fields from reaching visitors).
type whitelistedPlacement struct {
	ID      string `json:"id"`
	ModelID string `json:"modelId"`
	X       int    `json:"x"`
	Z       int    `json:"z"`
	W       int    `json:"w"`
	H       int    `json:"h"`
	Rot     int    `json:"rot"`
	Tier    int    `json:"tier"`
}

type whitelistedRoad struct {
	X    int    `json:"x"`
	Z    int    `json:"z"`
	Kind string `json:"kind"`
}

type whitelistedSnapshot struct {
	CityName          string                 `json:"cityName"`
	Handle            string                 `json:"handle"`
	Seed              int64                  `json:"seed,omitempty"`
	MapSize           int                    `json:"mapSize,omitempty"`
	ChunkSize         int                    `json:"chunkSize,omitempty"`
	CityLevel         int                    `json:"cityLevel"`
	Livability        int                    `json:"livability"`
	UnlockedDistricts []string               `json:"unlockedDistricts"`
	Placements        []whitelistedPlacement `json:"placements"`
	Roads             []whitelistedRoad      `json:"roads"`
}

func sanitizeSnapshotPayload(raw json.RawMessage) (json.RawMessage, int, int, error) {
	var snap whitelistedSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, 0, 0, err
	}
	if snap.UnlockedDistricts == nil {
		snap.UnlockedDistricts = []string{}
	}
	if snap.Placements == nil {
		snap.Placements = []whitelistedPlacement{}
	}
	if snap.Roads == nil {
		snap.Roads = []whitelistedRoad{}
	}
	clean, err := json.Marshal(snap)
	if err != nil {
		return nil, 0, 0, err
	}
	return clean, snap.CityLevel, snap.Livability, nil
}

func sanitizeDeltaBroadcast(env hostMessageEnvelope) ([]byte, error) {
	out := struct {
		Type                string                 `json:"type"`
		Version             int64                  `json:"version"`
		CityLevel           int                    `json:"cityLevel"`
		Livability          int                    `json:"livability"`
		UnlockedDistricts   []string               `json:"unlockedDistricts,omitempty"`
		AddedPlacements     []whitelistedPlacement `json:"addedPlacements,omitempty"`
		UpdatedPlacements   []whitelistedPlacement `json:"updatedPlacements,omitempty"`
		RemovedPlacementIDs []string               `json:"removedPlacementIds,omitempty"`
		AddedRoads          []whitelistedRoad      `json:"addedRoads,omitempty"`
		RemovedRoads        []whitelistedRoad      `json:"removedRoads,omitempty"`
		TS                  int64                  `json:"ts,omitempty"`
	}{
		Type:       MsgCityDelta,
		Version:    env.Version,
		CityLevel:  env.CityLevel,
		Livability: env.Livability,
		TS:         env.TS,
	}
	if len(env.UnlockedDistricts) > 0 {
		_ = json.Unmarshal(env.UnlockedDistricts, &out.UnlockedDistricts)
	}
	if len(env.AddedPlacements) > 0 {
		_ = json.Unmarshal(env.AddedPlacements, &out.AddedPlacements)
	}
	if len(env.UpdatedPlacements) > 0 {
		_ = json.Unmarshal(env.UpdatedPlacements, &out.UpdatedPlacements)
	}
	if len(env.RemovedPlacementIDs) > 0 {
		_ = json.Unmarshal(env.RemovedPlacementIDs, &out.RemovedPlacementIDs)
	}
	if len(env.AddedRoads) > 0 {
		_ = json.Unmarshal(env.AddedRoads, &out.AddedRoads)
	}
	if len(env.RemovedRoads) > 0 {
		_ = json.Unmarshal(env.RemovedRoads, &out.RemovedRoads)
	}
	return json.Marshal(out)
}
