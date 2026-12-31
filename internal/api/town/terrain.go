package town

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	WorldSize         = 128
	ChunkSize         = 16
	ChunksPerAxis     = WorldSize / ChunkSize // 8
	TileUnit          = 2
	DefaultSeed       = int64(20261226)
	StarterChunkX     = 3
	StarterChunkZ     = 3
	StarterDistrictID = "chunk_3_3"

	ElevationFlat = 0.0
	ElevationHill = 0.6

	TerrainGrass  = "grass"
	TerrainForest = "forest"
	TerrainWater  = "water"
	TerrainSand   = "sand"
	TerrainHill   = "hill"
	TerrainRamp   = "ramp"

	RoadKindAsphalt = "road"
	RoadKindDirt    = "dirt"
	RoadKindBridge  = "bridge"
	RoadKindClear   = "clear"

	RoadCostAsphalt = 5
	RoadCostDirt    = 4
	RoadCostBridge  = 20

	PropSlotCount = 4
	PropSlotNW    = 0
	PropSlotNE    = 1
	PropSlotSW    = 2
	PropSlotSE    = 3
)

var (
	ErrOutOfBounds       = errors.New("OUT_OF_BOUNDS")
	ErrDistrictLocked    = errors.New("DISTRICT_LOCKED")
	ErrInvalidTerrain    = errors.New("INVALID_TERRAIN")
	ErrUnevenElevation   = errors.New("UNEVEN_ELEVATION")
	ErrTileOccupied      = errors.New("TILE_OCCUPIED")
	ErrRoadOccupied      = errors.New("ROAD_OCCUPIED")
	ErrAdjacentRequired  = errors.New("ADJACENCY_REQUIRED")
	ErrNonPlaceableModel = errors.New("NON_PLACEABLE_MODEL")
	ErrInvalidSlot       = errors.New("INVALID_SLOT")
)

// IsPropModel reports whether modelID is a small street-furniture prop that snaps to tile corners (slots 0..3).
func IsPropModel(modelID string) bool {
	return strings.HasPrefix(modelID, "mobiliario/")
}

// IsPropOverlaySurface reports whether an existing non-prop placement allows corner props on the same tile.
func IsPropOverlaySurface(modelID string) bool {
	if modelID == "ruas/calcada" || modelID == "ruas/praca" {
		return true
	}
	return strings.HasPrefix(modelID, "vegetacao/")
}

// EffectivePropSlot returns the canonical corner slot [0..3] for a prop, defaulting legacy nil slots to 0 (NW).
func EffectivePropSlot(slot *int) int {
	if slot == nil {
		return PropSlotNW
	}
	return *slot
}

func intPtr(v int) *int {
	return &v
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// PlacementIndex separates normal building footprints from 4-slot corner prop overlays.
type PlacementIndex struct {
	buildings    map[[2]int]BuildingInstance
	propSlots    map[[3]int]string
	propsPerTile map[[2]int][]string
}

// NewPlacementIndex indexes placed buildings and corner props for collision and slot checks.
func NewPlacementIndex(placements []BuildingInstance) *PlacementIndex {
	idx := &PlacementIndex{
		buildings:    make(map[[2]int]BuildingInstance, len(placements)*2),
		propSlots:    make(map[[3]int]string),
		propsPerTile: make(map[[2]int][]string),
	}
	for _, b := range placements {
		idx.Add(b)
	}
	return idx
}

// Add inserts one placement into the occupancy index.
func (idx *PlacementIndex) Add(b BuildingInstance) {
	if idx == nil {
		return
	}
	if IsPropModel(b.ModelID) {
		slot := EffectivePropSlot(b.Slot)
		idx.propSlots[[3]int{b.X, b.Z, slot}] = b.ID
		key := [2]int{b.X, b.Z}
		idx.propsPerTile[key] = append(idx.propsPerTile[key], b.ID)
		return
	}
	w, h := b.W, b.H
	if w <= 0 {
		w = 1
	}
	if h <= 0 {
		h = 1
	}
	for dz := 0; dz < h; dz++ {
		for dx := 0; dx < w; dx++ {
			idx.buildings[[2]int{b.X + dx, b.Z + dz}] = b
		}
	}
}

func (idx *PlacementIndex) hasOtherPropOnTile(x, z int, ignoreID string) bool {
	if idx == nil {
		return false
	}
	for _, id := range idx.propsPerTile[[2]int{x, z}] {
		if id != "" && id != ignoreID {
			return true
		}
	}
	return false
}

func (idx *PlacementIndex) findFirstFreePropSlot(x, z int, ignoreID string) (int, bool) {
	for s := 0; s < PropSlotCount; s++ {
		owner := ""
		if idx != nil {
			owner = idx.propSlots[[3]int{x, z, s}]
		}
		if owner == "" || owner == ignoreID {
			return s, true
		}
	}
	return -1, false
}

func propTerrainAllowed(terrain string) bool {
	return terrain == TerrainGrass || terrain == TerrainForest || terrain == TerrainSand || terrain == TerrainHill
}

// TerrainCell is a single authoritative tile in the 128x128 world.
type TerrainCell struct {
	Terrain   string  `json:"terrain"`
	Elevation float64 `json:"elevation"`
	RampDir   int     `json:"rampDir,omitempty"`
}

// WorldTerrain holds the deterministic 128x128 terrain grid for a seed.
type WorldTerrain struct {
	Seed      int64         `json:"seed"`
	Size      int           `json:"size"`
	ChunkSize int           `json:"chunkSize"`
	Cells     []TerrainCell `json:"cells"`
}

// ChunkTerrain is the wire representation returned by GET /api/town/chunks/:cx/:cz/terrain.
type ChunkTerrain struct {
	Seed      int64         `json:"seed"`
	CX        int           `json:"cx"`
	CZ        int           `json:"cz"`
	ChunkSize int           `json:"chunkSize"`
	Cells     []TerrainCell `json:"cells"`
}

// DistrictID formats chunk coordinates into canonical district ID ("chunk_3_3").
func DistrictID(cx, cz int) string {
	return fmt.Sprintf("chunk_%d_%d", cx, cz)
}

// ParseDistrictID parses "chunk_<cx>_<cz>" and validates range [0, 7].
func ParseDistrictID(id string) (int, int, bool) {
	if !strings.HasPrefix(id, "chunk_") {
		return 0, 0, false
	}
	parts := strings.Split(strings.TrimPrefix(id, "chunk_"), "_")
	if len(parts) != 2 {
		return 0, 0, false
	}
	cx, err1 := strconv.Atoi(parts[0])
	cz, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || cx < 0 || cx >= ChunksPerAxis || cz < 0 || cz >= ChunksPerAxis {
		return 0, 0, false
	}
	return cx, cz, true
}

// StarterRoads returns the initial crossroad inside chunk_3_3 (avoiding water tiles).
func StarterRoads(world *WorldTerrain) []RoadCell {
	x0, z0 := StarterChunkX*ChunkSize, StarterChunkZ*ChunkSize
	crossX, crossZ := x0+7, z0+7
	seen := map[[2]int]bool{}
	roads := make([]RoadCell, 0, ChunkSize*2)
	add := func(x, z int) {
		key := [2]int{x, z}
		if seen[key] {
			return
		}
		cell, ok := world.At(x, z)
		if !ok || cell.Terrain == TerrainWater || cell.Terrain == TerrainHill || cell.Terrain == TerrainRamp {
			return
		}
		seen[key] = true
		roads = append(roads, RoadCell{X: x, Z: z, Kind: RoadKindAsphalt})
	}
	for z := z0; z < z0+ChunkSize; z++ {
		add(crossX, z)
	}
	for x := x0; x < x0+ChunkSize; x++ {
		add(x, crossZ)
	}
	return roads
}

// StarterPlacements returns a curated initial coastal village inside starter chunk_3_3
// (houses, corner shop, scenic trees, wooden pier, and fishing boat on Cloud Bay).
// All starter placements have InvestedCredits=0 and can be freely relocated, stashed, or demolished.
func StarterPlacements(world *WorldTerrain, cat *Catalog, nowUnix int64) []BuildingInstance {
	if world == nil || cat == nil {
		return []BuildingInstance{}
	}
	sx0, sz0 := StarterChunkX*ChunkSize, StarterChunkZ*ChunkSize
	type seedSpec struct {
		id      string
		modelID string
		lx, lz  int
		rot     int
	}
	specs := []seedSpec{
		{id: "starter-house-1", modelID: "residencial/casa_simples", lx: 5, lz: 5, rot: 1},
		{id: "starter-house-2", modelID: "residencial/casa_simples_b", lx: 5, lz: 6, rot: 1},
		{id: "starter-shop-1", modelID: "comercial/loja_esquina", lx: 8, lz: 5, rot: 2},
		{id: "starter-house-3", modelID: "residencial/casa_simples", lx: 6, lz: 9, rot: 0},
		{id: "starter-tree-1", modelID: "vegetacao/ipe_amarelo", lx: 4, lz: 4, rot: 0},
		{id: "starter-tree-2", modelID: "vegetacao/araucaria", lx: 9, lz: 4, rot: 0},
		{id: "starter-dock-1", modelID: "beira_rio/trapiche", lx: 11, lz: 14, rot: 2},
		{id: "starter-boat-1", modelID: "beira_rio/barco_pesca", lx: 13, lz: 15, rot: 1},
	}
	out := make([]BuildingInstance, 0, len(specs))
	for _, sp := range specs {
		item, ok := cat.ByID(sp.modelID)
		if !ok {
			continue
		}
		gx, gz := sx0+sp.lx, sz0+sp.lz
		cell, ok := world.At(gx, gz)
		if !ok {
			continue
		}
		if item.Water && cell.Terrain != TerrainWater {
			continue
		}
		if !item.Water && (cell.Terrain == TerrainWater || cell.Terrain == TerrainHill || cell.Terrain == TerrainRamp) {
			continue
		}
		out = append(out, BuildingInstance{
			ID:              sp.id,
			ModelID:         item.ModelID,
			X:               gx,
			Z:               gz,
			W:               item.W,
			H:               item.H,
			Rot:             sp.rot,
			Tier:            1,
			InvestedCredits: 0,
			BuiltAt:         nowUnix,
		})
	}
	return out
}

// GenerateWorld deterministically produces the 128x128 mountain-and-sea terrain grid.
// Uses pure integer hash value-noise so the output is bit-identical across platforms.
func GenerateWorld(seed int64) *WorldTerrain {
	w := &WorldTerrain{
		Seed:      seed,
		Size:      WorldSize,
		ChunkSize: ChunkSize,
		Cells:     make([]TerrainCell, WorldSize*WorldSize),
	}

	// Pass 1: One sweeping mainland-to-ocean coastline (ONLY the South side faces the open sea).
	// Looking North/West/East: continuous lush green mainland & northern mountain range.
	// Looking South: one clean sweeping golden coastline opening onto endless blue sea.
	for z := 0; z < WorldSize; z++ {
		for x := 0; x < WorldSize; x++ {
			idx := z*WorldSize + x
			n1 := fbm2D(seed, x, z)
			n2 := fbm2D(seed^0x5a3c9e17, x+37, z+91)

			// Smooth sweeping east-west coastline around z ≈ 60..63 (passes naturally across the south edge of chunk_3_3).
			// Everything south of coastZ is 100% uninterrupted open sea — zero trenches or detached land strips.
			bayWave := math.Sin(float64(x)*0.055)*2.8 + math.Cos(float64(x)*0.025)*1.4
			coastZ := 61.5 + bayWave + (n1-0.5)*2.4
			if float64(z) > coastZ {
				w.Cells[idx] = TerrainCell{Terrain: TerrainWater, Elevation: ElevationFlat}
				continue
			}

			// Northern mountain range ("Beiling") stretching continuously across the northern mainland (z < 36).
			northRidge := float64(36-z)/30.0 + (n1 - 0.42)
			if z < 36 && northRidge > 0.48 {
				elev := ElevationHill + 0.4 + math.Round(n1*4.0)*0.25
				w.Cells[idx] = TerrainCell{Terrain: TerrainHill, Elevation: elev}
				continue
			}

			// Lush woodland groves scattered across the inland mainland.
			if n2 > 0.66 && float64(z) < coastZ-4.0 {
				w.Cells[idx] = TerrainCell{Terrain: TerrainForest, Elevation: ElevationFlat}
			} else {
				w.Cells[idx] = TerrainCell{Terrain: TerrainGrass, Elevation: ElevationFlat}
			}
		}
	}

	// Pass 2: guarantee starter chunk_3_3 (x in [48..63], z in [48..63]) has >= 75% flat buildable
	// land north of the natural coastline (lz <= 11) and a clear crossroad corridor, without carving any artificial trench.
	sx0, sz0 := StarterChunkX*ChunkSize, StarterChunkZ*ChunkSize
	for z := sz0; z < sz0+ChunkSize; z++ {
		for x := sx0; x < sx0+ChunkSize; x++ {
			idx := z*WorldSize + x
			lx, lz := x-sx0, z-sz0
			if lz <= 11 {
				// Guarantee flat buildable land north of the natural beach line.
				if w.Cells[idx].Terrain == TerrainHill || w.Cells[idx].Terrain == TerrainWater {
					w.Cells[idx] = TerrainCell{Terrain: TerrainGrass, Elevation: ElevationFlat}
				}
				if lx == 7 || lz == 7 {
					w.Cells[idx] = TerrainCell{Terrain: TerrainGrass, Elevation: ElevationFlat}
				}
			}
		}
	}

	// Pass 3: add sand beaches along water edges (excluding starter crossroad tiles).
	isWater := make([]bool, len(w.Cells))
	for i, c := range w.Cells {
		isWater[i] = c.Terrain == TerrainWater
	}
	for z := 0; z < WorldSize; z++ {
		for x := 0; x < WorldSize; x++ {
			idx := z*WorldSize + x
			if w.Cells[idx].Terrain != TerrainGrass && w.Cells[idx].Terrain != TerrainForest {
				continue
			}
			if x == sx0+7 && z >= sz0 && z < sz0+ChunkSize {
				continue
			}
			if z == sz0+7 && x >= sx0 && x < sx0+ChunkSize {
				continue
			}
			if hasNeighbor(x, z, func(nx, nz int) bool { return isWater[nz*WorldSize+nx] }) {
				// Keep sand natural on south/east coast and lakeside edges.
				if z > 95 || x > 95 || hash2D(seed^0x12345, x, z)%3 != 0 {
					w.Cells[idx] = TerrainCell{Terrain: TerrainSand, Elevation: ElevationFlat}
				}
			}
		}
	}

	// Pass 4: carve deterministic ramps on flat cells adjacent to hills (with rampDir facing the hill).
	isHill := make([]bool, len(w.Cells))
	for i, c := range w.Cells {
		isHill[i] = c.Terrain == TerrainHill
	}
	dirs := [4][2]int{{0, -1}, {1, 0}, {0, 1}, {-1, 0}} // 0:N, 1:E, 2:S, 3:W
	for z := 1; z < WorldSize-1; z++ {
		for x := 1; x < WorldSize-1; x++ {
			// Keep starter chunk flat without ramps.
			if x >= sx0 && x < sx0+ChunkSize && z >= sz0 && z < sz0+ChunkSize {
				continue
			}
			idx := z*WorldSize + x
			if w.Cells[idx].Terrain != TerrainGrass && w.Cells[idx].Terrain != TerrainForest {
				continue
			}
			if hash2D(seed^0x9e3779b9, x, z)%5 != 0 {
				continue
			}
			for d, off := range dirs {
				nx, nz := x+off[0], z+off[1]
				if isHill[nz*WorldSize+nx] {
					w.Cells[idx] = TerrainCell{Terrain: TerrainRamp, Elevation: ElevationFlat, RampDir: d}
					break
				}
			}
		}
	}

	return w
}

// At returns the terrain cell at (x, z).
func (w *WorldTerrain) At(x, z int) (TerrainCell, bool) {
	if w == nil || x < 0 || x >= w.Size || z < 0 || z >= w.Size {
		return TerrainCell{}, false
	}
	return w.Cells[z*w.Size+x], true
}

// Chunk extracts a 16x16 slice for chunk (cx, cz).
func (w *WorldTerrain) Chunk(cx, cz int) (ChunkTerrain, bool) {
	if cx < 0 || cx >= ChunksPerAxis || cz < 0 || cz >= ChunksPerAxis {
		return ChunkTerrain{}, false
	}
	cells := make([]TerrainCell, ChunkSize*ChunkSize)
	x0, z0 := cx*ChunkSize, cz*ChunkSize
	for lz := 0; lz < ChunkSize; lz++ {
		for lx := 0; lx < ChunkSize; lx++ {
			cells[lz*ChunkSize+lx] = w.Cells[(z0+lz)*w.Size+(x0+lx)]
		}
	}
	return ChunkTerrain{
		Seed:      w.Seed,
		CX:        cx,
		CZ:        cz,
		ChunkSize: ChunkSize,
		Cells:     cells,
	}, true
}

// GoldenHash computes a stable SHA-256 hex digest of the entire 128x128 terrain grid.
func (w *WorldTerrain) GoldenHash() string {
	h := sha256.New()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(w.Seed))
	h.Write(buf[:])
	for _, c := range w.Cells {
		var tb byte
		switch c.Terrain {
		case TerrainGrass:
			tb = 1
		case TerrainForest:
			tb = 2
		case TerrainWater:
			tb = 3
		case TerrainSand:
			tb = 4
		case TerrainHill:
			tb = 5
		case TerrainRamp:
			tb = 6
		}
		elev := byte(math.Round(c.Elevation * 10))
		h.Write([]byte{tb, elev, byte(c.RampDir)})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// EffectiveFootprint returns (w, h) after applying 90-degree rotation steps.
func EffectiveFootprint(w, h, rot int) (int, int) {
	if w <= 0 {
		w = 1
	}
	if h <= 0 {
		h = 1
	}
	if ((rot%4)+4)%2 == 1 {
		return h, w
	}
	return w, h
}

// HillWhitelist enumerates models permitted on elevated hill terrain (elevation=0.6).
var HillWhitelist = map[string]bool{
	"energia/torre_celular": true,
	"energia/parque_eolico": true,
}

// RampWhitelist enumerates models permitted on ramp terrain.
var RampWhitelist = map[string]bool{
	"residencial/casa_encosta": true,
}

// ValidatePlacement enforces district unlock, bounds, footprint occupancy, elevation uniformity,
// and terrain×building whitelist rules.
func ValidatePlacement(
	world *WorldTerrain,
	item CatalogItem,
	x, z, rot int,
	unlocked map[string]bool,
	roadSet map[[2]int]RoadCell,
	occupied map[[2]int]string,
	ignoreID string,
) error {
	ew, eh := EffectiveFootprint(item.W, item.H, rot)
	if x < 0 || z < 0 || x+ew > world.Size || z+eh > world.Size {
		return ErrOutOfBounds
	}

	needRoad := item.Terrain == "道路 / 车流自动生成"
	var refElev float64
	first := true
	adjacentLand := false
	adjacentWater := false

	for dz := 0; dz < eh; dz++ {
		for dx := 0; dx < ew; dx++ {
			tx, tz := x+dx, z+dz
			distID := DistrictID(tx/ChunkSize, tz/ChunkSize)
			if !unlocked[distID] {
				return ErrDistrictLocked
			}
			key := [2]int{tx, tz}
			if owner, exists := occupied[key]; exists && owner != "" && owner != ignoreID {
				return ErrTileOccupied
			}
			_, hasRoad := roadSet[key]
			if needRoad {
				if !hasRoad {
					return ErrInvalidTerrain
				}
			} else if hasRoad {
				return ErrRoadOccupied
			}

			cell, ok := world.At(tx, tz)
			if !ok {
				return ErrOutOfBounds
			}
			if first {
				refElev = cell.Elevation
				first = false
			} else if math.Abs(cell.Elevation-refElev) > 1e-6 {
				return ErrUnevenElevation
			}

			if !terrainAllowedForItem(item, cell.Terrain) {
				return ErrInvalidTerrain
			}

			// Check 4-neighbors outside the footprint for waterfront / lakeside adjacency rules.
			for _, off := range [4][2]int{{0, -1}, {1, 0}, {0, 1}, {-1, 0}} {
				nx, nz := tx+off[0], tz+off[1]
				if nx >= x && nx < x+ew && nz >= z && nz < z+eh {
					continue
				}
				nc, ok := world.At(nx, nz)
				if !ok {
					continue
				}
				if nc.Terrain == TerrainWater {
					adjacentWater = true
				} else {
					adjacentLand = true
				}
			}
		}
	}

	switch item.Terrain {
	case "water (邻陆)":
		if !adjacentLand {
			return ErrAdjacentRequired
		}
	case "grass / sand (邻水)":
		if !adjacentWater {
			return ErrAdjacentRequired
		}
	}

	return nil
}

// ValidatePlacementWithSlots validates both normal buildings and 4-slot corner prop overlays.
// For prop models, it returns the resolved slot pointer (explicit 0..3 or first free slot when omitted).
func ValidatePlacementWithSlots(
	world *WorldTerrain,
	item CatalogItem,
	x, z, rot int,
	requestedSlot *int,
	unlocked map[string]bool,
	roadSet map[[2]int]RoadCell,
	idx *PlacementIndex,
	ignoreID string,
) (*int, error) {
	if IsPropModel(item.ModelID) {
		if x < 0 || z < 0 || x >= world.Size || z >= world.Size {
			return nil, ErrOutOfBounds
		}
		if !unlocked[DistrictID(x/ChunkSize, z/ChunkSize)] {
			return nil, ErrDistrictLocked
		}
		cell, ok := world.At(x, z)
		if !ok {
			return nil, ErrOutOfBounds
		}
		if !propTerrainAllowed(cell.Terrain) {
			return nil, ErrInvalidTerrain
		}
		if idx != nil {
			if existing, hasBuilding := idx.buildings[[2]int{x, z}]; hasBuilding && existing.ID != "" && existing.ID != ignoreID {
				if !IsPropOverlaySurface(existing.ModelID) {
					return nil, ErrTileOccupied
				}
			}
		}
		if requestedSlot != nil {
			slot := *requestedSlot
			if slot < 0 || slot >= PropSlotCount {
				return nil, ErrInvalidSlot
			}
			if idx != nil {
				if owner := idx.propSlots[[3]int{x, z, slot}]; owner != "" && owner != ignoreID {
					return nil, ErrTileOccupied
				}
			}
			return intPtr(slot), nil
		}
		freeSlot, ok := idx.findFirstFreePropSlot(x, z, ignoreID)
		if !ok {
			return nil, ErrTileOccupied
		}
		return intPtr(freeSlot), nil
	}

	if requestedSlot != nil {
		return nil, ErrInvalidSlot
	}

	// Build flat occupancy map covering both non-prop buildings and any tile containing props.
	occ := make(map[[2]int]string)
	if idx != nil {
		for k, b := range idx.buildings {
			if b.ID != "" && b.ID != ignoreID {
				occ[k] = b.ID
			}
		}
		for k := range idx.propsPerTile {
			if idx.hasOtherPropOnTile(k[0], k[1], ignoreID) {
				if _, exists := occ[k]; !exists {
					occ[k] = idx.propsPerTile[k][0]
				}
			}
		}
	}
	if err := ValidatePlacement(world, item, x, z, rot, unlocked, roadSet, occ, ignoreID); err != nil {
		return nil, err
	}
	return nil, nil
}

func terrainAllowedForItem(item CatalogItem, terrain string) bool {
	switch item.Terrain {
	case "grass / forest":
		return terrain == TerrainGrass || terrain == TerrainForest
	case "grass / forest / hill":
		if terrain == TerrainHill {
			return HillWhitelist[item.ModelID]
		}
		return terrain == TerrainGrass || terrain == TerrainForest
	case "grass / forest / sand":
		return terrain == TerrainGrass || terrain == TerrainForest || terrain == TerrainSand
	case "grass / sand (邻水)":
		return terrain == TerrainGrass || terrain == TerrainSand
	case "ramp":
		return terrain == TerrainRamp && RampWhitelist[item.ModelID]
	case "water", "water (邻陆)":
		return terrain == TerrainWater
	case "任意格 (地形改造)":
		return terrain != ""
	case "道路 / 车流自动生成":
		return terrain != ""
	default:
		return false
	}
}

// ValidateRoadCell checks whether a road, bridge, or clear operation is legal at (x, z).
func ValidateRoadCell(
	world *WorldTerrain,
	x, z int,
	kind string,
	unlocked map[string]bool,
	occupied map[[2]int]string,
) error {
	if x < 0 || z < 0 || x >= world.Size || z >= world.Size {
		return ErrOutOfBounds
	}
	if !unlocked[DistrictID(x/ChunkSize, z/ChunkSize)] {
		return ErrDistrictLocked
	}
	if kind == RoadKindClear || kind == "" {
		if owner, exists := occupied[[2]int{x, z}]; exists && owner != "" {
			return ErrTileOccupied
		}
		return nil
	}
	if owner, exists := occupied[[2]int{x, z}]; exists && owner != "" {
		return ErrTileOccupied
	}
	cell, ok := world.At(x, z)
	if !ok {
		return ErrOutOfBounds
	}
	switch kind {
	case RoadKindAsphalt, RoadKindDirt:
		if cell.Terrain != TerrainGrass && cell.Terrain != TerrainForest && cell.Terrain != TerrainSand {
			return ErrInvalidTerrain
		}
		return nil
	case RoadKindBridge:
		if cell.Terrain != TerrainWater {
			return ErrInvalidTerrain
		}
		return nil
	default:
		return ErrInvalidTerrain
	}
}

func hasNeighbor(x, z int, pred func(nx, nz int) bool) bool {
	for _, off := range [4][2]int{{0, -1}, {1, 0}, {0, 1}, {-1, 0}} {
		nx, nz := x+off[0], z+off[1]
		if nx >= 0 && nx < WorldSize && nz >= 0 && nz < WorldSize && pred(nx, nz) {
			return true
		}
	}
	return false
}

// hash2D is a deterministic splitmix-style 2D integer hash.
func hash2D(seed int64, x, z int) uint64 {
	v := uint64(seed) ^ (uint64(x) * 0x9e3779b97f4a7c15) ^ (uint64(z) * 0xbf58476d1ce4e5b9)
	v = (v ^ (v >> 30)) * 0xbf58476d1ce4e5b9
	v = (v ^ (v >> 27)) * 0x94d049bb133111eb
	return v ^ (v >> 31)
}

func valueNoise2D(seed int64, x, z, period int) float64 {
	gx := x / period
	gz := z / period
	fx := float64(x%period) / float64(period)
	fz := float64(z%period) / float64(period)
	// Smoothstep
	ux := fx * fx * (3 - 2*fx)
	uz := fz * fz * (3 - 2*fz)

	v00 := float64(hash2D(seed, gx, gz)&0xffff) / 65535.0
	v10 := float64(hash2D(seed, gx+1, gz)&0xffff) / 65535.0
	v01 := float64(hash2D(seed, gx, gz+1)&0xffff) / 65535.0
	v11 := float64(hash2D(seed, gx+1, gz+1)&0xffff) / 65535.0

	top := v00 + (v10-v00)*ux
	bot := v01 + (v11-v01)*ux
	return top + (bot-top)*uz
}

func fbm2D(seed int64, x, z int) float64 {
	return valueNoise2D(seed, x, z, 16)*0.6 +
		valueNoise2D(seed^0x7f4a7c15, x, z, 8)*0.28 +
		valueNoise2D(seed^0x1ce4e5b9, x, z, 4)*0.12
}
