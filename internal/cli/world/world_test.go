package worldcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type mockTownServer struct {
	mu               sync.Mutex
	state            TownState
	catalog          Catalog
	terrain          map[[2]int]ChunkTerrain
	lastBuyReq       *BuyRequest
	lastRoadsReq     *RoadsRequest
	lastUnlockReq    *UnlockDistrictRequest
	lastProposeReq   *SubmitBlueprintRequest
	lastApproveID    string
	lastApproveVer   int64
	lastRejectID     string
	lastRejectVer    int64
	lastUndoVer      int64
	nextErrorPath    string
	nextErrorStatus  int
	nextErrorCode    string
	nextErrorMessage string
}

func newMockTownServer(t *testing.T) (*mockTownServer, *httptest.Server) {
	t.Helper()
	cells := make([]TerrainCell, chunkSize*chunkSize)
	for lz := 0; lz < chunkSize; lz++ {
		for lx := 0; lx < chunkSize; lx++ {
			idx := lz*chunkSize + lx
			switch {
			case lz == 0 && lx < 3:
				cells[idx] = TerrainCell{Terrain: "hill", Elevation: 0.6}
			case lz == 1 && lx == 2:
				cells[idx] = TerrainCell{Terrain: "forest", Elevation: 0}
			case lz == 14:
				cells[idx] = TerrainCell{Terrain: "sand", Elevation: 0}
			case lz == 15:
				cells[idx] = TerrainCell{Terrain: "water", Elevation: 0}
			default:
				cells[idx] = TerrainCell{Terrain: "grass", Elevation: 0}
			}
		}
	}

	m := &mockTownServer{
		state: TownState{
			SchemaVersion:     1,
			Version:           7,
			Seed:              20261226,
			MapSize:           128,
			ChunkSize:         16,
			CityLevel:         4,
			CityXP:            620,
			UnlockedDistricts: []string{"chunk_3_3"},
			Balance:           TownBalance{Credits: 1500, Compute: 80, Reputation: 120},
			Roads: []RoadCell{
				{X: 55, Z: 50, Kind: "road"},
				{X: 55, Z: 51, Kind: "road"},
			},
			Placements: []BuildingInstance{
				{ID: "bld-1", X: 52, Z: 52, W: 2, H: 1, ModelID: "comercial/loja_esquina", Tier: 1, Rot: 1, Label: "海湾小店"},
				{ID: "bld-2", X: 59, Z: 63, W: 1, H: 1, ModelID: "beira_rio/trapiche", Tier: 1, Rot: 2, Label: "木栈桥"},
			},
			Inventory: []StashedBuilding{},
			PendingBlueprints: []TownBlueprint{
				{
					ID:               "bp-existing",
					Author:           "ai-mayor",
					Summary:          "南岸风铃木景观带",
					BaseVersion:      7,
					CreatedAt:        1700000000,
					ExpiresAt:        1700086400,
					EstimatedCredits: 45,
					Ops: []BlueprintOp{
						{Kind: "buy", ModelID: "vegetacao/ipe_amarelo", X: 50, Z: 60},
					},
				},
			},
			CanUndo: true,
		},
		catalog: Catalog{
			Version:         "1.0",
			TotalModels:     4,
			TotalCategories: 3,
			Items: []CatalogItem{
				{ModelID: "vegetacao/ipe_amarelo", Category: "vegetacao", CategoryZh: "植被与园艺", NameZh: "黄金风铃木", Footprint: "1x1", W: 1, H: 1, Terrain: "flat", UnlockLv: 1, Credits: 15, Effect: "绿化生态"},
				{ModelID: "energia/torre_celular", Category: "energia", CategoryZh: "能源与电信", NameZh: "算力通信塔", Footprint: "1x1", W: 1, H: 1, Terrain: "flat", UnlockLv: 3, Credits: 90, Effect: "通信信号覆盖"},
				{ModelID: "energia/compute_center", Category: "energia", CategoryZh: "能源与电信", NameZh: "AI 算力中心", Footprint: "2x2", W: 2, H: 2, Terrain: "flat", UnlockLv: 4, Credits: 320, Effect: "提供城市算力"},
				{ModelID: "transporte/skyport_hub", Category: "transporte", CategoryZh: "交通枢纽", NameZh: "低空起降枢纽站", Footprint: "2x2", W: 2, H: 2, Terrain: "flat", UnlockLv: 6, Credits: 420, Effect: "低空立体交通"},
			},
		},
		terrain: map[[2]int]ChunkTerrain{
			{3, 3}: {Seed: 20261226, CX: 3, CZ: 3, ChunkSize: 16, Cells: cells},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")

		if m.nextErrorPath != "" && r.URL.Path == m.nextErrorPath {
			status := m.nextErrorStatus
			if status == 0 {
				status = http.StatusBadRequest
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{
					"code":    m.nextErrorCode,
					"message": m.nextErrorMessage,
				},
			})
			m.nextErrorPath = ""
			return
		}

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/town/state":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": m.state})
		case r.Method == http.MethodGet && r.URL.Path == "/api/town/catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": m.catalog})
		case r.Method == http.MethodGet && r.URL.Path == "/api/town/chunks/3/3/terrain":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": m.terrain[[2]int{3, 3}]})
		case r.Method == http.MethodPost && r.URL.Path == "/api/town/buy":
			var req BuyRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "BAD_JSON", "message": err.Error()}})
				return
			}
			m.lastBuyReq = &req
			m.state.Version++
			m.state.Balance.Credits -= 90
			inst := BuildingInstance{ID: "bld-new", ModelID: req.ModelID, X: req.X, Z: req.Z, W: 1, H: 1, Rot: req.Rot, Label: req.Label}
			m.state.Placements = append(m.state.Placements, inst)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": BuyResult{State: m.state, Placement: inst}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/town/roads":
			var req RoadsRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "BAD_JSON", "message": err.Error()}})
				return
			}
			m.lastRoadsReq = &req
			m.state.Version++
			spent := len(req.Cells) * 5
			m.state.Balance.Credits -= spent
			for _, c := range req.Cells {
				if c.Kind != "clear" {
					m.state.Roads = append(m.state.Roads, RoadCell{X: c.X, Z: c.Z, Kind: c.Kind})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": RoadsResult{State: m.state, CreditsSpent: spent}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/town/districts/unlock":
			var req UnlockDistrictRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "BAD_JSON", "message": err.Error()}})
				return
			}
			m.lastUnlockReq = &req
			m.state.Version++
			m.state.Balance.Credits -= 100
			m.state.UnlockedDistricts = append(m.state.UnlockedDistricts, req.DistrictID)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": UnlockDistrictResult{State: m.state, CreditsSpent: 100}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/town/blueprints":
			var req SubmitBlueprintRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "BAD_JSON", "message": err.Error()}})
				return
			}
			m.lastProposeReq = &req
			m.state.Version++
			bp := TownBlueprint{
				ID:               "bp-new",
				Author:           req.Author,
				Summary:          req.Summary,
				BaseVersion:      req.BaseVersion,
				Ops:              req.Ops,
				EstimatedCredits: 320,
			}
			m.state.PendingBlueprints = append(m.state.PendingBlueprints, bp)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": SubmitBlueprintResult{State: m.state, Blueprint: bp}})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/town/blueprints/") && strings.HasSuffix(r.URL.Path, "/approve"):
			var body struct {
				Version int64 `json:"version"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/town/blueprints/"), "/approve")
			m.lastApproveID = id
			m.lastApproveVer = body.Version
			m.state.Version++
			m.state.Balance.Credits -= 45
			bp := TownBlueprint{ID: id, Author: "ai-mayor", Summary: "approved"}
			m.state.PendingBlueprints = nil
			audit := BlueprintAuditEntry{ID: "aud-1", BlueprintID: id, Action: "approved", OpsCount: 1, CreditsSpent: 45, BeforeVersion: body.Version, AfterVersion: m.state.Version}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": ApproveBlueprintResult{State: m.state, Blueprint: bp, Audit: audit}})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/town/blueprints/") && strings.HasSuffix(r.URL.Path, "/reject"):
			var body struct {
				Version int64 `json:"version"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/town/blueprints/"), "/reject")
			m.lastRejectID = id
			m.lastRejectVer = body.Version
			m.state.Version++
			m.state.PendingBlueprints = nil
			audit := BlueprintAuditEntry{ID: "aud-2", BlueprintID: id, Action: "rejected"}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": RejectBlueprintResult{State: m.state, RejectedID: id, Audit: audit}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/town/undo":
			var body struct {
				Version int64 `json:"version"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.lastUndoVer = body.Version
			m.state.Version++
			m.state.CanUndo = false
			_ = json.NewEncoder(w).Encode(map[string]any{"data": m.state})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "NOT_FOUND", "message": r.Method + " " + r.URL.Path}})
		}
	}))
	t.Cleanup(srv.Close)
	return m, srv
}

func runCLI(t *testing.T, serverURL string, stdin string, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("ROAMI_SERVER", serverURL)
	t.Setenv("ROAMI_HOME", t.TempDir())
	var out, errBuf bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestWorldState(t *testing.T) {
	_, srv := newMockTownServer(t)

	code, stdout, stderr := runCLI(t, srv.URL, "", "state")
	if code != 0 {
		t.Fatalf("state failed (%d): %s", code, stderr)
	}
	for _, want := range []string{"version=7", "Lv.4", "资金: 1500", "声望: 120", "chunk_3_3", "已建建筑: 2", "道路格数: 2", "待审蓝图: 1"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("state output missing %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, srv.URL, "", "state", "--json")
	if code != 0 {
		t.Fatalf("state --json failed (%d): %s", code, stderr)
	}
	var parsed stateView
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("decode state json: %v\n%s", err, stdout)
	}
	if parsed.Version != 7 || parsed.Funds != 1500 || parsed.Reputation != 120 || parsed.CityLevel != 4 || parsed.BuildingCount != 2 || parsed.RoadCount != 2 || parsed.PendingBlueprintCount != 1 {
		t.Fatalf("unexpected state json: %+v", parsed)
	}
}

func TestWorldCatalogFiltering(t *testing.T) {
	_, srv := newMockTownServer(t)

	// --unlocked filters out Lv.6 skyport_hub because mock cityLevel is 4.
	code, stdout, stderr := runCLI(t, srv.URL, "", "catalog", "--unlocked", "--json")
	if code != 0 {
		t.Fatalf("catalog --unlocked failed (%d): %s", code, stderr)
	}
	var view catalogView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("decode catalog json: %v\n%s", err, stdout)
	}
	if view.Total != 4 || view.Matched != 3 || view.Filters.CityLevel != 4 {
		t.Fatalf("unexpected catalog filter result: %+v", view)
	}
	for _, item := range view.Items {
		if item.ModelID == "transporte/skyport_hub" {
			t.Fatalf("locked Lv.6 building should have been excluded")
		}
	}

	// --category + --search narrow further.
	code, stdout, stderr = runCLI(t, srv.URL, "", "catalog", "--category", "energia", "--search", "算力中心")
	if code != 0 {
		t.Fatalf("catalog search failed (%d): %s", code, stderr)
	}
	if !strings.Contains(stdout, "energia/compute_center") || strings.Contains(stdout, "torre_celular") {
		t.Fatalf("unexpected catalog table output:\n%s", stdout)
	}
}

func TestWorldMapOverlayAndASCII(t *testing.T) {
	_, srv := newMockTownServer(t)

	code, stdout, stderr := runCLI(t, srv.URL, "", "map", "--cx", "3", "--cz", "3")
	if code != 0 {
		t.Fatalf("map failed (%d): %s", code, stderr)
	}
	for _, want := range []string{
		"chunk_3_3 (已解锁)",
		"X[48..63] Z[48..63]",
		"图例: .草地 F森林 S沙滩 ~海域 H丘陵 #道路 B建筑",
		"z= 48  HHH",
		"z= 49  ..F",
		"z= 50  .......#",
		"z= 52  ....BB..",
		"z= 62  SSSSSSSSSSSSSSSS",
		"z= 63  ~~~~~~~~~~~B~~~~",
		"bld-1",
		"空闲1x1示例:",
		"空闲2x2示例:",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("map ASCII missing %q:\n%s", want, stdout)
		}
	}

	// JSON mode verifies structured overlay counts.
	code, stdout, stderr = runCLI(t, srv.URL, "", "map", "--chunk", "chunk_3_3", "--json")
	if code != 0 {
		t.Fatalf("map --json failed (%d): %s", code, stderr)
	}
	var view chunkMapView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("decode map json: %v\n%s", err, stdout)
	}
	// bld-1 is 2x1 (2 tiles) + bld-2 is 1x1 (1 tile) => 3 building tiles; 2 roads; 3 hills; 15 free water tiles.
	if view.Stats.BuildingTiles != 3 || view.Stats.RoadTiles != 2 || view.Stats.HillTiles != 3 || view.Stats.FreeWater != 15 {
		t.Fatalf("unexpected map stats: %+v", view.Stats)
	}
	if view.Stats.FreeLand != 256-3-2-3-15 || view.Stats.Free2x2Slots == 0 {
		t.Fatalf("unexpected free land / 2x2 stats: %+v", view.Stats)
	}
}

func TestWorldBuy(t *testing.T) {
	mock, srv := newMockTownServer(t)

	code, stdout, stderr := runCLI(t, srv.URL, "", "buy", "energia/torre_celular", "--x", "50", "--z", "51", "--rot", "5", "--label", "中区通信塔", "--json")
	if code != 0 {
		t.Fatalf("buy failed (%d): %s", code, stderr)
	}
	if mock.lastBuyReq == nil {
		t.Fatalf("expected buy request")
	}
	if mock.lastBuyReq.Version != 7 || mock.lastBuyReq.ModelID != "energia/torre_celular" || mock.lastBuyReq.X != 50 || mock.lastBuyReq.Z != 51 || mock.lastBuyReq.Rot != 1 || mock.lastBuyReq.Label != "中区通信塔" {
		t.Fatalf("unexpected buy payload: %+v", mock.lastBuyReq)
	}
	if !strings.HasPrefix(mock.lastBuyReq.OperationID, "cli-buy-") {
		t.Fatalf("expected auto-generated opId, got %q", mock.lastBuyReq.OperationID)
	}
	var res BuyResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("decode buy json: %v\n%s", err, stdout)
	}
	if res.Placement.ID != "bld-new" || res.State.Version != 8 {
		t.Fatalf("unexpected buy response: %+v", res)
	}

	// Missing --x / --z must return exit 2.
	code, _, stderr = runCLI(t, srv.URL, "", "buy", "energia/torre_celular", "--x", "50")
	if code != 2 || !strings.Contains(stderr, "--z") {
		t.Fatalf("expected exit 2 for missing --z, got (%d, %q)", code, stderr)
	}
}

func TestWorldRoadFromToAndCells(t *testing.T) {
	mock, srv := newMockTownServer(t)

	// Horizontal line with erase -> normalized to "clear".
	code, stdout, stderr := runCLI(t, srv.URL, "", "road", "--from", "50,55", "--to", "53,55", "--kind", "erase")
	if code != 0 {
		t.Fatalf("road --from --to failed (%d): %s", code, stderr)
	}
	if !strings.Contains(stdout, "已更新 4 格道路") {
		t.Fatalf("unexpected road output:\n%s", stdout)
	}
	if mock.lastRoadsReq == nil || mock.lastRoadsReq.Version != 7 || len(mock.lastRoadsReq.Cells) != 4 {
		t.Fatalf("unexpected road request: %+v", mock.lastRoadsReq)
	}
	for i, wantX := range []int{50, 51, 52, 53} {
		cell := mock.lastRoadsReq.Cells[i]
		if cell.X != wantX || cell.Z != 55 || cell.Kind != "clear" {
			t.Fatalf("cell[%d]=%+v, want (%d,55,clear)", i, cell, wantX)
		}
	}

	// Explicit --cells JSON array with asphalt -> normalized to "road".
	code, _, stderr = runCLI(t, srv.URL, "", "road", "--cells", `[{"x":56,"z":50,"kind":"asphalt"},{"x":56,"z":51,"kind":"bridge"}]`, "--json")
	if code != 0 {
		t.Fatalf("road --cells failed (%d): %s", code, stderr)
	}
	if len(mock.lastRoadsReq.Cells) != 2 || mock.lastRoadsReq.Cells[0].Kind != "road" || mock.lastRoadsReq.Cells[1].Kind != "bridge" || mock.lastRoadsReq.Version != 8 {
		t.Fatalf("unexpected cells payload: %+v", mock.lastRoadsReq)
	}

	// Reject combining --cells with --from/--to.
	code, _, _ = runCLI(t, srv.URL, "", "road", "--cells", `[{"x":50,"z":50,"kind":"road"}]`, "--from", "50,50", "--to", "51,50")
	if code != 2 {
		t.Fatalf("expected exit 2 when combining --cells and --from/--to, got %d", code)
	}
}

func TestWorldUnlock(t *testing.T) {
	mock, srv := newMockTownServer(t)

	code, stdout, stderr := runCLI(t, srv.URL, "", "unlock", "3_4")
	if code != 0 {
		t.Fatalf("unlock failed (%d): %s", code, stderr)
	}
	if mock.lastUnlockReq == nil || mock.lastUnlockReq.DistrictID != "chunk_3_4" || mock.lastUnlockReq.Version != 7 {
		t.Fatalf("unexpected unlock request: %+v", mock.lastUnlockReq)
	}
	if !strings.Contains(stdout, "已解锁片区 chunk_3_4") {
		t.Fatalf("unexpected unlock output:\n%s", stdout)
	}
}

func TestWorldProposeBlueprintsApproveRejectAndUndo(t *testing.T) {
	mock, srv := newMockTownServer(t)

	// 1. Propose
	ops := `[{"kind":"buy","modelId":"energia/compute_center","x":50,"z":50,"rot":0,"label":"算力中心"}]`
	code, stdout, stderr := runCLI(t, srv.URL, "", "propose", "--summary", "补齐算力基建", "--ops", ops)
	if code != 0 {
		t.Fatalf("propose failed (%d): %s", code, stderr)
	}
	if mock.lastProposeReq == nil || mock.lastProposeReq.Author != "ai-mayor" || mock.lastProposeReq.BaseVersion != 7 || len(mock.lastProposeReq.Ops) != 1 {
		t.Fatalf("unexpected propose req: %+v", mock.lastProposeReq)
	}
	if !strings.Contains(stdout, "bp-new") || !strings.Contains(stdout, "补齐算力基建") {
		t.Fatalf("unexpected propose output:\n%s", stdout)
	}

	// 2. List blueprints
	code, stdout, stderr = runCLI(t, srv.URL, "", "blueprints")
	if code != 0 {
		t.Fatalf("blueprints failed (%d): %s", code, stderr)
	}
	if !strings.Contains(stdout, "bp-existing") || !strings.Contains(stdout, "bp-new") {
		t.Fatalf("blueprints output missing entries:\n%s", stdout)
	}

	// 3. Approve
	code, stdout, stderr = runCLI(t, srv.URL, "", "approve", "bp-new")
	if code != 0 {
		t.Fatalf("approve failed (%d): %s", code, stderr)
	}
	if mock.lastApproveID != "bp-new" || mock.lastApproveVer != 8 {
		t.Fatalf("unexpected approve call: id=%q ver=%d", mock.lastApproveID, mock.lastApproveVer)
	}
	if !strings.Contains(stdout, "已批准并执行蓝图 bp-new") {
		t.Fatalf("unexpected approve output:\n%s", stdout)
	}

	// 4. Reject
	code, stdout, stderr = runCLI(t, srv.URL, "", "reject", "bp-existing")
	if code != 0 {
		t.Fatalf("reject failed (%d): %s", code, stderr)
	}
	if mock.lastRejectID != "bp-existing" || mock.lastRejectVer != 9 {
		t.Fatalf("unexpected reject call: id=%q ver=%d", mock.lastRejectID, mock.lastRejectVer)
	}
	if !strings.Contains(stdout, "已驳回蓝图 bp-existing") {
		t.Fatalf("unexpected reject output:\n%s", stdout)
	}

	// 5. Undo
	code, stdout, stderr = runCLI(t, srv.URL, "", "undo")
	if code != 0 {
		t.Fatalf("undo failed (%d): %s", code, stderr)
	}
	if mock.lastUndoVer != 10 {
		t.Fatalf("unexpected undo version: %d", mock.lastUndoVer)
	}
	if !strings.Contains(stdout, "已回滚上一步操作") {
		t.Fatalf("unexpected undo output:\n%s", stdout)
	}
}

func TestWorldAPIErrorPropagationAndHelp(t *testing.T) {
	mock, srv := newMockTownServer(t)
	mock.nextErrorPath = "/api/town/buy"
	mock.nextErrorStatus = http.StatusConflict
	mock.nextErrorCode = "TILE_OCCUPIED"
	mock.nextErrorMessage = "tile is occupied by another building"

	code, stdout, _ := runCLI(t, srv.URL, "", "buy", "vegetacao/ipe_amarelo", "--x", "52", "--z", "52", "--json")
	if code != 1 {
		t.Fatalf("expected exit 1 on API conflict, got %d", code)
	}
	var errResp struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &errResp); err != nil {
		t.Fatalf("decode error json: %v\n%s", err, stdout)
	}
	if errResp.Error.Code != "TILE_OCCUPIED" {
		t.Fatalf("expected TILE_OCCUPIED, got %+v", errResp)
	}

	// Verify every help topic renders cleanly without touching the server.
	for _, topic := range []string{"", "state", "catalog", "map", "buy", "road", "unlock", "propose", "blueprints", "approve", "reject", "undo"} {
		var buf bytes.Buffer
		if !RenderHelp(topic, &buf) {
			t.Fatalf("RenderHelp(%q) returned false", topic)
		}
		if !strings.Contains(buf.String(), "\n用法\n") {
			t.Fatalf("help for %q missing 用法 section:\n%s", topic, buf.String())
		}
	}
}

func TestWorldBuySlotFlag(t *testing.T) {
	mock, srv := newMockTownServer(t)

	code, _, stderr := runCLI(t, srv.URL, "", "buy", "mobiliario/hidrante", "--x", "55", "--z", "50", "--slot", "2")
	if code != 0 {
		t.Fatalf("buy with --slot 2 failed (%d): %s", code, stderr)
	}
	if mock.lastBuyReq == nil || mock.lastBuyReq.Slot == nil || *mock.lastBuyReq.Slot != 2 {
		t.Fatalf("expected BuyRequest.Slot=2, got %+v", mock.lastBuyReq)
	}

	// Out-of-range slot rejected locally before hitting server.
	code, _, _ = runCLI(t, srv.URL, "", "buy", "mobiliario/hidrante", "--x", "55", "--z", "50", "--slot", "4")
	if code != 2 {
		t.Fatalf("expected exit 2 for --slot 4, got %d", code)
	}
}
