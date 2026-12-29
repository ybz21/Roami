package town

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestDistrictAndBuildingBindingsOptimisticLockAndPreserveBuildings(t *testing.T) {
	r, store, dataDir := setupTestRouter(t, nil)

	st, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	// Place a building inside starter district chunk_3_3 first.
	x, z := findFreeStarterTile(t, st, store.World())
	wb := doJSON(t, r, http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "op-bind-buy-1",
		"version":     st.Version,
		"modelId":     "residencial/casa_simples",
		"x":           x,
		"z":           z,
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
	if err := json.Unmarshal(wb.Body.Bytes(), &buyResp); err != nil {
		t.Fatalf("decode buy: %v", err)
	}
	bld := buyResp.Data.Placement
	ver := buyResp.Data.State.Version

	// 1. Bind unlocked district chunk_3_3 to project "proj-alpha".
	wd := doJSON(t, r, http.MethodPut, "/api/town/bindings/districts/chunk_3_3", map[string]any{
		"version":   ver,
		"projectId": "proj-alpha",
	})
	if wd.Code != http.StatusOK {
		t.Fatalf("PUT /bindings/districts/chunk_3_3 = %d: %s", wd.Code, wd.Body.String())
	}
	var stateResp struct {
		Data TownState `json:"data"`
	}
	if err := json.Unmarshal(wd.Body.Bytes(), &stateResp); err != nil {
		t.Fatalf("decode district bind: %v", err)
	}
	if stateResp.Data.DistrictBindings["chunk_3_3"] != "proj-alpha" {
		t.Fatalf("DistrictBindings = %+v", stateResp.Data.DistrictBindings)
	}
	staleVer := ver
	ver = stateResp.Data.Version

	// 2. Stale version on district bind -> 409 VERSION_CONFLICT.
	if wConflict := doJSON(t, r, http.MethodPut, "/api/town/bindings/districts/chunk_3_3", map[string]any{
		"version":   staleVer,
		"projectId": "proj-beta",
	}); wConflict.Code != http.StatusConflict {
		t.Fatalf("stale district bind = %d, want 409", wConflict.Code)
	}

	// 3. Locked district -> 403 DISTRICT_LOCKED.
	if wLocked := doJSON(t, r, http.MethodPut, "/api/town/bindings/districts/chunk_3_4", map[string]any{
		"version":   ver,
		"projectId": "proj-alpha",
	}); wLocked.Code != http.StatusForbidden {
		t.Fatalf("locked district bind = %d, want 403", wLocked.Code)
	}

	// 4. Bind placed building to project, then re-bind to swarm.
	wbBind := doJSON(t, r, http.MethodPut, "/api/town/bindings/buildings/"+bld.ID, map[string]any{
		"version":    ver,
		"targetKind": "project",
		"targetId":   "proj-alpha",
	})
	if wbBind.Code != http.StatusOK {
		t.Fatalf("PUT /bindings/buildings (project) = %d: %s", wbBind.Code, wbBind.Body.String())
	}
	var stateResp2 struct {
		Data TownState `json:"data"`
	}
	_ = json.Unmarshal(wbBind.Body.Bytes(), &stateResp2)
	if stateResp2.Data.BuildingBindings[bld.ID] != "project:proj-alpha" {
		t.Fatalf("BuildingBindings = %+v", stateResp2.Data.BuildingBindings)
	}
	ver = stateResp2.Data.Version

	wbSwarm := doJSON(t, r, http.MethodPut, "/api/town/bindings/buildings/"+bld.ID, map[string]any{
		"version":    ver,
		"targetKind": "swarm",
		"targetId":   "swarm-9",
	})
	if wbSwarm.Code != http.StatusOK {
		t.Fatalf("PUT /bindings/buildings (swarm) = %d: %s", wbSwarm.Code, wbSwarm.Body.String())
	}
	var stateResp3 struct {
		Data TownState `json:"data"`
	}
	_ = json.Unmarshal(wbSwarm.Body.Bytes(), &stateResp3)
	if stateResp3.Data.BuildingBindings[bld.ID] != "swarm:swarm-9" {
		t.Fatalf("BuildingBindings after swarm = %+v", stateResp3.Data.BuildingBindings)
	}
	ver = stateResp3.Data.Version

	// 5. Invalid targetKind -> 400, unknown building -> 404, stale version -> 409.
	if wBadKind := doJSON(t, r, http.MethodPut, "/api/town/bindings/buildings/"+bld.ID, map[string]any{
		"version":    ver,
		"targetKind": "invalid",
		"targetId":   "x",
	}); wBadKind.Code != http.StatusBadRequest {
		t.Fatalf("invalid targetKind = %d, want 400", wBadKind.Code)
	}
	if wNotFound := doJSON(t, r, http.MethodPut, "/api/town/bindings/buildings/bld-missing", map[string]any{
		"version":    ver,
		"targetKind": "project",
		"targetId":   "proj-alpha",
	}); wNotFound.Code != http.StatusNotFound {
		t.Fatalf("missing building = %d, want 404", wNotFound.Code)
	}
	if wStale := doJSON(t, r, http.MethodPut, "/api/town/bindings/buildings/"+bld.ID, map[string]any{
		"version":    staleVer,
		"targetKind": "project",
		"targetId":   "proj-alpha",
	}); wStale.Code != http.StatusConflict {
		t.Fatalf("stale building bind = %d, want 409", wStale.Code)
	}

	// 6. Unbind district (simulating archived/deleted project) and unbind building:
	// all placed buildings MUST be preserved.
	wuDist := doJSON(t, r, http.MethodPut, "/api/town/bindings/districts/chunk_3_3", map[string]any{
		"version":   ver,
		"projectId": "",
	})
	if wuDist.Code != http.StatusOK {
		t.Fatalf("unbind district = %d: %s", wuDist.Code, wuDist.Body.String())
	}
	var unbindDistResp struct {
		Data TownState `json:"data"`
	}
	_ = json.Unmarshal(wuDist.Body.Bytes(), &unbindDistResp)
	ver = unbindDistResp.Data.Version
	if _, exists := unbindDistResp.Data.DistrictBindings["chunk_3_3"]; exists {
		t.Fatalf("expected district binding removed")
	}
	hasBld := func(list []BuildingInstance) bool {
		for _, p := range list {
			if p.ID == bld.ID {
				return true
			}
		}
		return false
	}
	if !hasBld(unbindDistResp.Data.Placements) {
		t.Fatalf("unbinding district must preserve placed buildings, got %+v", unbindDistResp.Data.Placements)
	}

	wuBld := doJSON(t, r, http.MethodPut, "/api/town/bindings/buildings/"+bld.ID, map[string]any{
		"version":  ver,
		"targetId": "",
	})
	if wuBld.Code != http.StatusOK {
		t.Fatalf("unbind building = %d: %s", wuBld.Code, wuBld.Body.String())
	}
	var unbindBldResp struct {
		Data TownState `json:"data"`
	}
	_ = json.Unmarshal(wuBld.Body.Bytes(), &unbindBldResp)
	if _, exists := unbindBldResp.Data.BuildingBindings[bld.ID]; exists {
		t.Fatalf("expected building binding removed")
	}
	if !hasBld(unbindBldResp.Data.Placements) {
		t.Fatalf("unbinding building must preserve placed building, got %+v", unbindBldResp.Data.Placements)
	}

	// 7. Reload store from disk to verify persistence.
	reloaded, err := NewStore(dataDir).Snapshot()
	if err != nil {
		t.Fatalf("reloaded Snapshot: %v", err)
	}
	if len(reloaded.DistrictBindings) != 0 || len(reloaded.BuildingBindings) != 0 || !hasBld(reloaded.Placements) {
		t.Fatalf("unexpected reloaded state: %+v", reloaded)
	}
}
