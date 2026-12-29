package town

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultBlueprintTTL  = 24 * time.Hour
	MaxBlueprintTTL      = 7 * 24 * time.Hour
	MaxPendingBlueprints = 10
	MaxBlueprintOps      = 64
	MaxAuditLogEntries   = 200

	HeaderTownRole  = "X-Roami-Town-Role"
	TownRolePlanner = "planner"

	BlueprintOpMove  = "move"
	BlueprintOpStash = "stash"
	BlueprintOpBuy   = "buy"
)

// SubmitBlueprintRequest is the payload for POST /api/town/blueprints.
type SubmitBlueprintRequest struct {
	Author      string        `json:"author,omitempty"`
	Summary     string        `json:"summary,omitempty"`
	BaseVersion int64         `json:"baseVersion,omitempty"`
	TTLSeconds  int64         `json:"ttlSeconds,omitempty"`
	Ops         []BlueprintOp `json:"ops"`
}

// ApproveBlueprintRequest is the payload for POST /api/town/blueprints/:id/approve.
type ApproveBlueprintRequest struct {
	Version *int64 `json:"version"`
}

// RejectBlueprintRequest is the payload for POST /api/town/blueprints/:id/reject.
type RejectBlueprintRequest struct {
	Version *int64 `json:"version"`
}

// SubmitBlueprint validates a multi-op proposal, prunes expired slots, enforces the 10-slot cap,
// rejects any op targeting a locked building, and stores the pending blueprint.
func (s *Store) SubmitBlueprint(req SubmitBlueprintRequest) (TownState, TownBlueprint, error) {
	if len(req.Ops) == 0 {
		return TownState{}, TownBlueprint{}, apiErr(http.StatusBadRequest, "EMPTY_OPS", "blueprint must contain at least one op")
	}
	if len(req.Ops) > MaxBlueprintOps {
		return TownState{}, TownBlueprint{}, apiErr(http.StatusBadRequest, "TOO_MANY_OPS", fmt.Sprintf("at most %d ops per blueprint", MaxBlueprintOps))
	}
	if req.TTLSeconds < 0 || req.TTLSeconds > int64(MaxBlueprintTTL/time.Second) {
		return TownState{}, TownBlueprint{}, apiErr(http.StatusBadRequest, "INVALID_TTL", "ttlSeconds must be within [0, 604800]")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, TownBlueprint{}, err
	}

	now := s.now().Unix()
	normalizedOps := make([]BlueprintOp, len(req.Ops))
	for i, op := range req.Ops {
		normalizedOps[i] = BlueprintOp{
			Kind:       strings.ToLower(strings.TrimSpace(op.Kind)),
			BuildingID: strings.TrimSpace(op.BuildingID),
			ModelID:    strings.TrimSpace(op.ModelID),
			X:          op.X,
			Z:          op.Z,
			Rot:        normalizeRot(op.Rot),
			Label:      SanitizeTelemetryText(op.Label),
		}
	}

	_, creditsCost, computeCost, _, err := simulateBlueprintOps(s.world, s.catalog, pf.State, normalizedOps, now, false)
	if err != nil {
		return TownState{}, TownBlueprint{}, err
	}

	ttlSec := int64(DefaultBlueprintTTL / time.Second)
	if req.TTLSeconds > 0 {
		ttlSec = req.TTLSeconds
	}
	baseVer := req.BaseVersion
	if baseVer <= 0 {
		baseVer = pf.State.Version
	}
	author := SanitizeTelemetryText(req.Author)
	if author == "" {
		author = "agent-planner"
	}

	bp := TownBlueprint{
		ID:               newBlueprintID(),
		Author:           author,
		Summary:          SanitizeTelemetryText(req.Summary),
		BaseVersion:      baseVer,
		CreatedAt:        now,
		ExpiresAt:        now + ttlSec,
		Ops:              normalizedOps,
		EstimatedCredits: creditsCost,
		EstimatedCompute: computeCost,
	}

	// Auto-clean expired pending blueprints before enforcing the 10-slot cap.
	active := pruneExpiredBlueprints(pf.State.PendingBlueprints, now)
	active = append(active, bp)
	if len(active) > MaxPendingBlueprints {
		active = active[len(active)-MaxPendingBlueprints:]
	}

	prevVer := pf.State.Version
	pf.State.PendingBlueprints = active
	pf.State.Version++
	pf.State.UpdatedAt = now
	// Submitting a proposal does not alter placed buildings or balance, so keep any active Undo valid.
	if pf.Undo != nil && pf.Undo.ValidForVersion == prevVer {
		pf.Undo.ValidForVersion = pf.State.Version
	}

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, TownBlueprint{}, err
	}
	return exportState(pf), bp, nil
}

// ApproveBlueprint fully re-validates a pending blueprint against the latest TownState,
// captures an Undo snapshot, atomically applies all ops, and writes an immutable audit log entry.
// Stale preconditions (expired, version mismatch, insufficient balance, occupied tile, locked building) return 409.
func (s *Store) ApproveBlueprint(id string, version *int64) (TownState, TownBlueprint, BlueprintAuditEntry, error) {
	if version == nil {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, apiErr(http.StatusBadRequest, "MISSING_BLUEPRINT_ID", "blueprint id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, err
	}
	if *version != pf.State.Version {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", fmt.Sprintf("expected version %d, got %d", pf.State.Version, *version))
	}

	idx := findBlueprint(pf.State.PendingBlueprints, id)
	if idx < 0 {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, apiErr(http.StatusNotFound, "BLUEPRINT_NOT_FOUND", "blueprint not found")
	}
	bp := pf.State.PendingBlueprints[idx]
	now := s.now().Unix()
	if bp.ExpiresAt <= now {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, apiErr(http.StatusConflict, "BLUEPRINT_EXPIRED", "blueprint has expired")
	}

	snap := captureUndoSnapshot(pf.State)
	next, creditsCost, computeCost, totalXP, err := simulateBlueprintOps(s.world, s.catalog, pf.State, bp.Ops, now, true)
	if err != nil {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, err
	}

	if next.Balance.Credits < creditsCost {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, apiErr(http.StatusConflict, "INSUFFICIENT_CREDITS", fmt.Sprintf("blueprint requires %d credits, have %d", creditsCost, next.Balance.Credits))
	}
	if next.Balance.Compute < computeCost {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, apiErr(http.StatusConflict, "INSUFFICIENT_COMPUTE", fmt.Sprintf("blueprint requires %d compute, have %d", computeCost, next.Balance.Compute))
	}

	beforeVer := pf.State.Version
	next.Balance.Credits -= creditsCost
	next.Balance.Compute -= computeCost
	next.CityXP += totalXP
	next.CityLevel = LevelForXP(next.CityXP)

	// Remove the approved blueprint and prune any other expired blueprints.
	remaining := make([]TownBlueprint, 0, len(next.PendingBlueprints))
	for i, cand := range next.PendingBlueprints {
		if i == idx || cand.ExpiresAt <= now {
			continue
		}
		remaining = append(remaining, cand)
	}
	next.PendingBlueprints = remaining
	next.Version++
	next.UpdatedAt = now
	snap.ValidForVersion = next.Version

	auditEntry := BlueprintAuditEntry{
		ID:            newAuditID(),
		BlueprintID:   bp.ID,
		Action:        "approved",
		Author:        bp.Author,
		Summary:       bp.Summary,
		OpsCount:      len(bp.Ops),
		CreditsSpent:  creditsCost,
		ComputeSpent:  computeCost,
		BeforeVersion: beforeVer,
		AfterVersion:  next.Version,
		At:            now,
	}

	pf.State = next
	pf.Undo = &snap
	pf.AuditLog = appendAuditLog(pf.AuditLog, auditEntry)

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, TownBlueprint{}, BlueprintAuditEntry{}, err
	}
	s.appendAuditJSONLLocked(auditEntry)
	return exportState(pf), bp, auditEntry, nil
}

// RejectBlueprint removes a pending blueprint and records the rejection in the audit log.
func (s *Store) RejectBlueprint(id string, version *int64) (TownState, BlueprintAuditEntry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return TownState{}, BlueprintAuditEntry{}, apiErr(http.StatusBadRequest, "MISSING_BLUEPRINT_ID", "blueprint id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, BlueprintAuditEntry{}, err
	}
	if version != nil && *version != pf.State.Version {
		return TownState{}, BlueprintAuditEntry{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", fmt.Sprintf("expected version %d, got %d", pf.State.Version, *version))
	}

	idx := findBlueprint(pf.State.PendingBlueprints, id)
	if idx < 0 {
		return TownState{}, BlueprintAuditEntry{}, apiErr(http.StatusNotFound, "BLUEPRINT_NOT_FOUND", "blueprint not found")
	}
	bp := pf.State.PendingBlueprints[idx]
	now := s.now().Unix()
	beforeVer := pf.State.Version

	pf.State.PendingBlueprints = append(pf.State.PendingBlueprints[:idx], pf.State.PendingBlueprints[idx+1:]...)
	pf.State.Version++
	pf.State.UpdatedAt = now
	// Rejecting a pending blueprint does not mutate city layout; preserve active Undo snapshot.
	if pf.Undo != nil && pf.Undo.ValidForVersion == beforeVer {
		pf.Undo.ValidForVersion = pf.State.Version
	}

	auditEntry := BlueprintAuditEntry{
		ID:            newAuditID(),
		BlueprintID:   bp.ID,
		Action:        "rejected",
		Author:        bp.Author,
		Summary:       bp.Summary,
		OpsCount:      len(bp.Ops),
		BeforeVersion: beforeVer,
		AfterVersion:  pf.State.Version,
		At:            now,
	}
	pf.AuditLog = appendAuditLog(pf.AuditLog, auditEntry)

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, BlueprintAuditEntry{}, err
	}
	s.appendAuditJSONLLocked(auditEntry)
	return exportState(pf), auditEntry, nil
}

// AuditLog returns a read-only copy of persisted blueprint approval/rejection audit records.
func (s *Store) AuditLog() ([]BlueprintAuditEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	return append([]BlueprintAuditEntry{}, pf.AuditLog...), nil
}

// simulateBlueprintOps validates and executes stash -> move -> buy ops on a cloned TownState.
// When isApprove is true, state-drift conflicts (locked/missing target, occupied tile, level lock)
// are returned as HTTP 409 Conflict; when false (proposal submission), standard 400/403/404 codes apply.
func simulateBlueprintOps(
	world *WorldTerrain,
	cat *Catalog,
	baseState TownState,
	ops []BlueprintOp,
	nowUnix int64,
	isApprove bool,
) (TownState, int, int, int, error) {
	next := cloneState(baseState)

	var stashes []BlueprintOp
	var moves []BlueprintOp
	var buys []BlueprintOp
	touchedIDs := make(map[string]bool)

	for _, op := range ops {
		switch op.Kind {
		case BlueprintOpStash:
			if op.BuildingID == "" {
				return TownState{}, 0, 0, 0, apiErr(http.StatusBadRequest, "MISSING_BUILDING_ID", "stash op requires buildingId")
			}
			if touchedIDs[op.BuildingID] {
				return TownState{}, 0, 0, 0, apiErr(http.StatusBadRequest, "DUPLICATE_OP_TARGET", "duplicate op targeting building "+op.BuildingID)
			}
			touchedIDs[op.BuildingID] = true
			stashes = append(stashes, op)
		case BlueprintOpMove:
			if op.BuildingID == "" {
				return TownState{}, 0, 0, 0, apiErr(http.StatusBadRequest, "MISSING_BUILDING_ID", "move op requires buildingId")
			}
			if touchedIDs[op.BuildingID] {
				return TownState{}, 0, 0, 0, apiErr(http.StatusBadRequest, "DUPLICATE_OP_TARGET", "duplicate op targeting building "+op.BuildingID)
			}
			touchedIDs[op.BuildingID] = true
			moves = append(moves, op)
		case BlueprintOpBuy:
			if op.ModelID == "" {
				return TownState{}, 0, 0, 0, apiErr(http.StatusBadRequest, "MISSING_MODEL_ID", "buy op requires modelId")
			}
			buys = append(buys, op)
		default:
			return TownState{}, 0, 0, 0, apiErr(http.StatusBadRequest, "INVALID_OP_KIND", "unsupported op kind: "+op.Kind)
		}
	}

	// 1. Apply stashes first so freed tiles become available for subsequent moves and buys.
	for _, op := range stashes {
		idx := findPlacement(next.Placements, op.BuildingID)
		if idx < 0 {
			if isApprove {
				return TownState{}, 0, 0, 0, apiErr(http.StatusConflict, "BLUEPRINT_STALE_TARGET", "stash target no longer exists: "+op.BuildingID)
			}
			return TownState{}, 0, 0, 0, apiErr(http.StatusNotFound, "PLACEMENT_NOT_FOUND", "stash target not found: "+op.BuildingID)
		}
		b := next.Placements[idx]
		if b.Locked {
			if isApprove {
				return TownState{}, 0, 0, 0, apiErr(http.StatusConflict, "BLUEPRINT_LOCKED_CONFLICT", "cannot stash locked building: "+op.BuildingID)
			}
			return TownState{}, 0, 0, 0, apiErr(http.StatusForbidden, "LOCKED", "blueprint cannot touch locked building: "+op.BuildingID)
		}
		next.Placements = append(next.Placements[:idx], next.Placements[idx+1:]...)
		next.Inventory = append(next.Inventory, StashedBuilding{
			ID:              b.ID,
			ModelID:         b.ModelID,
			Tier:            b.Tier,
			InvestedCredits: b.InvestedCredits,
			Label:           b.Label,
			BuiltAt:         b.BuiltAt,
		})
	}

	// 2. Lift all moving buildings off the grid so simultaneous swaps and freed-tile buys succeed.
	moveOpsByID := make(map[string]BlueprintOp, len(moves))
	for _, op := range moves {
		idx := findPlacement(next.Placements, op.BuildingID)
		if idx < 0 {
			if isApprove {
				return TownState{}, 0, 0, 0, apiErr(http.StatusConflict, "BLUEPRINT_STALE_TARGET", "move target no longer exists: "+op.BuildingID)
			}
			return TownState{}, 0, 0, 0, apiErr(http.StatusNotFound, "PLACEMENT_NOT_FOUND", "move target not found: "+op.BuildingID)
		}
		if next.Placements[idx].Locked {
			if isApprove {
				return TownState{}, 0, 0, 0, apiErr(http.StatusConflict, "BLUEPRINT_LOCKED_CONFLICT", "cannot move locked building: "+op.BuildingID)
			}
			return TownState{}, 0, 0, 0, apiErr(http.StatusForbidden, "LOCKED", "blueprint cannot touch locked building: "+op.BuildingID)
		}
		moveOpsByID[op.BuildingID] = op
	}

	stationary := make([]BuildingInstance, 0, len(next.Placements)+len(buys))
	moving := make([]BuildingInstance, 0, len(moves))
	for _, b := range next.Placements {
		if _, isMoving := moveOpsByID[b.ID]; isMoving {
			moving = append(moving, b)
		} else {
			stationary = append(stationary, b)
		}
	}

	unlocked := unlockedSet(next.UnlockedDistricts)
	roads := roadMap(next.Roads)
	occupied := occupancyMap(stationary)

	for i := range moving {
		b := moving[i]
		mv := moveOpsByID[b.ID]
		item, ok := cat.ByID(b.ModelID)
		if !ok {
			return TownState{}, 0, 0, 0, apiErr(http.StatusConflict, "UNKNOWN_MODEL", "model missing from catalog: "+b.ModelID)
		}
		rot := normalizeRot(mv.Rot)
		if err := ValidatePlacement(world, item, mv.X, mv.Z, rot, unlocked, roads, occupied, ""); err != nil {
			return TownState{}, 0, 0, 0, mapBlueprintPlacementErr(err, isApprove)
		}
		ew, eh := EffectiveFootprint(item.W, item.H, rot)
		b.X, b.Z, b.Rot, b.W, b.H = mv.X, mv.Z, rot, ew, eh
		markOccupied(occupied, b)
		stationary = append(stationary, b)
	}

	// 3. Validate and construct new buildings from buy ops on the updated occupancy grid.
	totalCredits := 0
	totalCompute := 0
	totalXP := 0
	for _, op := range buys {
		item, ok := cat.ByID(op.ModelID)
		if !ok {
			if isApprove {
				return TownState{}, 0, 0, 0, apiErr(http.StatusConflict, "UNKNOWN_MODEL", "model not found in catalog: "+op.ModelID)
			}
			return TownState{}, 0, 0, 0, apiErr(http.StatusBadRequest, "UNKNOWN_MODEL", "model not found in catalog: "+op.ModelID)
		}
		if next.CityLevel < item.UnlockLv {
			if isApprove {
				return TownState{}, 0, 0, 0, apiErr(http.StatusConflict, "LEVEL_LOCKED", fmt.Sprintf("model %s requires city level %d", item.ModelID, item.UnlockLv))
			}
			return TownState{}, 0, 0, 0, apiErr(http.StatusForbidden, "LEVEL_LOCKED", fmt.Sprintf("model %s requires city level %d", item.ModelID, item.UnlockLv))
		}
		rot := normalizeRot(op.Rot)
		if err := ValidatePlacement(world, item, op.X, op.Z, rot, unlocked, roads, occupied, ""); err != nil {
			return TownState{}, 0, 0, 0, mapBlueprintPlacementErr(err, isApprove)
		}
		ew, eh := EffectiveFootprint(item.W, item.H, rot)
		inst := BuildingInstance{
			ID:              newBuildingID(),
			X:               op.X,
			Z:               op.Z,
			W:               ew,
			H:               eh,
			ModelID:         item.ModelID,
			Tier:            1,
			Rot:             rot,
			Locked:          false,
			InvestedCredits: item.Credits,
			Label:           SanitizeTelemetryText(op.Label),
			BuiltAt:         nowUnix,
		}
		markOccupied(occupied, inst)
		stationary = append(stationary, inst)
		totalCredits += item.Credits
		totalCompute += item.Compute
		totalXP += item.XP
	}

	next.Placements = stationary
	return next, totalCredits, totalCompute, totalXP, nil
}

func mapBlueprintPlacementErr(err error, isApprove bool) *APIError {
	mapped := mapTerrainErr(err)
	if !isApprove {
		return mapped
	}
	// On approval re-validation, any placement drift (occupied, road, locked district, terrain) is a 409 Conflict.
	switch {
	case errors.Is(err, ErrTileOccupied):
		return apiErr(http.StatusConflict, ErrTileOccupied.Error(), "target tile is now occupied")
	case errors.Is(err, ErrRoadOccupied):
		return apiErr(http.StatusConflict, ErrRoadOccupied.Error(), "target tile is now occupied by a road")
	default:
		return apiErr(http.StatusConflict, mapped.Code, mapped.Message)
	}
}

func pruneExpiredBlueprints(list []TownBlueprint, nowUnix int64) []TownBlueprint {
	out := make([]TownBlueprint, 0, len(list))
	for _, bp := range list {
		if bp.ExpiresAt > nowUnix {
			out = append(out, bp)
		}
	}
	return out
}

func findBlueprint(list []TownBlueprint, id string) int {
	for i := range list {
		if list[i].ID == id {
			return i
		}
	}
	return -1
}

func appendAuditLog(log []BlueprintAuditEntry, entry BlueprintAuditEntry) []BlueprintAuditEntry {
	log = append(log, entry)
	if len(log) > MaxAuditLogEntries {
		log = log[len(log)-MaxAuditLogEntries:]
	}
	return log
}

func (s *Store) appendAuditJSONLLocked(entry BlueprintAuditEntry) {
	if s.auditLogPath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.auditLogPath), 0o755)
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(s.auditLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}

func newBlueprintID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "bp-" + hex.EncodeToString(b[:])
}

func newAuditID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "aud-" + hex.EncodeToString(b[:])
}
