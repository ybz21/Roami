package town

import (
	"fmt"
	"net/http"
	"strings"
)

const maxBindingIDLen = 128

// BindDistrictRequest is the payload for PUT /api/town/bindings/districts/:districtId.
// An empty projectId unbinds the district while preserving all buildings inside it.
type BindDistrictRequest struct {
	Version   *int64 `json:"version"`
	ProjectID string `json:"projectId"`
}

// BindBuildingRequest is the payload for PUT /api/town/bindings/buildings/:buildingId.
// An empty targetId unbinds the building while preserving the building itself.
type BindBuildingRequest struct {
	Version    *int64 `json:"version"`
	TargetKind string `json:"targetKind"` // "project" | "swarm"
	TargetID   string `json:"targetId"`
}

// BindDistrict binds or unbinds an unlocked district to a Roami projectId strictly inside town-state.json.
func (s *Store) BindDistrict(districtID string, req BindDistrictRequest) (TownState, error) {
	if req.Version == nil {
		return TownState{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}
	districtID = strings.TrimSpace(districtID)
	if _, _, ok := ParseDistrictID(districtID); !ok {
		return TownState{}, apiErr(http.StatusBadRequest, "INVALID_DISTRICT", "invalid districtId format")
	}
	projectID := strings.TrimSpace(req.ProjectID)
	if len(projectID) > maxBindingIDLen {
		return TownState{}, apiErr(http.StatusBadRequest, "INVALID_PROJECT_ID", "projectId is too long")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, err
	}
	if *req.Version != pf.State.Version {
		return TownState{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", fmt.Sprintf("expected version %d, got %d", pf.State.Version, *req.Version))
	}
	if !unlockedSet(pf.State.UnlockedDistricts)[districtID] {
		return TownState{}, apiErr(http.StatusForbidden, "DISTRICT_LOCKED", "district is not unlocked")
	}
	if pf.State.DistrictBindings == nil {
		pf.State.DistrictBindings = map[string]string{}
	}
	if projectID == "" {
		delete(pf.State.DistrictBindings, districtID)
	} else {
		pf.State.DistrictBindings[districtID] = projectID
	}

	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	pf.Undo = nil

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, err
	}
	return exportState(pf), nil
}

// BindBuilding binds or unbinds a placed building to a Roami project or swarm strictly inside town-state.json.
func (s *Store) BindBuilding(buildingID string, req BindBuildingRequest) (TownState, error) {
	if req.Version == nil {
		return TownState{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}
	buildingID = strings.TrimSpace(buildingID)
	if buildingID == "" {
		return TownState{}, apiErr(http.StatusBadRequest, "INVALID_BUILDING_ID", "buildingId is required")
	}
	targetKind := strings.ToLower(strings.TrimSpace(req.TargetKind))
	targetID := strings.TrimSpace(req.TargetID)
	if targetID != "" {
		if targetKind != "project" && targetKind != "swarm" {
			return TownState{}, apiErr(http.StatusBadRequest, "INVALID_TARGET_KIND", "targetKind must be project or swarm")
		}
		if len(targetID) > maxBindingIDLen {
			return TownState{}, apiErr(http.StatusBadRequest, "INVALID_TARGET_ID", "targetId is too long")
		}
	} else if targetKind != "" && targetKind != "project" && targetKind != "swarm" {
		return TownState{}, apiErr(http.StatusBadRequest, "INVALID_TARGET_KIND", "targetKind must be project or swarm")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, err
	}
	if *req.Version != pf.State.Version {
		return TownState{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", fmt.Sprintf("expected version %d, got %d", pf.State.Version, *req.Version))
	}
	if findPlacement(pf.State.Placements, buildingID) < 0 {
		return TownState{}, apiErr(http.StatusNotFound, "BUILDING_NOT_FOUND", "placed building not found")
	}
	if pf.State.BuildingBindings == nil {
		pf.State.BuildingBindings = map[string]string{}
	}
	if targetID == "" {
		delete(pf.State.BuildingBindings, buildingID)
	} else {
		pf.State.BuildingBindings[buildingID] = targetKind + ":" + targetID
	}

	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	pf.Undo = nil

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, err
	}
	return exportState(pf), nil
}
