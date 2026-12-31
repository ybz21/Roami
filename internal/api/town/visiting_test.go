package town

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func TestExportPublicSnapshotStripsAllPrivateFields(t *testing.T) {
	st := TownState{
		SchemaVersion:     CurrentSchemaVersion,
		Version:           7,
		Seed:              DefaultSeed,
		MapSize:           WorldSize,
		ChunkSize:         ChunkSize,
		BaselineDay:       "2026-12-29",
		CityLevel:         5,
		CityXP:            4200,
		UnlockedDistricts: []string{"chunk_3_4", "chunk_3_3"},
		Balance:           TownBalance{Credits: 9999, Compute: 888, Reputation: 77},
		SettledDays: map[string]DayQuota{
			"2026-12-29": {
				CommitCredits:  24,
				SettledCommits: []string{"commit-deadbeef1234", "commit-cafebabe5678"},
				SettledPRs:     []string{"org/private-repo#42:merged"},
				TodoCleared:    true,
				ComputeEarned:  120,
			},
		},
		Roads: []RoadCell{
			{X: 55, Z: 55, Kind: RoadKindAsphalt},
			{X: 56, Z: 55, Kind: RoadKindBridge},
		},
		Placements: []BuildingInstance{
			{
				ID:              "bld-0011223344556677",
				X:               50,
				Z:               50,
				W:               2,
				H:               2,
				ModelID:         "parques/praca_central",
				Tier:            2,
				Rot:             5, // normalized to 1
				Locked:          true,
				InvestedCredits: 450,
				Label:           "Secret Project Alpha /home/alice/secrets sess-secret-777",
				BuiltAt:         1735460000,
			},
		},
		Inventory: []StashedBuilding{
			{
				ID:              "bld-stashed",
				ModelID:         "residencial/casa_simples",
				Tier:            3,
				InvestedCredits: 300,
				Label:           "Stashed Secret Vault",
				BuiltAt:         1735450000,
			},
		},
		DistrictBindings: map[string]string{
			"chunk_3_3": "proj-secret-payments",
		},
		BuildingBindings: map[string]string{
			"bld-0011223344556677": "swarm:swarm-alpha-999",
		},
		PendingBlueprints: []TownBlueprint{
			{
				ID:      "bp-secret-1",
				Author:  "planner-secret",
				Summary: "Migrate prod DB",
			},
		},
		VisitingConfig: VisitingConfig{
			Mode:        VisitingModeInvite,
			RelayURL:    "wss://internal-relay.local/api/city-relay/host/register",
			CityID:      "city-1234",
			CityName:    "Cloud Harbor",
			Handle:      "alice",
			InviteCode:  "ultra-secret-invite-code",
			MaxVisitors: 15,
		},
		CanUndo:   true,
		UpdatedAt: 1735461234,
	}

	snap := ExportPublicSnapshot(st, "  Cloud\tHarbor\n", "alice\x00 ")
	if snap.CityName != "Cloud Harbor" {
		t.Fatalf("CityName = %q, want %q", snap.CityName, "Cloud Harbor")
	}
	if snap.Handle != "alice" {
		t.Fatalf("Handle = %q, want %q", snap.Handle, "alice")
	}
	if snap.Livability < 50 || snap.Livability > 100 {
		t.Fatalf("Livability = %d, want [50, 100]", snap.Livability)
	}
	if len(snap.Placements) != 1 || snap.Placements[0].Rot != 1 {
		t.Fatalf("unexpected placements: %+v", snap.Placements)
	}

	rawBytes, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	raw := string(rawBytes)

	// Strictly assert zero forbidden keys or private values appear anywhere in exported JSON.
	forbiddenSubstrings := []string{
		"districtBindings",
		"buildingBindings",
		"settledDays",
		"pendingBlueprints",
		"inventory",
		"visitingConfig",
		"inviteCode",
		"relayUrl",
		"balance",
		"baselineDay",
		`"investedCredits"`,
		`"locked"`,
		`"label"`,
		`"builtAt"`,
		"proj-secret-payments",
		"swarm-alpha-999",
		"commit-deadbeef1234",
		"org/private-repo#42",
		"planner-secret",
		"Migrate prod DB",
		"Stashed Secret Vault",
		"sess-secret-777",
		"/home/alice/secrets",
		"ultra-secret-invite-code",
		"internal-relay.local",
	}
	for _, needle := range forbiddenSubstrings {
		if strings.Contains(raw, needle) {
			t.Fatalf("public snapshot leaked forbidden substring %q in JSON: %s", needle, raw)
		}
	}

	// Verify exact whitelisted schema keys.
	var top map[string]any
	if err := json.Unmarshal(rawBytes, &top); err != nil {
		t.Fatalf("unmarshal top: %v", err)
	}
	expectedTopKeys := map[string]bool{
		"cityName":          true,
		"handle":            true,
		"seed":              true,
		"mapSize":           true,
		"chunkSize":         true,
		"cityLevel":         true,
		"livability":        true,
		"unlockedDistricts": true,
		"roads":             true,
		"placements":        true,
	}
	if len(top) != len(expectedTopKeys) {
		t.Fatalf("top-level keys = %v, want exact set %v", top, expectedTopKeys)
	}
	for k := range top {
		if !expectedTopKeys[k] {
			t.Fatalf("unexpected top-level key %q", k)
		}
	}

	placements := top["placements"].([]any)
	p0 := placements[0].(map[string]any)
	expectedPlacementKeys := map[string]bool{
		"id":      true,
		"x":       true,
		"z":       true,
		"w":       true,
		"h":       true,
		"modelId": true,
		"tier":    true,
		"rot":     true,
	}
	if len(p0) != len(expectedPlacementKeys) {
		t.Fatalf("placement keys = %v, want exact set %v", p0, expectedPlacementKeys)
	}
	for k := range p0 {
		if !expectedPlacementKeys[k] {
			t.Fatalf("unexpected placement key %q", k)
		}
	}
}

func TestVisitingConfigHTTPValidationPersistenceAndUndoIsolation(t *testing.T) {
	r, store, dataDir := setupTestRouter(t, nil)

	// 1. GET /api/town/visiting is pure read-only and defaults to off.
	w := doJSON(t, r, http.MethodGet, "/api/town/visiting", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /visiting = %d: %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "town", "town-state.json")); !os.IsNotExist(err) {
		t.Fatalf("GET /visiting must not create town-state.json")
	}
	var resp struct {
		Data VisitingResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode visiting: %v", err)
	}
	if resp.Data.Config.Mode != VisitingModeOff || resp.Data.Config.MaxVisitors != DefaultMaxVisitors {
		t.Fatalf("unexpected default config: %+v", resp.Data.Config)
	}

	// 2. Reject missing version, invalid mode, missing relayUrl when enabled.
	if bad := doJSON(t, r, http.MethodPut, "/api/town/visiting", map[string]any{"mode": "public"}); bad.Code != http.StatusBadRequest {
		t.Fatalf("missing version = %d, want 400", bad.Code)
	}
	if bad := doJSON(t, r, http.MethodPut, "/api/town/visiting", map[string]any{"version": resp.Data.Version, "mode": "bogus"}); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode = %d, want 400", bad.Code)
	}
	if bad := doJSON(t, r, http.MethodPut, "/api/town/visiting", map[string]any{"version": resp.Data.Version, "mode": "public"}); bad.Code != http.StatusBadRequest {
		t.Fatalf("missing relayUrl = %d, want 400", bad.Code)
	}
	if bad := doJSON(t, r, http.MethodPut, "/api/town/visiting", map[string]any{"version": resp.Data.Version + 99, "mode": "off"}); bad.Code != http.StatusConflict {
		t.Fatalf("stale version = %d, want 409", bad.Code)
	}

	// 3. Persist off-mode settings cleanly (no outbound dial attempted while off).
	wSave := doJSON(t, r, http.MethodPut, "/api/town/visiting", map[string]any{
		"version":     resp.Data.Version,
		"mode":        "off",
		"relayUrl":    "https://relay.example.com",
		"cityName":    "Harbor View",
		"handle":      "mayor",
		"inviteCode":  "my-invite-123",
		"maxVisitors": 12,
	})
	if wSave.Code != http.StatusOK {
		t.Fatalf("PUT /visiting = %d: %s", wSave.Code, wSave.Body.String())
	}
	var saved struct {
		Data VisitingResponse `json:"data"`
	}
	_ = json.Unmarshal(wSave.Body.Bytes(), &saved)
	if saved.Data.Config.RelayURL != "wss://relay.example.com/api/city-relay/host/register" {
		t.Fatalf("normalized relayUrl = %q", saved.Data.Config.RelayURL)
	}
	if saved.Data.Config.MaxVisitors != 12 || saved.Data.Config.InviteCode != "my-invite-123" {
		t.Fatalf("unexpected saved config: %+v", saved.Data.Config)
	}

	// 4. Reload from disk via a fresh Store to verify town-state.json persistence.
	reloaded := NewStore(dataDir)
	_, loadedCfg, err := reloaded.VisitingConfig()
	if err != nil {
		t.Fatalf("reloaded VisitingConfig: %v", err)
	}
	if loadedCfg.CityName != "Harbor View" || loadedCfg.InviteCode != "my-invite-123" || loadedCfg.MaxVisitors != 12 {
		t.Fatalf("persisted config mismatch: %+v", loadedCfg)
	}

	// 5. Undo after a buy must preserve VisitingConfig.
	st, _ := store.Snapshot()
	x, z := findFreeStarterTile(t, st, store.World())
	if wb := doJSON(t, r, http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "op-vis-undo",
		"version":     st.Version,
		"modelId":     "residencial/casa_simples",
		"x":           x,
		"z":           z,
	}); wb.Code != http.StatusOK {
		t.Fatalf("buy = %d: %s", wb.Code, wb.Body.String())
	}
	st, _ = store.Snapshot()
	if wu := doJSON(t, r, http.MethodPut, "/api/town/visiting", map[string]any{
		"version":  st.Version,
		"mode":     "off",
		"cityName": "Renamed Harbor",
	}); wu.Code != http.StatusOK {
		t.Fatalf("update visiting = %d: %s", wu.Code, wu.Body.String())
	}
	if wUndo := doJSON(t, r, http.MethodPost, "/api/town/undo", nil); wUndo.Code != http.StatusOK {
		t.Fatalf("undo = %d: %s", wUndo.Code, wUndo.Body.String())
	}
	_, afterUndo, _ := store.VisitingConfig()
	if afterUndo.CityName != "Renamed Harbor" {
		t.Fatalf("undo rolled back VisitingConfig: got %q, want %q", afterUndo.CityName, "Renamed Harbor")
	}
}

func TestTunnelClientLifecycleDeltaPushAndZeroTrustReject(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var (
		mu             sync.Mutex
		receivedFrames []map[string]any
		rejectCh       = make(chan map[string]any, 4)
		helloCh        = make(chan map[string]any, 4)
		snapCh         = make(chan map[string]any, 4)
		deltaCh        = make(chan map[string]any, 4)
		connClosedCh   = make(chan struct{}, 4)
		serverConnMu   sync.Mutex
		serverConn     *websocket.Conn
	)

	mockRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverConnMu.Lock()
		serverConn = conn
		serverConnMu.Unlock()
		defer func() {
			_ = conn.Close()
			select {
			case connClosedCh <- struct{}{}:
			default:
			}
		}()

		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var frame map[string]any
			if err := json.Unmarshal(raw, &frame); err != nil {
				continue
			}
			mu.Lock()
			receivedFrames = append(receivedFrames, frame)
			mu.Unlock()
			switch frame["type"] {
			case msgHostHello:
				serverConnMu.Lock()
				_ = conn.WriteJSON(map[string]any{"type": msgRelayWelcome, "cityId": frame["cityId"], "heartbeatIntervalSec": 30})
				serverConnMu.Unlock()
				select {
				case helloCh <- frame:
				default:
				}
			case msgCitySnapshot:
				select {
				case snapCh <- frame:
				default:
				}
			case msgCityDelta:
				select {
				case deltaCh <- frame:
				default:
				}
			case msgHostReject:
				select {
				case rejectCh <- frame:
				default:
				}
			}
		}
	}))
	defer mockRelay.Close()

	wsURL := "ws" + strings.TrimPrefix(mockRelay.URL, "http") + "/api/city-relay/host/register"
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	store := NewStore(dataDir)
	handler := NewHandler(store, nil, dataDir)
	handler.Tunnel.reconnectMin = 50 * time.Millisecond
	handler.Tunnel.reconnectMax = 200 * time.Millisecond
	defer handler.Close()

	router := gin.New()
	handler.Mount(router.Group("/api"))

	// Seed a building with a sensitive label and a district binding.
	st, _ := store.Snapshot()
	x1, z1 := findFreeStarterTile(t, st, store.World())
	if wb := doJSON(t, router, http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "op-seed-1",
		"version":     st.Version,
		"modelId":     "residencial/casa_simples",
		"x":           x1,
		"z":           z1,
		"label":       "TOP-SECRET-LABEL",
	}); wb.Code != http.StatusOK {
		t.Fatalf("seed buy = %d: %s", wb.Code, wb.Body.String())
	}
	st, _ = store.Snapshot()
	if wd := doJSON(t, router, http.MethodPut, "/api/town/bindings/districts/chunk_3_3", map[string]any{
		"version":   st.Version,
		"projectId": "secret-project-xyz",
	}); wd.Code != http.StatusOK {
		t.Fatalf("bind district = %d: %s", wd.Code, wd.Body.String())
	}

	// Enable public visiting -> auto-connects outbound WS and sends host.hello.
	st, _ = store.Snapshot()
	wOn := doJSON(t, router, http.MethodPut, "/api/town/visiting", map[string]any{
		"version":     st.Version,
		"mode":        "public",
		"relayUrl":    wsURL,
		"cityName":    "Sunny Bay",
		"handle":      "dev",
		"inviteCode":  "should-not-leak-in-public",
		"maxVisitors": 15,
	})
	if wOn.Code != http.StatusOK {
		t.Fatalf("PUT /visiting public = %d: %s", wOn.Code, wOn.Body.String())
	}

	select {
	case hello := <-helloCh:
		if hello["mode"] != "public" || hello["cityName"] != "Sunny Bay" {
			t.Fatalf("unexpected hello: %+v", hello)
		}
		if _, leaked := hello["inviteCode"]; leaked && hello["inviteCode"] != "" {
			t.Fatalf("public mode hello leaked inviteCode: %+v", hello)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for host.hello")
	}

	// Request snapshot from relay -> verify sanitized city.snapshot returned.
	serverConnMu.Lock()
	err := serverConn.WriteJSON(map[string]any{"type": msgRelaySnapshotReq, "requestId": "req-1"})
	serverConnMu.Unlock()
	if err != nil {
		t.Fatalf("write snapshot_req: %v", err)
	}
	select {
	case snapFrame := <-snapCh:
		b, _ := json.Marshal(snapFrame)
		if strings.Contains(string(b), "TOP-SECRET-LABEL") || strings.Contains(string(b), "secret-project-xyz") {
			t.Fatalf("snapshot leaked private data: %s", string(b))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for city.snapshot")
	}

	// Local mutation (buy) triggers real-time sanitized city.delta.
	st, _ = store.Snapshot()
	x2, z2 := findFreeStarterTile(t, st, store.World())
	if wb2 := doJSON(t, router, http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "op-delta-1",
		"version":     st.Version,
		"modelId":     "comercial/loja_simples",
		"x":           x2,
		"z":           z2,
		"label":       "PRIVATE-SHOP-SESSION-ID",
	}); wb2.Code != http.StatusOK {
		t.Fatalf("buy #2 = %d: %s", wb2.Code, wb2.Body.String())
	}
	select {
	case deltaFrame := <-deltaCh:
		b, _ := json.Marshal(deltaFrame)
		if !strings.Contains(string(b), "comercial/loja_simples") {
			t.Fatalf("delta missing added building: %s", string(b))
		}
		if strings.Contains(string(b), "PRIVATE-SHOP-SESSION-ID") {
			t.Fatalf("delta leaked private label: %s", string(b))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for city.delta")
	}

	// Forged write command sent over tunnel MUST be rejected with host.reject, disconnect, and never mutate TownState.
	stBeforeForge, _ := store.Snapshot()
	serverConnMu.Lock()
	err = serverConn.WriteJSON(map[string]any{"type": "town.buy", "modelId": "residencial/casa_simples", "x": 50, "z": 51})
	serverConnMu.Unlock()
	if err != nil {
		t.Fatalf("write forged command: %v", err)
	}
	select {
	case rej := <-rejectCh:
		if rej["code"] != "READ_ONLY_TUNNEL" || rej["rejectedType"] != "town.buy" {
			t.Fatalf("unexpected reject frame: %+v", rej)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for host.reject")
	}
	select {
	case <-connClosedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected tunnel connection to close after forged write command")
	}
	stAfterForge, _ := store.Snapshot()
	if stAfterForge.Version != stBeforeForge.Version || len(stAfterForge.Placements) != len(stBeforeForge.Placements) {
		t.Fatalf("forged command mutated TownState: before=%d after=%d", stBeforeForge.Version, stAfterForge.Version)
	}
	if handler.Tunnel.Status().RejectedCommands < 1 {
		t.Fatalf("expected RejectedCommands >= 1, got %d", handler.Tunnel.Status().RejectedCommands)
	}

	// Switch visiting mode to off -> disconnects immediately and stays off.
	st, _ = store.Snapshot()
	wOff := doJSON(t, router, http.MethodPut, "/api/town/visiting", map[string]any{
		"version": st.Version,
		"mode":    "off",
	})
	if wOff.Code != http.StatusOK {
		t.Fatalf("PUT /visiting off = %d: %s", wOff.Code, wOff.Body.String())
	}
	if handler.Tunnel.Status().Connected {
		t.Fatal("expected tunnel to be disconnected immediately after switching to off")
	}
}

func TestPublicPlacementPreservesPropSlotAndDeltaComparison(t *testing.T) {
	slotNE := 1
	slotSE := 3
	base := TownState{
		SchemaVersion:     CurrentSchemaVersion,
		Version:           2,
		Seed:              DefaultSeed,
		MapSize:           WorldSize,
		ChunkSize:         ChunkSize,
		CityLevel:         2,
		UnlockedDistricts: []string{StarterDistrictID},
		Placements: []BuildingInstance{
			{ID: "bld-house", X: 52, Z: 52, W: 1, H: 1, ModelID: "residencial/casa_simples", Tier: 1, Rot: 0},
			{ID: "bld-lamp", X: 55, Z: 55, W: 1, H: 1, ModelID: "mobiliario/poste_luz", Tier: 1, Rot: 2, Slot: &slotNE},
		},
	}

	snap1 := ExportPublicSnapshot(base, "Harbor", "mayor")
	if len(snap1.Placements) != 2 {
		t.Fatalf("placements len = %d, want 2", len(snap1.Placements))
	}
	var housePub, lampPub PublicPlacement
	for _, p := range snap1.Placements {
		if p.ID == "bld-house" {
			housePub = p
		} else if p.ID == "bld-lamp" {
			lampPub = p
		}
	}
	if housePub.Slot != nil {
		t.Fatalf("house slot = %v, want nil", housePub.Slot)
	}
	if lampPub.Slot == nil || *lampPub.Slot != slotNE {
		t.Fatalf("lamp slot = %v, want %d", lampPub.Slot, slotNE)
	}

	// Identical snapshot exported separately (distinct *int pointers with same value) must report zero delta changes.
	snapSame := ExportPublicSnapshot(base, "Harbor", "mayor")
	deltaSame := ComputePublicDelta(snap1, snapSame, 2)
	if deltaSame.HasChanges() {
		t.Fatalf("expected no delta changes for identical prop slot value, got %+v", deltaSame)
	}

	// Changing the prop's corner slot must appear in UpdatedPlacements with the new slot preserved.
	moved := cloneState(base)
	moved.Placements[1].Slot = &slotSE
	snap2 := ExportPublicSnapshot(moved, "Harbor", "mayor")
	deltaMoved := ComputePublicDelta(snap1, snap2, 3)
	if len(deltaMoved.UpdatedPlacements) != 1 || deltaMoved.UpdatedPlacements[0].Slot == nil || *deltaMoved.UpdatedPlacements[0].Slot != slotSE {
		t.Fatalf("expected UpdatedPlacements with slot=%d, got %+v", slotSE, deltaMoved.UpdatedPlacements)
	}
}
