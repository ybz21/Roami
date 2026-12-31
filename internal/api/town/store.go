package town

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	CurrentSchemaVersion = 1
	maxAppliedOps        = 256
	maxRoadBatchCells    = 64
)

// TownBalance holds the player's spendable and milestone resources.
type TownBalance struct {
	Credits    int `json:"credits"`
	Compute    int `json:"compute"`
	Reputation int `json:"reputation"`
}

// RoadCell represents one paved road or bridge tile.
type RoadCell struct {
	X    int    `json:"x"`
	Z    int    `json:"z"`
	Kind string `json:"kind"` // "road" | "bridge"
}

// BuildingInstance is a placed building on the 128x128 grid.
type BuildingInstance struct {
	ID              string `json:"id"`
	X               int    `json:"x"`
	Z               int    `json:"z"`
	W               int    `json:"w"`
	H               int    `json:"h"`
	ModelID         string `json:"modelId"`
	Tier            int    `json:"tier"`
	Rot             int    `json:"rot"`
	Slot            *int   `json:"slot,omitempty"`
	Locked          bool   `json:"locked"`
	InvestedCredits int    `json:"investedCredits"`
	Label           string `json:"label,omitempty"`
	BuiltAt         int64  `json:"builtAt"`
}

// StashedBuilding is a building temporarily stored in the city inventory without penalty.
type StashedBuilding struct {
	ID              string `json:"id"`
	ModelID         string `json:"modelId"`
	Tier            int    `json:"tier"`
	InvestedCredits int    `json:"investedCredits"`
	Label           string `json:"label,omitempty"`
	BuiltAt         int64  `json:"builtAt"`
}

// BlueprintOp describes one atomic operation inside an agent blueprint proposal.
// Supported kinds: "move" (lossless relocate/rotate), "stash" (move to inventory), "buy" (new building).
type BlueprintOp struct {
	Kind       string `json:"kind"`
	BuildingID string `json:"buildingId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	X          int    `json:"x,omitempty"`
	Z          int    `json:"z,omitempty"`
	Rot        int    `json:"rot,omitempty"`
	Slot       *int   `json:"slot,omitempty"`
	Label      string `json:"label,omitempty"`
}

// TownBlueprint represents a pending multi-op layout proposal submitted by an agent planner.
type TownBlueprint struct {
	ID               string        `json:"id"`
	Author           string        `json:"author,omitempty"`
	Summary          string        `json:"summary,omitempty"`
	BaseVersion      int64         `json:"baseVersion"`
	CreatedAt        int64         `json:"createdAt"`
	ExpiresAt        int64         `json:"expiresAt"`
	Ops              []BlueprintOp `json:"ops"`
	EstimatedCredits int           `json:"estimatedCredits"`
	EstimatedCompute int           `json:"estimatedCompute"`
}

// BlueprintAuditEntry records an immutable audit event when a blueprint is approved or rejected.
type BlueprintAuditEntry struct {
	ID            string `json:"id"`
	BlueprintID   string `json:"blueprintId"`
	Action        string `json:"action"` // "approved" | "rejected"
	Author        string `json:"author,omitempty"`
	Summary       string `json:"summary,omitempty"`
	OpsCount      int    `json:"opsCount"`
	CreditsSpent  int    `json:"creditsSpent"`
	ComputeSpent  int    `json:"computeSpent"`
	BeforeVersion int64  `json:"beforeVersion"`
	AfterVersion  int64  `json:"afterVersion"`
	At            int64  `json:"at"`
}

// TownState is the canonical persisted state returned by GET /api/town/state.
type TownState struct {
	SchemaVersion     int                 `json:"schemaVersion"`
	Version           int64               `json:"version"`
	Seed              int64               `json:"seed"`
	MapSize           int                 `json:"mapSize"`
	ChunkSize         int                 `json:"chunkSize"`
	BaselineDay       string              `json:"baselineDay"`
	CityLevel         int                 `json:"cityLevel"`
	CityXP            int                 `json:"cityXp"`
	UnlockedDistricts []string            `json:"unlockedDistricts"`
	Balance           TownBalance         `json:"balance"`
	SettledDays       map[string]DayQuota `json:"settledDays"`
	Roads             []RoadCell          `json:"roads"`
	Placements        []BuildingInstance  `json:"placements"`
	Inventory         []StashedBuilding   `json:"inventory"`
	DistrictBindings  map[string]string   `json:"districtBindings"`
	BuildingBindings  map[string]string   `json:"buildingBindings"`
	PendingBlueprints []TownBlueprint     `json:"pendingBlueprints"`
	VisitingConfig    VisitingConfig      `json:"visitingConfig"`
	CanUndo           bool                `json:"canUndo"`
	UpdatedAt         int64               `json:"updatedAt"`
}

// UndoSnapshot stores the pre-mutation state for 1-step Undo.
// SettledDays is intentionally excluded; income settled after the snapshot is preserved via deltas.
type UndoSnapshot struct {
	ValidForVersion        int64              `json:"validForVersion"`
	Balance                TownBalance        `json:"balance"`
	SettledCreditsDelta    int                `json:"settledCreditsDelta,omitempty"`
	SettledComputeDelta    int                `json:"settledComputeDelta,omitempty"`
	SettledReputationDelta int                `json:"settledReputationDelta,omitempty"`
	CityLevel              int                `json:"cityLevel"`
	CityXP                 int                `json:"cityXp"`
	UnlockedDistricts      []string           `json:"unlockedDistricts"`
	Roads                  []RoadCell         `json:"roads"`
	Placements             []BuildingInstance `json:"placements"`
	Inventory              []StashedBuilding  `json:"inventory"`
	BuildingBindings       map[string]string  `json:"buildingBindings,omitempty"`
}

type persistedFile struct {
	State      TownState             `json:"state"`
	Undo       *UndoSnapshot         `json:"undo,omitempty"`
	AppliedOps []string              `json:"appliedOps,omitempty"`
	AuditLog   []BlueprintAuditEntry `json:"auditLog,omitempty"`
}

// APIError is a structured domain error mapped directly to HTTP status + JSON body.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

func apiErr(status int, code, msg string) *APIError {
	return &APIError{Status: status, Code: code, Message: msg}
}

// BuyRequest is the payload for POST /api/town/buy.
type BuyRequest struct {
	OperationID string `json:"operationId"`
	Version     *int64 `json:"version"`
	ModelID     string `json:"modelId"`
	X           int    `json:"x"`
	Z           int    `json:"z"`
	Rot         int    `json:"rot"`
	Slot        *int   `json:"slot,omitempty"`
	Label       string `json:"label,omitempty"`
}

// PatchPlacementRequest is the payload for PATCH /api/town/placements/:id.
type PatchPlacementRequest struct {
	Version *int64  `json:"version"`
	X       *int    `json:"x,omitempty"`
	Z       *int    `json:"z,omitempty"`
	Rot     *int    `json:"rot,omitempty"`
	Slot    *int    `json:"slot,omitempty"`
	Locked  *bool   `json:"locked,omitempty"`
	Tier    *int    `json:"tier,omitempty"`
	Label   *string `json:"label,omitempty"`
}

// PlaceInventoryRequest is the payload for POST /api/town/inventory/:id/place.
type PlaceInventoryRequest struct {
	Version *int64 `json:"version"`
	X       int    `json:"x"`
	Z       int    `json:"z"`
	Rot     int    `json:"rot"`
	Slot    *int   `json:"slot,omitempty"`
}

// LayoutMoveOp moves/rotates an existing placed building in layout/apply.
type LayoutMoveOp struct {
	ID   string `json:"id"`
	X    int    `json:"x"`
	Z    int    `json:"z"`
	Rot  int    `json:"rot"`
	Slot *int   `json:"slot,omitempty"`
}

// LayoutPlaceOp places a stashed inventory building in layout/apply.
type LayoutPlaceOp struct {
	ID   string `json:"id"`
	X    int    `json:"x"`
	Z    int    `json:"z"`
	Rot  int    `json:"rot"`
	Slot *int   `json:"slot,omitempty"`
}

// LayoutApplyRequest is the payload for POST /api/town/layout/apply.
type LayoutApplyRequest struct {
	OperationID string          `json:"operationId"`
	Version     *int64          `json:"version"`
	Stashes     []string        `json:"stashes,omitempty"`
	Moves       []LayoutMoveOp  `json:"moves,omitempty"`
	Places      []LayoutPlaceOp `json:"places,omitempty"`
}

// RoadOp is one cell edit in PUT /api/town/roads.
type RoadOp struct {
	X    int    `json:"x"`
	Z    int    `json:"z"`
	Kind string `json:"kind"` // "road" | "bridge" | "clear"
}

// RoadsRequest is the payload for PUT /api/town/roads.
type RoadsRequest struct {
	Version *int64   `json:"version"`
	Cells   []RoadOp `json:"cells"`
}

// UnlockDistrictRequest is the payload for POST /api/town/districts/unlock.
type UnlockDistrictRequest struct {
	Version    *int64 `json:"version"`
	DistrictID string `json:"districtId"`
}

// Store owns atomic JSON persistence, optimistic locking, idempotency, and Undo snapshots.
type Store struct {
	mu           sync.Mutex
	filePath     string
	bakPath      string
	auditLogPath string
	world        *WorldTerrain
	catalog      *Catalog
	now          func() time.Time
}

// NewStore creates a town Store persisting under <dataDir>/town/town-state.json.
func NewStore(dataDir string) *Store {
	cat, _ := DefaultCatalog()
	townDir := filepath.Join(dataDir, "town")
	return &Store{
		filePath:     filepath.Join(townDir, "town-state.json"),
		bakPath:      filepath.Join(townDir, "town-state.json.bak"),
		auditLogPath: filepath.Join(townDir, "blueprint-audit.jsonl"),
		world:        GenerateWorld(DefaultSeed),
		catalog:      cat,
		now:          time.Now,
	}
}

// World returns the authoritative deterministic world terrain.
func (s *Store) World() *WorldTerrain {
	return s.world
}

// Catalog returns the embedded 209-model catalog.
func (s *Store) Catalog() *Catalog {
	return s.catalog
}

// Snapshot returns the current TownState without any write side effects.
func (s *Store) Snapshot() (TownState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, err
	}
	out := cloneState(pf.State)
	out.CanUndo = pf.Undo != nil && pf.Undo.ValidForVersion == pf.State.Version
	return out, nil
}

// Settle runs incremental activity settlement and persists only if state changed.
func (s *Store) Settle(ctx context.Context, src ActivitySource) (SettleResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pf, exists, err := s.loadWithExistsLocked()
	if err != nil {
		return SettleResult{}, err
	}
	now := s.now()
	res, changed := SettleState(ctx, &pf.State, src, now)
	if !exists || changed {
		if changed {
			pf.State.Version++
		}
		pf.State.UpdatedAt = now.Unix()
		if pf.Undo != nil {
			// Preserve newly settled income and keep the Undo snapshot valid across settlement.
			pf.Undo.ValidForVersion = pf.State.Version
			pf.Undo.SettledCreditsDelta += res.CreditsAdded
			pf.Undo.SettledComputeDelta += res.ComputeAdded
			pf.Undo.SettledReputationDelta += res.ReputationAdded
		}
		if err := s.saveLocked(pf); err != nil {
			return SettleResult{}, err
		}
	}
	res.Version = pf.State.Version
	return res, nil
}

// Buy validates and places a new building from the catalog.
func (s *Store) Buy(req BuyRequest) (TownState, BuildingInstance, error) {
	if strings.TrimSpace(req.OperationID) == "" {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "MISSING_OPERATION_ID", "operationId is required")
	}
	if req.Version == nil {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, BuildingInstance{}, err
	}
	if hasAppliedOp(pf.AppliedOps, req.OperationID) {
		var last BuildingInstance
		if len(pf.State.Placements) > 0 {
			last = pf.State.Placements[len(pf.State.Placements)-1]
		}
		return exportState(pf), last, nil
	}
	if *req.Version != pf.State.Version {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", fmt.Sprintf("expected version %d, got %d", pf.State.Version, *req.Version))
	}

	item, ok := s.catalog.ByID(req.ModelID)
	if !ok {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "UNKNOWN_MODEL", "model not found in catalog")
	}
	if pf.State.CityLevel < item.UnlockLv {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusForbidden, "LEVEL_LOCKED", fmt.Sprintf("requires city level %d", item.UnlockLv))
	}
	if pf.State.Balance.Credits < item.Credits {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "INSUFFICIENT_CREDITS", "not enough credits")
	}

	rot := normalizeRot(req.Rot)
	unlocked := unlockedSet(pf.State.UnlockedDistricts)
	roads := roadMap(pf.State.Roads)
	idx := NewPlacementIndex(pf.State.Placements)
	resolvedSlot, err := ValidatePlacementWithSlots(s.world, item, req.X, req.Z, rot, req.Slot, unlocked, roads, idx, "")
	if err != nil {
		return TownState{}, BuildingInstance{}, mapTerrainErr(err)
	}

	snap := captureUndoSnapshot(pf.State)
	ew, eh := EffectiveFootprint(item.W, item.H, rot)
	now := s.now().Unix()
	inst := BuildingInstance{
		ID:              newBuildingID(),
		X:               req.X,
		Z:               req.Z,
		W:               ew,
		H:               eh,
		ModelID:         item.ModelID,
		Tier:            1,
		Rot:             rot,
		Slot:            resolvedSlot,
		Locked:          false,
		InvestedCredits: item.Credits,
		Label:           strings.TrimSpace(req.Label),
		BuiltAt:         now,
	}

	pf.State.Balance.Credits -= item.Credits
	pf.State.CityXP += item.XP
	pf.State.CityLevel = LevelForXP(pf.State.CityXP)
	pf.State.Placements = append(pf.State.Placements, inst)
	pf.State.Version++
	pf.State.UpdatedAt = now
	snap.ValidForVersion = pf.State.Version
	pf.Undo = &snap
	pf.AppliedOps = appendAppliedOp(pf.AppliedOps, req.OperationID)

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, BuildingInstance{}, err
	}
	return exportState(pf), inst, nil
}

// PatchPlacement moves, rotates, locks/unlocks, labels, or upgrades an existing placement.
func (s *Store) PatchPlacement(id string, req PatchPlacementRequest) (TownState, BuildingInstance, error) {
	if req.Version == nil {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, BuildingInstance{}, err
	}
	if *req.Version != pf.State.Version {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", "version mismatch")
	}

	idx := -1
	for i := range pf.State.Placements {
		if pf.State.Placements[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusNotFound, "PLACEMENT_NOT_FOUND", "building not found")
	}

	b := pf.State.Placements[idx]
	mutatingGeomOrTier := req.X != nil || req.Z != nil || req.Rot != nil || req.Slot != nil || req.Tier != nil
	if b.Locked && mutatingGeomOrTier {
		// Allow unlocking in a separate call; block structural edits while locked.
		if req.Locked == nil || *req.Locked {
			return TownState{}, BuildingInstance{}, apiErr(http.StatusForbidden, "LOCKED", "building is locked")
		}
	}

	item, ok := s.catalog.ByID(b.ModelID)
	if !ok {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusInternalServerError, "UNKNOWN_MODEL", "model missing from catalog")
	}

	nextX, nextZ, nextRot := b.X, b.Z, b.Rot
	if req.X != nil {
		nextX = *req.X
	}
	if req.Z != nil {
		nextZ = *req.Z
	}
	if req.Rot != nil {
		nextRot = normalizeRot(*req.Rot)
	}
	slotChanged := req.Slot != nil && (b.Slot == nil || *req.Slot != *b.Slot)
	if nextX != b.X || nextZ != b.Z || nextRot != b.Rot || slotChanged || (req.Slot != nil && !IsPropModel(b.ModelID)) {
		unlocked := unlockedSet(pf.State.UnlockedDistricts)
		roads := roadMap(pf.State.Roads)
		pidx := NewPlacementIndex(pf.State.Placements)
		requestedSlot := req.Slot
		if requestedSlot == nil && IsPropModel(b.ModelID) && nextX == b.X && nextZ == b.Z {
			requestedSlot = intPtr(EffectivePropSlot(b.Slot))
		}
		resolvedSlot, err := ValidatePlacementWithSlots(s.world, item, nextX, nextZ, nextRot, requestedSlot, unlocked, roads, pidx, b.ID)
		if err != nil {
			return TownState{}, BuildingInstance{}, mapTerrainErr(err)
		}
		ew, eh := EffectiveFootprint(item.W, item.H, nextRot)
		b.X, b.Z, b.Rot, b.W, b.H, b.Slot = nextX, nextZ, nextRot, ew, eh, resolvedSlot
	}

	if req.Tier != nil {
		targetTier := *req.Tier
		if targetTier < 2 || targetTier > 3 || targetTier != b.Tier+1 {
			return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "INVALID_TIER", "tier can only upgrade sequentially (1->2->3)")
		}
		cost, ok := tierUpgradeCost(item, targetTier)
		if !ok {
			return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "INVALID_TIER", "unsupported target tier")
		}
		if pf.State.Balance.Credits < cost.Credits {
			return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "INSUFFICIENT_CREDITS", "not enough credits to upgrade")
		}
		pf.State.Balance.Credits -= cost.Credits
		b.Tier = targetTier
		b.InvestedCredits += cost.Credits
		bonusXP := int(math.Round(float64(item.XP) * 0.25))
		if bonusXP < 1 && item.XP > 0 {
			bonusXP = 1
		}
		pf.State.CityXP += bonusXP
		pf.State.CityLevel = LevelForXP(pf.State.CityXP)
	}

	if req.Locked != nil {
		b.Locked = *req.Locked
	}
	if req.Label != nil {
		b.Label = strings.TrimSpace(*req.Label)
	}

	pf.State.Placements[idx] = b
	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	// Manual non-snapshot mutation invalidates any prior Undo snapshot.
	pf.Undo = nil

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, BuildingInstance{}, err
	}
	return exportState(pf), b, nil
}

// DeletePlacement demolishes an unlocked building and refunds floor(0.5 * investedCredits).
func (s *Store) DeletePlacement(id string, version *int64) (TownState, int, error) {
	if version == nil {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, 0, err
	}
	if *version != pf.State.Version {
		return TownState{}, 0, apiErr(http.StatusConflict, "VERSION_CONFLICT", "version mismatch")
	}

	idx := -1
	for i := range pf.State.Placements {
		if pf.State.Placements[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return TownState{}, 0, apiErr(http.StatusNotFound, "PLACEMENT_NOT_FOUND", "building not found")
	}
	b := pf.State.Placements[idx]
	if b.Locked {
		return TownState{}, 0, apiErr(http.StatusForbidden, "LOCKED", "locked building cannot be demolished")
	}

	snap := captureUndoSnapshot(pf.State)
	refund := b.InvestedCredits / 2
	pf.State.Balance.Credits += refund
	pf.State.Placements = append(pf.State.Placements[:idx], pf.State.Placements[idx+1:]...)
	delete(pf.State.BuildingBindings, b.ID)
	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	snap.ValidForVersion = pf.State.Version
	pf.Undo = &snap

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, 0, err
	}
	return exportState(pf), refund, nil
}

// StashPlacement moves an unlocked building into the city inventory with zero loss.
func (s *Store) StashPlacement(id string, version *int64) (TownState, StashedBuilding, error) {
	if version == nil {
		return TownState{}, StashedBuilding{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, StashedBuilding{}, err
	}
	if *version != pf.State.Version {
		return TownState{}, StashedBuilding{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", "version mismatch")
	}

	idx := -1
	for i := range pf.State.Placements {
		if pf.State.Placements[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return TownState{}, StashedBuilding{}, apiErr(http.StatusNotFound, "PLACEMENT_NOT_FOUND", "building not found")
	}
	b := pf.State.Placements[idx]
	if b.Locked {
		return TownState{}, StashedBuilding{}, apiErr(http.StatusForbidden, "LOCKED", "locked building cannot be stashed")
	}

	stashed := StashedBuilding{
		ID:              b.ID,
		ModelID:         b.ModelID,
		Tier:            b.Tier,
		InvestedCredits: b.InvestedCredits,
		Label:           b.Label,
		BuiltAt:         b.BuiltAt,
	}
	pf.State.Placements = append(pf.State.Placements[:idx], pf.State.Placements[idx+1:]...)
	pf.State.Inventory = append(pf.State.Inventory, stashed)
	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	pf.Undo = nil

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, StashedBuilding{}, err
	}
	return exportState(pf), stashed, nil
}

// PlaceInventory re-places a stashed building onto the map for free.
func (s *Store) PlaceInventory(id string, req PlaceInventoryRequest) (TownState, BuildingInstance, error) {
	if req.Version == nil {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, BuildingInstance{}, err
	}
	if *req.Version != pf.State.Version {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", "version mismatch")
	}

	idx := -1
	for i := range pf.State.Inventory {
		if pf.State.Inventory[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusNotFound, "INVENTORY_NOT_FOUND", "stashed building not found")
	}
	st := pf.State.Inventory[idx]
	item, ok := s.catalog.ByID(st.ModelID)
	if !ok {
		return TownState{}, BuildingInstance{}, apiErr(http.StatusInternalServerError, "UNKNOWN_MODEL", "model missing from catalog")
	}

	rot := normalizeRot(req.Rot)
	unlocked := unlockedSet(pf.State.UnlockedDistricts)
	roads := roadMap(pf.State.Roads)
	pidx := NewPlacementIndex(pf.State.Placements)
	resolvedSlot, err := ValidatePlacementWithSlots(s.world, item, req.X, req.Z, rot, req.Slot, unlocked, roads, pidx, "")
	if err != nil {
		return TownState{}, BuildingInstance{}, mapTerrainErr(err)
	}

	ew, eh := EffectiveFootprint(item.W, item.H, rot)
	placed := BuildingInstance{
		ID:              st.ID,
		X:               req.X,
		Z:               req.Z,
		W:               ew,
		H:               eh,
		ModelID:         st.ModelID,
		Tier:            st.Tier,
		Rot:             rot,
		Slot:            resolvedSlot,
		Locked:          false,
		InvestedCredits: st.InvestedCredits,
		Label:           st.Label,
		BuiltAt:         st.BuiltAt,
	}
	pf.State.Inventory = append(pf.State.Inventory[:idx], pf.State.Inventory[idx+1:]...)
	pf.State.Placements = append(pf.State.Placements, placed)
	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	pf.Undo = nil

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, BuildingInstance{}, err
	}
	return exportState(pf), placed, nil
}

// ApplyLayout atomically validates and commits batch stashes, moves, and inventory placements.
func (s *Store) ApplyLayout(req LayoutApplyRequest) (TownState, error) {
	if strings.TrimSpace(req.OperationID) == "" {
		return TownState{}, apiErr(http.StatusBadRequest, "MISSING_OPERATION_ID", "operationId is required")
	}
	if req.Version == nil {
		return TownState{}, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, err
	}
	if hasAppliedOp(pf.AppliedOps, req.OperationID) {
		out := cloneState(pf.State)
		out.CanUndo = pf.Undo != nil && pf.Undo.ValidForVersion == pf.State.Version
		return out, nil
	}
	if *req.Version != pf.State.Version {
		return TownState{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", "version mismatch")
	}

	snap := captureUndoSnapshot(pf.State)
	next := cloneState(pf.State)

	// 1. Process stashes first so freed space is available to subsequent moves/places.
	for _, id := range req.Stashes {
		idx := findPlacement(next.Placements, id)
		if idx < 0 {
			return TownState{}, apiErr(http.StatusNotFound, "PLACEMENT_NOT_FOUND", "stash target not found: "+id)
		}
		b := next.Placements[idx]
		if b.Locked {
			return TownState{}, apiErr(http.StatusForbidden, "LOCKED", "cannot stash locked building: "+id)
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

	// 2. Apply moves (supporting simultaneous swaps by removing all moving buildings before re-validating).
	moveIDs := make(map[string]LayoutMoveOp, len(req.Moves))
	for _, mv := range req.Moves {
		if _, dup := moveIDs[mv.ID]; dup {
			return TownState{}, apiErr(http.StatusBadRequest, "DUPLICATE_MOVE", "duplicate move id: "+mv.ID)
		}
		idx := findPlacement(next.Placements, mv.ID)
		if idx < 0 {
			return TownState{}, apiErr(http.StatusNotFound, "PLACEMENT_NOT_FOUND", "move target not found: "+mv.ID)
		}
		if next.Placements[idx].Locked {
			return TownState{}, apiErr(http.StatusForbidden, "LOCKED", "cannot move locked building: "+mv.ID)
		}
		moveIDs[mv.ID] = mv
	}

	// Separate stationary placements from moving placements so swaps validate cleanly.
	stationary := make([]BuildingInstance, 0, len(next.Placements))
	moving := make([]BuildingInstance, 0, len(req.Moves))
	for _, b := range next.Placements {
		if _, isMoving := moveIDs[b.ID]; isMoving {
			moving = append(moving, b)
		} else {
			stationary = append(stationary, b)
		}
	}

	unlocked := unlockedSet(next.UnlockedDistricts)
	roads := roadMap(next.Roads)
	pidx := NewPlacementIndex(stationary)

	for i := range moving {
		b := moving[i]
		mv := moveIDs[b.ID]
		item, ok := s.catalog.ByID(b.ModelID)
		if !ok {
			return TownState{}, apiErr(http.StatusInternalServerError, "UNKNOWN_MODEL", "model missing: "+b.ModelID)
		}
		rot := normalizeRot(mv.Rot)
		requestedSlot := mv.Slot
		if requestedSlot == nil && IsPropModel(b.ModelID) && mv.X == b.X && mv.Z == b.Z {
			requestedSlot = intPtr(EffectivePropSlot(b.Slot))
		}
		resolvedSlot, err := ValidatePlacementWithSlots(s.world, item, mv.X, mv.Z, rot, requestedSlot, unlocked, roads, pidx, "")
		if err != nil {
			return TownState{}, mapTerrainErr(err)
		}
		ew, eh := EffectiveFootprint(item.W, item.H, rot)
		b.X, b.Z, b.Rot, b.W, b.H, b.Slot = mv.X, mv.Z, rot, ew, eh, resolvedSlot
		pidx.Add(b)
		stationary = append(stationary, b)
	}

	// 3. Apply places from inventory.
	for _, pl := range req.Places {
		idx := findInventory(next.Inventory, pl.ID)
		if idx < 0 {
			return TownState{}, apiErr(http.StatusNotFound, "INVENTORY_NOT_FOUND", "inventory item not found: "+pl.ID)
		}
		st := next.Inventory[idx]
		item, ok := s.catalog.ByID(st.ModelID)
		if !ok {
			return TownState{}, apiErr(http.StatusInternalServerError, "UNKNOWN_MODEL", "model missing: "+st.ModelID)
		}
		rot := normalizeRot(pl.Rot)
		resolvedSlot, err := ValidatePlacementWithSlots(s.world, item, pl.X, pl.Z, rot, pl.Slot, unlocked, roads, pidx, "")
		if err != nil {
			return TownState{}, mapTerrainErr(err)
		}
		ew, eh := EffectiveFootprint(item.W, item.H, rot)
		placed := BuildingInstance{
			ID:              st.ID,
			X:               pl.X,
			Z:               pl.Z,
			W:               ew,
			H:               eh,
			ModelID:         st.ModelID,
			Tier:            st.Tier,
			Rot:             rot,
			Slot:            resolvedSlot,
			Locked:          false,
			InvestedCredits: st.InvestedCredits,
			Label:           st.Label,
			BuiltAt:         st.BuiltAt,
		}
		pidx.Add(placed)
		stationary = append(stationary, placed)
		next.Inventory = append(next.Inventory[:idx], next.Inventory[idx+1:]...)
	}

	next.Placements = stationary
	next.Version++
	next.UpdatedAt = s.now().Unix()
	snap.ValidForVersion = next.Version

	pf.State = next
	pf.Undo = &snap
	pf.AppliedOps = appendAppliedOp(pf.AppliedOps, req.OperationID)

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, err
	}
	out := cloneState(pf.State)
	out.CanUndo = pf.Undo != nil && pf.Undo.ValidForVersion == pf.State.Version
	return out, nil
}

// UpdateRoads batch-lays or clears up to 64 road/bridge tiles.
func (s *Store) UpdateRoads(req RoadsRequest) (TownState, int, error) {
	if req.Version == nil {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}
	if len(req.Cells) == 0 {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "EMPTY_CELLS", "cells must not be empty")
	}
	if len(req.Cells) > maxRoadBatchCells {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "TOO_MANY_CELLS", fmt.Sprintf("at most %d road cells per request", maxRoadBatchCells))
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, 0, err
	}
	if *req.Version != pf.State.Version {
		return TownState{}, 0, apiErr(http.StatusConflict, "VERSION_CONFLICT", "version mismatch")
	}

	unlocked := unlockedSet(pf.State.UnlockedDistricts)
	occupied := nonPropOccupancyMap(pf.State.Placements)
	roads := roadMap(pf.State.Roads)

	totalCost := 0
	for _, op := range req.Cells {
		kind := normalizeRoadKind(op.Kind)
		if err := ValidateRoadCell(s.world, op.X, op.Z, kind, unlocked, occupied); err != nil {
			return TownState{}, 0, mapTerrainErr(err)
		}
		key := [2]int{op.X, op.Z}
		existing, has := roads[key]
		if kind == RoadKindClear {
			delete(roads, key)
			continue
		}
		if has && existing.Kind == kind {
			continue
		}
		if kind == RoadKindBridge {
			totalCost += RoadCostBridge
		} else if kind == RoadKindDirt {
			totalCost += RoadCostDirt
		} else {
			totalCost += RoadCostAsphalt
		}
		roads[key] = RoadCell{X: op.X, Z: op.Z, Kind: kind}
	}

	if pf.State.Balance.Credits < totalCost {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "INSUFFICIENT_CREDITS", "not enough credits for roads")
	}

	pf.State.Balance.Credits -= totalCost
	pf.State.Roads = roadsSlice(roads)
	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	pf.Undo = nil

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, 0, err
	}
	return exportState(pf), totalCost, nil
}

// UnlockDistrict purchases an adjacent 16x16 district at exponential land cost.
func (s *Store) UnlockDistrict(req UnlockDistrictRequest) (TownState, int, error) {
	if req.Version == nil {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "MISSING_VERSION", "version is required")
	}
	cx, cz, ok := ParseDistrictID(req.DistrictID)
	if !ok {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "INVALID_DISTRICT", "invalid districtId")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, 0, err
	}
	if *req.Version != pf.State.Version {
		return TownState{}, 0, apiErr(http.StatusConflict, "VERSION_CONFLICT", "version mismatch")
	}

	unlocked := unlockedSet(pf.State.UnlockedDistricts)
	if unlocked[req.DistrictID] {
		return TownState{}, 0, apiErr(http.StatusConflict, "ALREADY_UNLOCKED", "district is already unlocked")
	}

	adjacent := false
	for _, off := range [4][2]int{{0, -1}, {1, 0}, {0, 1}, {-1, 0}} {
		nx, nz := cx+off[0], cz+off[1]
		if nx >= 0 && nx < ChunksPerAxis && nz >= 0 && nz < ChunksPerAxis {
			if unlocked[DistrictID(nx, nz)] {
				adjacent = true
				break
			}
		}
	}
	if !adjacent {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "DISTRICT_NOT_ADJACENT", "district must be adjacent to an unlocked district")
	}

	cost := DistrictUnlockCost(len(pf.State.UnlockedDistricts) + 1)
	if pf.State.Balance.Credits < cost {
		return TownState{}, 0, apiErr(http.StatusBadRequest, "INSUFFICIENT_CREDITS", "not enough credits to unlock district")
	}

	pf.State.Balance.Credits -= cost
	pf.State.UnlockedDistricts = append(pf.State.UnlockedDistricts, req.DistrictID)
	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	pf.Undo = nil

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, 0, err
	}
	return exportState(pf), cost, nil
}

// Undo restores the previous layout/balance snapshot without rolling back SettledDays.
func (s *Store) Undo(version *int64) (TownState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownState{}, err
	}
	if version != nil && *version != pf.State.Version {
		return TownState{}, apiErr(http.StatusConflict, "VERSION_CONFLICT", "version mismatch")
	}
	if pf.Undo == nil || pf.Undo.ValidForVersion != pf.State.Version {
		return TownState{}, apiErr(http.StatusConflict, "UNDO_EXPIRED", "no valid undo snapshot available")
	}

	snap := pf.Undo
	// Restore layout and pre-operation balance, while preserving all income settled after the snapshot.
	pf.State.Balance = TownBalance{
		Credits:    snap.Balance.Credits + snap.SettledCreditsDelta,
		Compute:    snap.Balance.Compute + snap.SettledComputeDelta,
		Reputation: snap.Balance.Reputation + snap.SettledReputationDelta,
	}
	pf.State.CityLevel = snap.CityLevel
	pf.State.CityXP = snap.CityXP
	pf.State.UnlockedDistricts = append([]string{}, snap.UnlockedDistricts...)
	pf.State.Roads = append([]RoadCell{}, snap.Roads...)
	pf.State.Placements = clonePlacements(snap.Placements)
	pf.State.Inventory = append([]StashedBuilding{}, snap.Inventory...)
	if snap.BuildingBindings != nil {
		pf.State.BuildingBindings = make(map[string]string, len(snap.BuildingBindings))
		for k, v := range snap.BuildingBindings {
			pf.State.BuildingBindings[k] = v
		}
	}
	// SettledDays is NEVER rolled back.
	pf.State.Version++
	pf.State.UpdatedAt = s.now().Unix()
	pf.Undo = nil
	pf.State.CanUndo = false

	if err := s.saveLocked(pf); err != nil {
		return TownState{}, err
	}
	out := cloneState(pf.State)
	out.CanUndo = pf.Undo != nil && pf.Undo.ValidForVersion == pf.State.Version
	return out, nil
}

func (s *Store) defaultPersistedFile() persistedFile {
	now := s.now()
	today := now.In(time.Local).Format("2006-01-02")
	return persistedFile{
		State: TownState{
			SchemaVersion:     CurrentSchemaVersion,
			Version:           1,
			Seed:              s.world.Seed,
			MapSize:           WorldSize,
			ChunkSize:         ChunkSize,
			BaselineDay:       today,
			CityLevel:         1,
			CityXP:            0,
			UnlockedDistricts: []string{StarterDistrictID},
			Balance:           TownBalance{Credits: StarterCredits},
			SettledDays:       map[string]DayQuota{},
			Roads:             StarterRoads(s.world),
			Placements:        StarterPlacements(s.world, s.catalog, now.Unix()),
			Inventory:         []StashedBuilding{},
			DistrictBindings:  map[string]string{},
			BuildingBindings:  map[string]string{},
			PendingBlueprints: []TownBlueprint{},
			VisitingConfig:    DefaultVisitingConfig(),
			UpdatedAt:         now.Unix(),
		},
	}
}

func (s *Store) loadLocked() (persistedFile, error) {
	pf, _, err := s.loadWithExistsLocked()
	return pf, err
}

func (s *Store) loadWithExistsLocked() (persistedFile, bool, error) {
	if pf, ok := readPersistedFile(s.filePath); ok {
		normalizeState(&pf.State)
		return pf, true, nil
	}
	if pf, ok := readPersistedFile(s.bakPath); ok {
		normalizeState(&pf.State)
		return pf, true, nil
	}
	return s.defaultPersistedFile(), false, nil
}

func readPersistedFile(path string) (persistedFile, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return persistedFile{}, false
	}
	var pf persistedFile
	if err := json.Unmarshal(b, &pf); err != nil || pf.State.Version <= 0 {
		return persistedFile{}, false
	}
	return pf, true
}

func (s *Store) saveLocked(pf persistedFile) error {
	pf.State.CanUndo = pf.Undo != nil && pf.Undo.ValidForVersion == pf.State.Version
	dir := filepath.Dir(s.filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Copy current state file to .bak before replacing it atomically.
	if oldBytes, err := os.ReadFile(s.filePath); err == nil {
		_ = os.WriteFile(s.bakPath, oldBytes, 0o600)
	}
	return os.Rename(tmp, s.filePath)
}

func normalizeState(st *TownState) {
	if st.SettledDays == nil {
		st.SettledDays = map[string]DayQuota{}
	}
	if st.Roads == nil {
		st.Roads = []RoadCell{}
	}
	if st.Placements == nil {
		st.Placements = []BuildingInstance{}
	}
	if st.Inventory == nil {
		st.Inventory = []StashedBuilding{}
	}
	if st.DistrictBindings == nil {
		st.DistrictBindings = map[string]string{}
	}
	if st.BuildingBindings == nil {
		st.BuildingBindings = map[string]string{}
	}
	if st.PendingBlueprints == nil {
		st.PendingBlueprints = []TownBlueprint{}
	}
	if st.UnlockedDistricts == nil {
		st.UnlockedDistricts = []string{StarterDistrictID}
	}
	normalizeVisitingConfig(&st.VisitingConfig)
}

func captureUndoSnapshot(st TownState) UndoSnapshot {
	bindings := make(map[string]string, len(st.BuildingBindings))
	for k, v := range st.BuildingBindings {
		bindings[k] = v
	}
	return UndoSnapshot{
		Balance:           st.Balance,
		CityLevel:         st.CityLevel,
		CityXP:            st.CityXP,
		UnlockedDistricts: append([]string{}, st.UnlockedDistricts...),
		Roads:             append([]RoadCell{}, st.Roads...),
		Placements:        clonePlacements(st.Placements),
		Inventory:         append([]StashedBuilding{}, st.Inventory...),
		BuildingBindings:  bindings,
	}
}

func clonePlacements(list []BuildingInstance) []BuildingInstance {
	out := make([]BuildingInstance, len(list))
	for i, b := range list {
		b.Slot = cloneIntPtr(b.Slot)
		out[i] = b
	}
	return out
}

func exportState(pf persistedFile) TownState {
	out := cloneState(pf.State)
	out.CanUndo = pf.Undo != nil && pf.Undo.ValidForVersion == pf.State.Version
	return out
}

func cloneState(st TownState) TownState {
	out := st
	out.UnlockedDistricts = append([]string{}, st.UnlockedDistricts...)
	out.Roads = append([]RoadCell{}, st.Roads...)
	out.Placements = clonePlacements(st.Placements)
	out.Inventory = append([]StashedBuilding{}, st.Inventory...)
	out.PendingBlueprints = make([]TownBlueprint, len(st.PendingBlueprints))
	for i, bp := range st.PendingBlueprints {
		bpCopy := bp
		bpCopy.Ops = make([]BlueprintOp, len(bp.Ops))
		for j, op := range bp.Ops {
			op.Slot = cloneIntPtr(op.Slot)
			bpCopy.Ops[j] = op
		}
		out.PendingBlueprints[i] = bpCopy
	}
	out.SettledDays = make(map[string]DayQuota, len(st.SettledDays))
	for k, v := range st.SettledDays {
		vc := v
		vc.SettledCommits = append([]string{}, v.SettledCommits...)
		vc.SettledPRs = append([]string{}, v.SettledPRs...)
		out.SettledDays[k] = vc
	}
	out.DistrictBindings = make(map[string]string, len(st.DistrictBindings))
	for k, v := range st.DistrictBindings {
		out.DistrictBindings[k] = v
	}
	out.BuildingBindings = make(map[string]string, len(st.BuildingBindings))
	for k, v := range st.BuildingBindings {
		out.BuildingBindings[k] = v
	}
	return out
}

func normalizeRot(rot int) int {
	return ((rot % 4) + 4) % 4
}

func normalizeRoadKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "clear", "none", "remove":
		return RoadKindClear
	case "bridge", "ponte":
		return RoadKindBridge
	case "dirt":
		return RoadKindDirt
	case "road", "asphalt":
		return RoadKindAsphalt
	default:
		return kind
	}
}

func unlockedSet(list []string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, id := range list {
		m[id] = true
	}
	return m
}

func roadMap(roads []RoadCell) map[[2]int]RoadCell {
	m := make(map[[2]int]RoadCell, len(roads))
	for _, r := range roads {
		m[[2]int{r.X, r.Z}] = r
	}
	return m
}

func roadsSlice(m map[[2]int]RoadCell) []RoadCell {
	out := make([]RoadCell, 0, len(m))
	for _, r := range m {
		out = append(out, r)
	}
	return out
}

func occupancyMap(placements []BuildingInstance) map[[2]int]string {
	m := make(map[[2]int]string, len(placements)*2)
	for _, b := range placements {
		markOccupied(m, b)
	}
	return m
}

func nonPropOccupancyMap(placements []BuildingInstance) map[[2]int]string {
	m := make(map[[2]int]string, len(placements)*2)
	for _, b := range placements {
		if IsPropModel(b.ModelID) {
			continue
		}
		markOccupied(m, b)
	}
	return m
}

func markOccupied(m map[[2]int]string, b BuildingInstance) {
	w, h := b.W, b.H
	if w <= 0 {
		w = 1
	}
	if h <= 0 {
		h = 1
	}
	for dz := 0; dz < h; dz++ {
		for dx := 0; dx < w; dx++ {
			m[[2]int{b.X + dx, b.Z + dz}] = b.ID
		}
	}
}

func findPlacement(list []BuildingInstance, id string) int {
	for i := range list {
		if list[i].ID == id {
			return i
		}
	}
	return -1
}

func findInventory(list []StashedBuilding, id string) int {
	for i := range list {
		if list[i].ID == id {
			return i
		}
	}
	return -1
}

func hasAppliedOp(ops []string, opID string) bool {
	for _, o := range ops {
		if o == opID {
			return true
		}
	}
	return false
}

func appendAppliedOp(ops []string, opID string) []string {
	ops = append(ops, opID)
	if len(ops) > maxAppliedOps {
		ops = ops[len(ops)-maxAppliedOps:]
	}
	return ops
}

func tierUpgradeCost(item CatalogItem, targetTier int) (TierCost, bool) {
	switch targetTier {
	case 2:
		if item.Tier2.Credits > 0 || item.Tier2.Compute > 0 {
			return item.Tier2, true
		}
		return TierCost{Credits: int(math.Round(float64(item.Credits) * 1.5)), Compute: 20}, true
	case 3:
		if item.Tier3.Credits > 0 || item.Tier3.Compute > 0 {
			return item.Tier3, true
		}
		return TierCost{Credits: item.Credits * 3, Compute: 50}, true
	default:
		return TierCost{}, false
	}
}

func newBuildingID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "bld-" + hex.EncodeToString(b[:])
}

func mapTerrainErr(err error) *APIError {
	switch {
	case errors.Is(err, ErrOutOfBounds):
		return apiErr(http.StatusBadRequest, ErrOutOfBounds.Error(), "placement out of world bounds")
	case errors.Is(err, ErrDistrictLocked):
		return apiErr(http.StatusForbidden, ErrDistrictLocked.Error(), "district is not unlocked")
	case errors.Is(err, ErrInvalidTerrain):
		return apiErr(http.StatusBadRequest, ErrInvalidTerrain.Error(), "invalid terrain for this model")
	case errors.Is(err, ErrUnevenElevation):
		return apiErr(http.StatusBadRequest, ErrUnevenElevation.Error(), "footprint must have uniform elevation")
	case errors.Is(err, ErrTileOccupied):
		return apiErr(http.StatusConflict, ErrTileOccupied.Error(), "tile is occupied by another building")
	case errors.Is(err, ErrRoadOccupied):
		return apiErr(http.StatusConflict, ErrRoadOccupied.Error(), "tile is occupied by a road")
	case errors.Is(err, ErrAdjacentRequired):
		return apiErr(http.StatusBadRequest, ErrAdjacentRequired.Error(), "required water/land adjacency not satisfied")
	case errors.Is(err, ErrInvalidSlot):
		return apiErr(http.StatusBadRequest, ErrInvalidSlot.Error(), "slot must be 0..3 for street prop models")
	default:
		return apiErr(http.StatusBadRequest, "INVALID_PLACEMENT", err.Error())
	}
}
