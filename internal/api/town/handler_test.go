package town

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func setupTestRouter(t *testing.T, src ActivitySource) (*gin.Engine, *Store, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	store := NewStore(dataDir)
	r := gin.New()
	NewHandler(store, src, dataDir).Mount(r.Group("/api"))
	return r, store, dataDir
}

func doJSON(t *testing.T, r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func findFreeStarterTile(t *testing.T, st TownState, w *WorldTerrain) (int, int) {
	t.Helper()
	roads := roadMap(st.Roads)
	occ := occupancyMap(st.Placements)
	sx0, sz0 := StarterChunkX*ChunkSize, StarterChunkZ*ChunkSize
	for z := sz0; z < sz0+ChunkSize; z++ {
		for x := sx0; x < sx0+ChunkSize; x++ {
			key := [2]int{x, z}
			if _, hasRoad := roads[key]; hasRoad {
				continue
			}
			if _, hasOcc := occ[key]; hasOcc {
				continue
			}
			cell, _ := w.At(x, z)
			if cell.Terrain == TerrainGrass && cell.Elevation == ElevationFlat {
				return x, z
			}
		}
	}
	t.Fatalf("no free grass tile in starter chunk")
	return 0, 0
}

func TestGetStateIsPureReadOnlyAndCatalogTerrainEndpoints(t *testing.T) {
	r, _, dataDir := setupTestRouter(t, nil)

	w := doJSON(t, r, http.MethodGet, "/api/town/state", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /state status = %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("ETag") != `"v1"` {
		t.Fatalf("ETag = %q, want \"v1\"", w.Header().Get("ETag"))
	}
	// Verify zero write side effects on GET /state.
	if _, err := os.Stat(filepath.Join(dataDir, "town", "town-state.json")); !os.IsNotExist(err) {
		t.Fatalf("GET /state must not create town-state.json")
	}

	// GET /catalog
	wc := doJSON(t, r, http.MethodGet, "/api/town/catalog", nil)
	if wc.Code != http.StatusOK {
		t.Fatalf("GET /catalog status = %d", wc.Code)
	}
	var catResp struct {
		Data Catalog `json:"data"`
	}
	if err := json.Unmarshal(wc.Body.Bytes(), &catResp); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if len(catResp.Data.Items) != 208 || catResp.Data.TotalCategories != 18 {
		t.Fatalf("catalog counts = %d/%d", len(catResp.Data.Items), catResp.Data.TotalCategories)
	}

	// GET /chunks/3/3/terrain
	wt := doJSON(t, r, http.MethodGet, "/api/town/chunks/3/3/terrain", nil)
	if wt.Code != http.StatusOK {
		t.Fatalf("GET /chunks/3/3/terrain status = %d", wt.Code)
	}
	if !strings.Contains(wt.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("Cache-Control = %q, want immutable", wt.Header().Get("Cache-Control"))
	}

	// Invalid chunk coordinates
	if bad := doJSON(t, r, http.MethodGet, "/api/town/chunks/8/0/terrain", nil); bad.Code != http.StatusBadRequest {
		t.Fatalf("bad chunk status = %d, want 400", bad.Code)
	}
}

func TestBuyIdempotencyConflictPatchStashInventoryLayoutRoadsDistrictUndo(t *testing.T) {
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.Local)
	src := &fakeActivitySource{
		commits: []CommitFact{{OID: "abc123", At: now.Unix()}},
		aiCounts: map[string]int{
			now.Format("2006-01-02"): 10, // +60 credits from AI dialogues
		},
	}
	r, store, dataDir := setupTestRouter(t, src)
	store.now = func() time.Time { return now }

	// 1. Settle first to get +12 commit credits + 60 AI dialogue credits = +72 credits (0 compute).
	ws := doJSON(t, r, http.MethodPost, "/api/town/settle", nil)
	if ws.Code != http.StatusOK {
		t.Fatalf("POST /settle = %d: %s", ws.Code, ws.Body.String())
	}
	st, _ := store.Snapshot()
	if st.Balance.Credits != 372 || st.Balance.Compute != 0 {
		t.Fatalf("balance after settle = %+v", st.Balance)
	}

	// 2. Buy a house with operationId + version.
	x1, z1 := findFreeStarterTile(t, st, store.World())
	v := st.Version
	wb := doJSON(t, r, http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "op-buy-1",
		"version":     v,
		"modelId":     "residencial/casa_simples",
		"x":           x1,
		"z":           z1,
		"rot":         0,
	})
	if wb.Code != http.StatusOK {
		t.Fatalf("POST /buy = %d: %s", wb.Code, wb.Body.String())
	}
	var buyResp struct {
		Data struct {
			State     TownState        `json:"state"`
			Placement BuildingInstance `json:"placement"`
		} `json:"data"`
	}
	_ = json.Unmarshal(wb.Body.Bytes(), &buyResp)
	b1 := buyResp.Data.Placement
	if buyResp.Data.State.Balance.Credits != 342 {
		t.Fatalf("credits after buy = %d, want 342", buyResp.Data.State.Balance.Credits)
	}

	// 3. Replaying same operationId must be idempotent (no double charge).
	wbDup := doJSON(t, r, http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "op-buy-1",
		"version":     v,
		"modelId":     "residencial/casa_simples",
		"x":           x1,
		"z":           z1,
	})
	if wbDup.Code != http.StatusOK {
		t.Fatalf("idempotent replay = %d", wbDup.Code)
	}
	starterCount := len(StarterPlacements(store.World(), store.Catalog(), now.Unix()))
	st, _ = store.Snapshot()
	if len(st.Placements) != starterCount+1 || st.Balance.Credits != 342 {
		t.Fatalf("replay mutated state: placements=%d credits=%d", len(st.Placements), st.Balance.Credits)
	}

	// 4. Stale version must return 409 VERSION_CONFLICT.
	wbConflict := doJSON(t, r, http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "op-buy-conflict",
		"version":     v, // stale!
		"modelId":     "residencial/casa_simples",
		"x":           x1,
		"z":           z1,
	})
	if wbConflict.Code != http.StatusConflict {
		t.Fatalf("stale version status = %d, want 409", wbConflict.Code)
	}

	// 5. Undo after a subsequent settle MUST NOT roll back settledDays or settled income!
	src.commits = append(src.commits, CommitFact{OID: "def456", At: now.Unix()})
	if ws2 := doJSON(t, r, http.MethodPost, "/api/town/settle", nil); ws2.Code != http.StatusOK {
		t.Fatalf("second settle = %d", ws2.Code)
	}
	wu := doJSON(t, r, http.MethodPost, "/api/town/undo", nil)
	if wu.Code != http.StatusOK {
		t.Fatalf("POST /undo = %d: %s", wu.Code, wu.Body.String())
	}
	st, _ = store.Snapshot()
	if len(st.Placements) != starterCount {
		t.Fatalf("undo did not remove placement")
	}
	// Starter 300 + 2 commits (24) + 10 dialogues (60) = 384; the 30-credit buy was refunded while settled income stayed!
	if st.Balance.Credits != 384 {
		t.Fatalf("credits after undo = %d, want 384", st.Balance.Credits)
	}
	if len(st.SettledDays[now.Format("2006-01-02")].SettledCommits) != 2 {
		t.Fatalf("undo rolled back settledDays: %+v", st.SettledDays)
	}

	// 6. Buy two houses, test PATCH (upgrade Tier 2, lock/unlock), STASH, INVENTORY PLACE, LAYOUT APPLY.
	x2, z2 := findFreeStarterTile(t, st, store.World())
	wb2 := doJSON(t, r, http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "op-buy-2",
		"version":     st.Version,
		"modelId":     "residencial/casa_simples",
		"x":           x2,
		"z":           z2,
	})
	if wb2.Code != http.StatusOK {
		t.Fatalf("buy #2 = %d: %s", wb2.Code, wb2.Body.String())
	}
	st, _ = store.Snapshot()
	b1 = st.Placements[len(st.Placements)-1]

	// Upgrade to Tier 2 (costs 45 credits only; succeeds even with 0 wallet compute) and lock.
	wp := doJSON(t, r, http.MethodPatch, "/api/town/placements/"+b1.ID, map[string]any{
		"version": st.Version,
		"tier":    2,
		"locked":  true,
	})
	if wp.Code != http.StatusOK {
		t.Fatalf("PATCH upgrade+lock = %d: %s", wp.Code, wp.Body.String())
	}
	// Undo must now be expired (409) after manual PATCH.
	if wuExp := doJSON(t, r, http.MethodPost, "/api/town/undo", nil); wuExp.Code != http.StatusConflict {
		t.Fatalf("expired undo status = %d, want 409", wuExp.Code)
	}

	st, _ = store.Snapshot()
	// Locked building cannot be deleted or stashed (403).
	if wd := doJSON(t, r, http.MethodDelete, fmt.Sprintf("/api/town/placements/%s?version=%d", b1.ID, st.Version), nil); wd.Code != http.StatusForbidden {
		t.Fatalf("delete locked = %d, want 403", wd.Code)
	}
	if wst := doJSON(t, r, http.MethodPost, "/api/town/placements/"+b1.ID+"/stash", map[string]any{"version": st.Version}); wst.Code != http.StatusForbidden {
		t.Fatalf("stash locked = %d, want 403", wst.Code)
	}

	// Unlock, stash, then re-place for free keeping Tier 2 and investedCredits (30+45=75).
	if wun := doJSON(t, r, http.MethodPatch, "/api/town/placements/"+b1.ID, map[string]any{"version": st.Version, "locked": false}); wun.Code != http.StatusOK {
		t.Fatalf("unlock = %d", wun.Code)
	}
	st, _ = store.Snapshot()
	if wst := doJSON(t, r, http.MethodPost, "/api/town/placements/"+b1.ID+"/stash", map[string]any{"version": st.Version}); wst.Code != http.StatusOK {
		t.Fatalf("stash = %d: %s", wst.Code, wst.Body.String())
	}
	st, _ = store.Snapshot()
	if len(st.Placements) != starterCount || len(st.Inventory) != 1 || st.Inventory[0].Tier != 2 || st.Inventory[0].InvestedCredits != 75 {
		t.Fatalf("unexpected inventory after stash: %+v", st.Inventory)
	}

	// Free re-place via inventory/:id/place.
	creditsBefore := st.Balance.Credits
	x3, z3 := findFreeStarterTile(t, st, store.World())
	if wpl := doJSON(t, r, http.MethodPost, "/api/town/inventory/"+b1.ID+"/place", map[string]any{
		"version": st.Version, "x": x3, "z": z3, "rot": 1,
	}); wpl.Code != http.StatusOK {
		t.Fatalf("inventory place = %d: %s", wpl.Code, wpl.Body.String())
	}
	st, _ = store.Snapshot()
	if st.Balance.Credits != creditsBefore || len(st.Placements) != starterCount+1 || st.Placements[len(st.Placements)-1].Tier != 2 {
		t.Fatalf("inventory place did not preserve free placement/tier")
	}

	// Batch layout/apply: move building to another free tile atomically.
	x4, z4 := findFreeStarterTile(t, st, store.World())
	if wl := doJSON(t, r, http.MethodPost, "/api/town/layout/apply", map[string]any{
		"operationId": "op-layout-1",
		"version":     st.Version,
		"moves":       []map[string]any{{"id": b1.ID, "x": x4, "z": z4, "rot": 2}},
	}); wl.Code != http.StatusOK {
		t.Fatalf("layout/apply = %d: %s", wl.Code, wl.Body.String())
	}

	// Demolish unlocked Tier-2 building (investedCredits=75 -> refund floor(75/2) = 37).
	st, _ = store.Snapshot()
	creditsBeforeDel := st.Balance.Credits
	wd := doJSON(t, r, http.MethodDelete, "/api/town/placements/"+b1.ID, map[string]any{"version": st.Version})
	if wd.Code != http.StatusOK {
		t.Fatalf("DELETE placement = %d: %s", wd.Code, wd.Body.String())
	}
	st, _ = store.Snapshot()
	if st.Balance.Credits != creditsBeforeDel+37 {
		t.Fatalf("refund credits = %d, want %d", st.Balance.Credits-creditsBeforeDel, 37)
	}

	// PUT /roads: > 64 cells rejected; valid road cell costs 5 credits.
	tooMany := make([]RoadOp, 65)
	if wrBad := doJSON(t, r, http.MethodPut, "/api/town/roads", map[string]any{"version": st.Version, "cells": tooMany}); wrBad.Code != http.StatusBadRequest {
		t.Fatalf("roads > 64 status = %d, want 400", wrBad.Code)
	}
	rx, rz := findFreeStarterTile(t, st, store.World())
	creditsBeforeRoad := st.Balance.Credits
	if wr := doJSON(t, r, http.MethodPut, "/api/town/roads", map[string]any{
		"version": st.Version,
		"cells":   []RoadOp{{X: rx, Z: rz, Kind: RoadKindAsphalt}},
	}); wr.Code != http.StatusOK {
		t.Fatalf("PUT /roads = %d: %s", wr.Code, wr.Body.String())
	}
	st, _ = store.Snapshot()
	if st.Balance.Credits != creditsBeforeRoad-RoadCostAsphalt {
		t.Fatalf("road cost deduction wrong: %d -> %d", creditsBeforeRoad, st.Balance.Credits)
	}

	// POST /districts/unlock: non-adjacent rejected, adjacent chunk_3_4 unlocked for 100 credits.
	if wNonAdj := doJSON(t, r, http.MethodPost, "/api/town/districts/unlock", map[string]any{
		"version": st.Version, "districtId": "chunk_0_0",
	}); wNonAdj.Code != http.StatusBadRequest {
		t.Fatalf("non-adjacent unlock = %d, want 400", wNonAdj.Code)
	}
	creditsBeforeUnlock := st.Balance.Credits
	if wAdj := doJSON(t, r, http.MethodPost, "/api/town/districts/unlock", map[string]any{
		"version": st.Version, "districtId": "chunk_3_4",
	}); wAdj.Code != http.StatusOK {
		t.Fatalf("adjacent unlock = %d: %s", wAdj.Code, wAdj.Body.String())
	}
	st, _ = store.Snapshot()
	if st.Balance.Credits != creditsBeforeUnlock-100 || len(st.UnlockedDistricts) != 2 {
		t.Fatalf("unlock state unexpected: credits=%d districts=%v", st.Balance.Credits, st.UnlockedDistricts)
	}

	// Verify .bak backup recovery when primary JSON is corrupted.
	statePath := filepath.Join(dataDir, "town", "town-state.json")
	if err := os.WriteFile(statePath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("corrupt primary state: %v", err)
	}
	recovered, err := store.Snapshot()
	if err != nil || recovered.Version <= 1 {
		t.Fatalf("expected recovery from .bak, got version=%d err=%v", recovered.Version, err)
	}
}

func TestAssetsProxyWhitelistAndAntiTraversal(t *testing.T) {
	r, _, dataDir := setupTestRouter(t, nil)
	assetsDir := filepath.Join(dataDir, "town", "assets")
	if err := os.MkdirAll(filepath.Join(assetsDir, "models"), 0o755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "models", "casa.glb"), []byte("glTF"), 0o600); err != nil {
		t.Fatalf("write glb: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "secret.glb"), []byte("SECRET"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "models", "script.sh"), []byte("#!/bin/sh"), 0o600); err != nil {
		t.Fatalf("write sh: %v", err)
	}

	// Valid GLB served with immutable cache header.
	okResp := doJSON(t, r, http.MethodGet, "/api/town/assets/models/casa.glb", nil)
	if okResp.Code != http.StatusOK || okResp.Body.String() != "glTF" {
		t.Fatalf("valid asset = %d %q", okResp.Code, okResp.Body.String())
	}
	if !strings.Contains(okResp.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("asset Cache-Control = %q, want immutable", okResp.Header().Get("Cache-Control"))
	}

	// Path traversal blocked.
	for _, badPath := range []string{
		"/api/town/assets/../../secret.glb",
		"/api/town/assets/models/%2e%2e/%2e%2e/secret.glb",
		"/api/town/assets/models/script.sh",
	} {
		resp := doJSON(t, r, http.MethodGet, badPath, nil)
		if resp.Code == http.StatusOK {
			t.Fatalf("expected %s to be blocked, got 200", badPath)
		}
	}
}
