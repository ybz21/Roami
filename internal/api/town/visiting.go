package town

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

var (
	publicURLPattern      = regexp.MustCompile(`https?://\S+`)
	publicUnixPathPattern = regexp.MustCompile(`/(?:home|Users|var|etc|tmp|opt|srv|root)(?:/[^\s,;"']+)+`)
	publicWinPathPattern  = regexp.MustCompile(`[A-Za-z]:\\[^\s,;"']+`)
	publicPRPattern       = regexp.MustCompile(`(?i)\bPR\s*#\d+\b`)
	publicProjectPattern  = regexp.MustCompile(`(?i)\b(?:project|session|swarm|repo)\s*:\s*\S+`)
	publicSlugPattern     = regexp.MustCompile(`\b[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+\b`)
)

const (
	VisitingModeOff    = "off"
	VisitingModeInvite = "invite"
	VisitingModePublic = "public"

	DefaultMaxVisitors = 20
	MaxAllowedVisitors = 100
	MaxCityNameRunes   = 48
	MaxHandleRunes     = 32
	MaxInviteCodeLen   = 64
	MaxRelayURLLen     = 512

	DefaultCityName = "Roami City"
)

// VisitingConfig persists the local opt-in reverse-WS visiting switch inside town-state.json.
// Never included in PublicCitySnapshot.
type VisitingConfig struct {
	Mode        string `json:"mode"`             // "off" | "invite" | "public"
	RelayURL    string `json:"relayUrl"`         // outbound WSS/WS relay URL
	CityID      string `json:"cityId,omitempty"` // opaque random public city ID
	CityName    string `json:"cityName"`
	Handle      string `json:"handle"`
	InviteCode  string `json:"inviteCode,omitempty"`
	MaxVisitors int    `json:"maxVisitors"`
}

// VisitingStatus reports live runtime state of the local outbound read-only tunnel.
type VisitingStatus struct {
	Connected        bool   `json:"connected"`
	Mode             string `json:"mode"`
	CityID           string `json:"cityId,omitempty"`
	RelayURL         string `json:"relayUrl,omitempty"`
	VisitorCount     int    `json:"visitorCount"`
	LastError        string `json:"lastError,omitempty"`
	ConnectedAt      int64  `json:"connectedAt,omitempty"`
	RejectedCommands int64  `json:"rejectedCommands,omitempty"`
}

// VisitingResponse is returned by GET /api/town/visiting and PUT /api/town/visiting.
type VisitingResponse struct {
	Version int64          `json:"version"`
	Config  VisitingConfig `json:"config"`
	Status  VisitingStatus `json:"status"`
}

// UpdateVisitingRequest is the payload for PUT /api/town/visiting.
type UpdateVisitingRequest struct {
	Version     *int64  `json:"version"`
	Mode        string  `json:"mode"`
	RelayURL    *string `json:"relayUrl,omitempty"`
	CityName    *string `json:"cityName,omitempty"`
	Handle      *string `json:"handle,omitempty"`
	InviteCode  *string `json:"inviteCode,omitempty"`
	MaxVisitors *int    `json:"maxVisitors,omitempty"`
}

// PublicPlacement is a strictly sanitized building geometry record safe for external visitors.
// Deliberately excludes Label, Locked, InvestedCredits, BuiltAt, and any local bindings.
type PublicPlacement struct {
	ID      string `json:"id"`
	X       int    `json:"x"`
	Z       int    `json:"z"`
	W       int    `json:"w"`
	H       int    `json:"h"`
	ModelID string `json:"modelId"`
	Tier    int    `json:"tier"`
	Rot     int    `json:"rot"`
	Slot    *int   `json:"slot,omitempty"`
}

// PublicCitySnapshot is the strictly sanitized, read-only city projection sent over the visiting tunnel.
// It MUST NEVER include DistrictBindings, BuildingBindings, SettledDays, PendingBlueprints,
// Inventory, Balance, BaselineDay, VisitingConfig, or custom building labels.
type PublicCitySnapshot struct {
	CityName          string            `json:"cityName"`
	Handle            string            `json:"handle"`
	Seed              int64             `json:"seed"`
	MapSize           int               `json:"mapSize"`
	ChunkSize         int               `json:"chunkSize"`
	CityLevel         int               `json:"cityLevel"`
	Livability        int               `json:"livability"`
	UnlockedDistricts []string          `json:"unlockedDistricts"`
	Roads             []RoadCell        `json:"roads"`
	Placements        []PublicPlacement `json:"placements"`
}

// RoadCoord identifies one removed road tile in a city.delta frame.
type RoadCoord struct {
	X int `json:"x"`
	Z int `json:"z"`
}

// PublicCityDelta carries strictly sanitized incremental city geometry changes.
type PublicCityDelta struct {
	Version             int64             `json:"version"`
	CityLevel           int               `json:"cityLevel"`
	Livability          int               `json:"livability"`
	UnlockedDistricts   []string          `json:"unlockedDistricts,omitempty"`
	AddedPlacements     []PublicPlacement `json:"addedPlacements,omitempty"`
	UpdatedPlacements   []PublicPlacement `json:"updatedPlacements,omitempty"`
	RemovedPlacementIDs []string          `json:"removedPlacementIds,omitempty"`
	AddedRoads          []RoadCell        `json:"addedRoads,omitempty"`
	RemovedRoads        []RoadCoord       `json:"removedRoads,omitempty"`
	levelChanged        bool
	livabilityChanged   bool
}

// HasChanges reports whether the delta contains any visitor-visible change.
func (d PublicCityDelta) HasChanges() bool {
	return d.levelChanged ||
		d.livabilityChanged ||
		len(d.UnlockedDistricts) > 0 ||
		len(d.AddedPlacements) > 0 ||
		len(d.UpdatedPlacements) > 0 ||
		len(d.RemovedPlacementIDs) > 0 ||
		len(d.AddedRoads) > 0 ||
		len(d.RemovedRoads) > 0
}

// ExportPublicSnapshot strips all private host, project, session, ledger, inventory, blueprint,
// and custom label data from TownState, returning only the public 3D city geometry and summary.
func ExportPublicSnapshot(st TownState, cityName, handle string) PublicCitySnapshot {
	districts := make([]string, len(st.UnlockedDistricts))
	copy(districts, st.UnlockedDistricts)
	sort.Strings(districts)

	roads := make([]RoadCell, len(st.Roads))
	for i, r := range st.Roads {
		roads[i] = RoadCell{
			X:    r.X,
			Z:    r.Z,
			Kind: r.Kind,
		}
	}
	sort.Slice(roads, func(i, j int) bool {
		if roads[i].Z != roads[j].Z {
			return roads[i].Z < roads[j].Z
		}
		return roads[i].X < roads[j].X
	})

	placements := make([]PublicPlacement, len(st.Placements))
	for i, b := range st.Placements {
		placements[i] = PublicPlacement{
			ID:      b.ID,
			X:       b.X,
			Z:       b.Z,
			W:       b.W,
			H:       b.H,
			ModelID: b.ModelID,
			Tier:    b.Tier,
			Rot:     normalizeRot(b.Rot),
			Slot:    cloneIntPtr(b.Slot),
		}
	}
	sort.Slice(placements, func(i, j int) bool {
		return placements[i].ID < placements[j].ID
	})

	mapSize := st.MapSize
	if mapSize <= 0 {
		mapSize = WorldSize
	}
	chunkSize := st.ChunkSize
	if chunkSize <= 0 {
		chunkSize = ChunkSize
	}
	level := st.CityLevel
	if level <= 0 {
		level = 1
	}

	return PublicCitySnapshot{
		CityName:          sanitizePublicText(cityName, MaxCityNameRunes),
		Handle:            sanitizePublicText(handle, MaxHandleRunes),
		Seed:              st.Seed,
		MapSize:           mapSize,
		ChunkSize:         chunkSize,
		CityLevel:         level,
		Livability:        ComputeLivability(st),
		UnlockedDistricts: districts,
		Roads:             roads,
		Placements:        placements,
	}
}

// ComputeLivability deterministically computes the 50..100 public livability index from placed models.
func ComputeLivability(st TownState) int {
	score := 60
	for _, b := range st.Placements {
		id := strings.ToLower(b.ModelID)
		category := id
		if idx := strings.IndexByte(id, '/'); idx > 0 {
			category = id[:idx]
		}
		switch category {
		case "parques", "beira_rio", "lazer":
			score += 4
		case "publicos":
			score += 3
		case "vegetacao", "agua", "residuos":
			score += 2
		case "transporte":
			score++
		case "energia":
			if strings.Contains(id, "carvao") || strings.Contains(id, "termo") {
				score -= 5
			} else if strings.Contains(id, "solar") || strings.Contains(id, "eolico") || strings.Contains(id, "mare") || strings.Contains(id, "hidro") {
				score += 2
			} else {
				score++
			}
		case "industrial":
			score -= 3
		}
	}
	if score < 50 {
		return 50
	}
	if score > 100 {
		return 100
	}
	return score
}

// ComputePublicDelta computes a strictly sanitized incremental delta between two public snapshots.
// Because both inputs are already PublicCitySnapshot values, private data can never enter a delta.
func ComputePublicDelta(prev, next PublicCitySnapshot, version int64) PublicCityDelta {
	delta := PublicCityDelta{
		Version:           version,
		CityLevel:         next.CityLevel,
		Livability:        next.Livability,
		levelChanged:      prev.CityLevel != next.CityLevel,
		livabilityChanged: prev.Livability != next.Livability,
	}

	if !equalStringSlices(prev.UnlockedDistricts, next.UnlockedDistricts) {
		delta.UnlockedDistricts = append([]string{}, next.UnlockedDistricts...)
	}

	prevPlacements := make(map[string]PublicPlacement, len(prev.Placements))
	for _, p := range prev.Placements {
		prevPlacements[p.ID] = p
	}
	nextPlacements := make(map[string]PublicPlacement, len(next.Placements))
	for _, p := range next.Placements {
		nextPlacements[p.ID] = p
		old, existed := prevPlacements[p.ID]
		if !existed {
			delta.AddedPlacements = append(delta.AddedPlacements, p)
		} else if !publicPlacementEqual(old, p) {
			delta.UpdatedPlacements = append(delta.UpdatedPlacements, p)
		}
	}
	for id := range prevPlacements {
		if _, exists := nextPlacements[id]; !exists {
			delta.RemovedPlacementIDs = append(delta.RemovedPlacementIDs, id)
		}
	}
	sort.Strings(delta.RemovedPlacementIDs)

	prevRoads := make(map[[2]int]RoadCell, len(prev.Roads))
	for _, r := range prev.Roads {
		prevRoads[[2]int{r.X, r.Z}] = r
	}
	nextRoads := make(map[[2]int]RoadCell, len(next.Roads))
	for _, r := range next.Roads {
		key := [2]int{r.X, r.Z}
		nextRoads[key] = r
		if old, existed := prevRoads[key]; !existed || old.Kind != r.Kind {
			delta.AddedRoads = append(delta.AddedRoads, r)
		}
	}
	for key := range prevRoads {
		if _, exists := nextRoads[key]; !exists {
			delta.RemovedRoads = append(delta.RemovedRoads, RoadCoord{X: key[0], Z: key[1]})
		}
	}
	sort.Slice(delta.RemovedRoads, func(i, j int) bool {
		if delta.RemovedRoads[i].Z != delta.RemovedRoads[j].Z {
			return delta.RemovedRoads[i].Z < delta.RemovedRoads[j].Z
		}
		return delta.RemovedRoads[i].X < delta.RemovedRoads[j].X
	})

	return delta
}

// DefaultVisitingConfig returns the safe-by-default visiting configuration (disabled).
func DefaultVisitingConfig() VisitingConfig {
	return VisitingConfig{
		Mode:        VisitingModeOff,
		MaxVisitors: DefaultMaxVisitors,
	}
}

func normalizeVisitingConfig(cfg *VisitingConfig) {
	if cfg == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Mode)) {
	case VisitingModeInvite:
		cfg.Mode = VisitingModeInvite
	case VisitingModePublic:
		cfg.Mode = VisitingModePublic
	default:
		cfg.Mode = VisitingModeOff
	}
	cfg.RelayURL = strings.TrimSpace(cfg.RelayURL)
	cfg.CityID = strings.TrimSpace(cfg.CityID)
	cfg.CityName = sanitizePublicText(cfg.CityName, MaxCityNameRunes)
	cfg.Handle = sanitizePublicText(cfg.Handle, MaxHandleRunes)
	cfg.InviteCode = strings.TrimSpace(cfg.InviteCode)
	if cfg.MaxVisitors <= 0 {
		cfg.MaxVisitors = DefaultMaxVisitors
	} else if cfg.MaxVisitors > MaxAllowedVisitors {
		cfg.MaxVisitors = MaxAllowedVisitors
	}
}

// VisitingConfig reads the persisted visiting configuration without any write side effects.
func (s *Store) VisitingConfig() (int64, VisitingConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.loadLocked()
	if err != nil {
		return 0, VisitingConfig{}, err
	}
	cfg := pf.State.VisitingConfig
	normalizeVisitingConfig(&cfg)
	return pf.State.Version, cfg, nil
}

// UpdateVisiting validates and persists VisitingConfig with optimistic version locking.
func (s *Store) UpdateVisiting(req UpdateVisitingRequest) (TownState, VisitingConfig, error) {
	if req.Version == nil {
		return TownState{}, VisitingConfig{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != VisitingModeOff && mode != VisitingModeInvite && mode != VisitingModePublic {
		return TownState{}, VisitingConfig{}, apiErr(http.StatusBadRequest, "INVALID_VISITING_MODE", "mode must be off, invite, or public")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, VisitingConfig{}, err
	}
	if *req.Version != pf.State.Version {
		return TownState{}, VisitingConfig{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", fmt.Sprintf("expected version %d, got %d", pf.State.Version, *req.Version))
	}

	cfg := pf.State.VisitingConfig
	normalizeVisitingConfig(&cfg)
	cfg.Mode = mode

	if req.RelayURL != nil {
		raw := strings.TrimSpace(*req.RelayURL)
		if raw == "" {
			cfg.RelayURL = ""
		} else {
			normalized, err := normalizeRelayRegisterURL(raw)
			if err != nil {
				return TownState{}, VisitingConfig{}, apiErr(http.StatusBadRequest, "INVALID_RELAY_URL", err.Error())
			}
			cfg.RelayURL = normalized
		}
	}
	if req.CityName != nil {
		cfg.CityName = sanitizePublicText(*req.CityName, MaxCityNameRunes)
	}
	if req.Handle != nil {
		cfg.Handle = sanitizePublicText(*req.Handle, MaxHandleRunes)
	}
	if req.InviteCode != nil {
		code := strings.TrimSpace(*req.InviteCode)
		if len(code) > MaxInviteCodeLen {
			return TownState{}, VisitingConfig{}, apiErr(http.StatusBadRequest, "INVALID_INVITE_CODE", "inviteCode is too long")
		}
		if code != "" && len(code) < 6 {
			return TownState{}, VisitingConfig{}, apiErr(http.StatusBadRequest, "INVALID_INVITE_CODE", "inviteCode must be at least 6 characters")
		}
		cfg.InviteCode = code
	}
	if req.MaxVisitors != nil {
		mv := *req.MaxVisitors
		if mv < 0 || mv > MaxAllowedVisitors {
			return TownState{}, VisitingConfig{}, apiErr(http.StatusBadRequest, "INVALID_MAX_VISITORS", fmt.Sprintf("maxVisitors must be within [1, %d]", MaxAllowedVisitors))
		}
		if mv == 0 {
			mv = DefaultMaxVisitors
		}
		cfg.MaxVisitors = mv
	}

	if cfg.Mode != VisitingModeOff {
		if cfg.RelayURL == "" {
			return TownState{}, VisitingConfig{}, apiErr(http.StatusBadRequest, "MISSING_RELAY_URL", "relayUrl is required when visiting mode is enabled")
		}
		if _, err := normalizeRelayRegisterURL(cfg.RelayURL); err != nil {
			return TownState{}, VisitingConfig{}, apiErr(http.StatusBadRequest, "INVALID_RELAY_URL", err.Error())
		}
		if cfg.CityID == "" {
			cfg.CityID = newPublicCityID()
		}
		if cfg.CityName == "" {
			cfg.CityName = DefaultCityName
		}
		if cfg.Mode == VisitingModeInvite && cfg.InviteCode == "" {
			cfg.InviteCode = newInviteCode()
		}
	}

	prevVer := pf.State.Version
	pf.State.VisitingConfig = cfg
	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	if pf.Undo != nil && pf.Undo.ValidForVersion == prevVer {
		pf.Undo.ValidForVersion = pf.State.Version
	}

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, VisitingConfig{}, err
	}
	return exportState(pf), cfg, nil
}

func normalizeRelayRegisterURL(raw string) (string, error) {
	if len(raw) > MaxRelayURLLen {
		return "", fmt.Errorf("relayUrl exceeds %d characters", MaxRelayURLLen)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid relayUrl: %w", err)
	}
	if u.User != nil {
		return "", fmt.Errorf("relayUrl must not embed credentials")
	}
	if u.Host == "" {
		return "", fmt.Errorf("relayUrl must include host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("relayUrl must not contain query or fragment")
	}
	switch strings.ToLower(u.Scheme) {
	case "wss", "ws":
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("relayUrl scheme must be ws, wss, http, or https")
	}
	if strings.EqualFold(u.Scheme, "ws") && !isLoopbackRelayHost(u.Hostname()) {
		return "", fmt.Errorf("relayUrl must use wss:// for non-loopback hosts")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/api/city-relay/host/register"
	}
	return u.String(), nil
}

func isLoopbackRelayHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func sanitizePublicText(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || maxRunes <= 0 {
		return ""
	}
	trimmed = publicURLPattern.ReplaceAllString(trimmed, "")
	trimmed = publicUnixPathPattern.ReplaceAllString(trimmed, "")
	trimmed = publicWinPathPattern.ReplaceAllString(trimmed, "")
	trimmed = publicPRPattern.ReplaceAllString(trimmed, "")
	trimmed = publicProjectPattern.ReplaceAllString(trimmed, "")
	trimmed = publicSlugPattern.ReplaceAllString(trimmed, "")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	count := 0
	pendingSpace := false
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			if count > 0 {
				pendingSpace = true
			}
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		needed := 1
		if pendingSpace {
			needed++
		}
		if count+needed > maxRunes {
			break
		}
		if pendingSpace {
			b.WriteByte(' ')
			count++
			pendingSpace = false
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimRight(b.String(), " ")
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func publicPlacementEqual(a, b PublicPlacement) bool {
	if a.ID != b.ID || a.X != b.X || a.Z != b.Z || a.W != b.W || a.H != b.H ||
		a.ModelID != b.ModelID || a.Tier != b.Tier || a.Rot != b.Rot {
		return false
	}
	if a.Slot == nil && b.Slot == nil {
		return true
	}
	if a.Slot == nil || b.Slot == nil {
		return false
	}
	return *a.Slot == *b.Slot
}

func newPublicCityID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "city-" + hex.EncodeToString(b[:])
}

func newInviteCode() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newHostSessionToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
