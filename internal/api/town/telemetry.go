package town

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxTelemetryTextRunes caps all user-defined labels and binding names exposed to agents.
	MaxTelemetryTextRunes = 64
	maxSampleCoords       = 8
)

// TileCoord is a compact (x, z) tile coordinate hint for planner proposals.
type TileCoord struct {
	X int `json:"x"`
	Z int `json:"z"`
}

// PurchasableDistrictInfo describes a locked district adjacent to the current city.
type PurchasableDistrictInfo struct {
	DistrictID string `json:"districtId"`
	Cost       int    `json:"cost"`
}

// TelemetryBuildingStats aggregates counts across categories, tiers, and infrastructure.
type TelemetryBuildingStats struct {
	TotalPlacements int            `json:"totalPlacements"`
	LockedCount     int            `json:"lockedCount"`
	StashedCount    int            `json:"stashedCount"`
	RoadCount       int            `json:"roadCount"`
	ByCategory      map[string]int `json:"byCategory"`
	ByTier          map[string]int `json:"byTier"`
	Residential     int            `json:"residential"`
	Jobs            int            `json:"jobs"`
	Energy          int            `json:"energy"`
	Water           int            `json:"water"`
	Waste           int            `json:"waste"`
	PublicService   int            `json:"publicService"`
	Parks           int            `json:"parks"`
	Transit         int            `json:"transit"`
}

// TelemetryDistrictLand summarizes land availability for one unlocked 16x16 district.
type TelemetryDistrictLand struct {
	DistrictID         string      `json:"districtId"`
	Binding            string      `json:"binding,omitempty"`
	TotalTiles         int         `json:"totalTiles"`
	BuildableFlatTiles int         `json:"buildableFlatTiles"`
	OccupiedTiles      int         `json:"occupiedTiles"`
	RoadTiles          int         `json:"roadTiles"`
	WaterTiles         int         `json:"waterTiles"`
	HillTiles          int         `json:"hillTiles"`
	Free2x2Slots       int         `json:"free2x2Slots"`
	SampleFree1x1      []TileCoord `json:"sampleFree1x1"`
	SampleFree2x2      []TileCoord `json:"sampleFree2x2"`
}

// TelemetryFreeLandSummary aggregates buildable land across all unlocked districts.
type TelemetryFreeLandSummary struct {
	TotalTiles         int                     `json:"totalTiles"`
	BuildableFlatTiles int                     `json:"buildableFlatTiles"`
	OccupiedTiles      int                     `json:"occupiedTiles"`
	RoadTiles          int                     `json:"roadTiles"`
	WaterTiles         int                     `json:"waterTiles"`
	HillTiles          int                     `json:"hillTiles"`
	Free2x2Slots       int                     `json:"free2x2Slots"`
	ByDistrict         []TelemetryDistrictLand `json:"byDistrict"`
}

// TelemetryBuildingItem is a sanitized, read-only summary of one placed building.
type TelemetryBuildingItem struct {
	ID       string `json:"id"`
	ModelID  string `json:"modelId"`
	Category string `json:"category"`
	X        int    `json:"x"`
	Z        int    `json:"z"`
	W        int    `json:"w"`
	H        int    `json:"h"`
	Rot      int    `json:"rot"`
	Tier     int    `json:"tier"`
	Locked   bool   `json:"locked"`
	Label    string `json:"label,omitempty"`
	Binding  string `json:"binding,omitempty"`
}

// TelemetryInventoryItem is a sanitized summary of one stashed building.
type TelemetryInventoryItem struct {
	ID      string `json:"id"`
	ModelID string `json:"modelId"`
	Tier    int    `json:"tier"`
	Label   string `json:"label,omitempty"`
}

// TelemetryBottleneck describes one actionable city supply/demand bottleneck.
type TelemetryBottleneck struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"` // "high" | "medium" | "low"
	Metric     string `json:"metric"`
	Suggestion string `json:"suggestion"`
}

// TownTelemetry is the strictly read-only city health report returned by GET /api/town/telemetry.
type TownTelemetry struct {
	Version              int64                     `json:"version"`
	CityLevel            int                       `json:"cityLevel"`
	CityXP               int                       `json:"cityXp"`
	Balance              TownBalance               `json:"balance"`
	UnlockedDistricts    []string                  `json:"unlockedDistricts"`
	PurchasableDistricts []PurchasableDistrictInfo `json:"purchasableDistricts"`
	BuildingStats        TelemetryBuildingStats    `json:"buildingStats"`
	FreeLand             TelemetryFreeLandSummary  `json:"freeLand"`
	DistrictBindings     map[string]string         `json:"districtBindings"`
	BuildingBindings     map[string]string         `json:"buildingBindings"`
	Buildings            []TelemetryBuildingItem   `json:"buildings"`
	Inventory            []TelemetryInventoryItem  `json:"inventory"`
	PendingBlueprints    int                       `json:"pendingBlueprints"`
	Bottlenecks          []TelemetryBottleneck     `json:"bottlenecks"`
	GeneratedAt          int64                     `json:"generatedAt"`
}

// SanitizeTelemetryText defends against prompt injection in user-supplied labels and binding names.
// It strips control/format runes, collapses whitespace, escapes markup/template delimiters,
// and strictly truncates the final output to at most MaxTelemetryTextRunes (64) runes without
// splitting escape sequences.
func SanitizeTelemetryText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	runeCount := 0
	pendingSpace := false

	appendToken := func(tok string) bool {
		n := utf8.RuneCountInString(tok)
		if runeCount+n > MaxTelemetryTextRunes {
			return false
		}
		b.WriteString(tok)
		runeCount += n
		return true
	}

	for _, r := range trimmed {
		// Normalize line breaks, tabs, and Unicode separators into a single space.
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsSpace(r) {
			if runeCount > 0 {
				pendingSpace = true
			}
			continue
		}
		// Strip all ASCII/Unicode control characters and invisible format/BiDi characters.
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}

		tok := escapeTelemetryRune(r)
		needed := utf8.RuneCountInString(tok)
		if pendingSpace {
			needed++
		}
		if runeCount+needed > MaxTelemetryTextRunes {
			break
		}
		if pendingSpace {
			b.WriteByte(' ')
			runeCount++
			pendingSpace = false
		}
		if !appendToken(tok) {
			break
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func escapeTelemetryRune(r rune) string {
	switch r {
	case '<':
		return "&lt;"
	case '>':
		return "&gt;"
	case '`':
		return "&#96;"
	case '{':
		return "&#123;"
	case '}':
		return "&#125;"
	case '[':
		return "&#91;"
	case ']':
		return "&#93;"
	case '\\':
		return "&#92;"
	case '"':
		return "&quot;"
	default:
		return string(r)
	}
}

// Telemetry computes a read-only city health report with zero disk write side effects.
func (s *Store) Telemetry() (TownTelemetry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pf, err := s.loadLocked()
	if err != nil {
		return TownTelemetry{}, err
	}
	return BuildTelemetry(pf.State, s.world, s.catalog, s.now().Unix()), nil
}

// BuildTelemetry constructs a sanitized, deterministic TownTelemetry snapshot from state.
func BuildTelemetry(state TownState, world *WorldTerrain, cat *Catalog, nowUnix int64) TownTelemetry {
	unlocked := append([]string{}, state.UnlockedDistricts...)
	sort.Strings(unlocked)
	unlockedLookup := unlockedSet(unlocked)

	// Sanitize district and building bindings.
	sanitizedDistrictBindings := make(map[string]string, len(state.DistrictBindings))
	for distID, proj := range state.DistrictBindings {
		if clean := SanitizeTelemetryText(proj); clean != "" {
			sanitizedDistrictBindings[distID] = clean
		}
	}
	sanitizedBuildingBindings := make(map[string]string, len(state.BuildingBindings))
	for bldID, target := range state.BuildingBindings {
		if clean := SanitizeTelemetryText(target); clean != "" {
			sanitizedBuildingBindings[bldID] = clean
		}
	}

	stats := TelemetryBuildingStats{
		TotalPlacements: len(state.Placements),
		StashedCount:    len(state.Inventory),
		RoadCount:       len(state.Roads),
		ByCategory:      map[string]int{},
		ByTier: map[string]int{
			"tier1": 0,
			"tier2": 0,
			"tier3": 0,
		},
	}

	buildings := make([]TelemetryBuildingItem, 0, len(state.Placements))
	for _, b := range state.Placements {
		if b.Locked {
			stats.LockedCount++
		}
		category := "unknown"
		if item, ok := cat.ByID(b.ModelID); ok {
			category = item.Category
		} else if idx := strings.IndexByte(b.ModelID, '/'); idx > 0 {
			category = b.ModelID[:idx]
		}
		stats.ByCategory[category]++
		switch b.Tier {
		case 2:
			stats.ByTier["tier2"]++
		case 3:
			stats.ByTier["tier3"]++
		default:
			stats.ByTier["tier1"]++
		}

		switch category {
		case "residencial":
			stats.Residential++
		case "comercial", "industrial", "agro":
			stats.Jobs++
		case "energia":
			stats.Energy++
		case "agua":
			stats.Water++
		case "residuos":
			stats.Waste++
		case "publicos":
			stats.PublicService++
		case "parques", "lazer", "beira_rio":
			stats.Parks++
		case "transporte":
			stats.Transit++
		}

		buildings = append(buildings, TelemetryBuildingItem{
			ID:       b.ID,
			ModelID:  b.ModelID,
			Category: category,
			X:        b.X,
			Z:        b.Z,
			W:        b.W,
			H:        b.H,
			Rot:      b.Rot,
			Tier:     b.Tier,
			Locked:   b.Locked,
			Label:    SanitizeTelemetryText(b.Label),
			Binding:  sanitizedBuildingBindings[b.ID],
		})
	}

	inventory := make([]TelemetryInventoryItem, 0, len(state.Inventory))
	for _, st := range state.Inventory {
		inventory = append(inventory, TelemetryInventoryItem{
			ID:      st.ID,
			ModelID: st.ModelID,
			Tier:    st.Tier,
			Label:   SanitizeTelemetryText(st.Label),
		})
	}

	freeLand := computeFreeLandSummary(world, unlocked, sanitizedDistrictBindings, state.Roads, state.Placements)
	purchasable := computePurchasableDistricts(unlocked, unlockedLookup)

	activeBlueprints := 0
	for _, bp := range state.PendingBlueprints {
		if bp.ExpiresAt > nowUnix {
			activeBlueprints++
		}
	}

	bottlenecks := computeBottlenecks(stats, freeLand, purchasable)

	return TownTelemetry{
		Version:              state.Version,
		CityLevel:            state.CityLevel,
		CityXP:               state.CityXP,
		Balance:              state.Balance,
		UnlockedDistricts:    unlocked,
		PurchasableDistricts: purchasable,
		BuildingStats:        stats,
		FreeLand:             freeLand,
		DistrictBindings:     sanitizedDistrictBindings,
		BuildingBindings:     sanitizedBuildingBindings,
		Buildings:            buildings,
		Inventory:            inventory,
		PendingBlueprints:    activeBlueprints,
		Bottlenecks:          bottlenecks,
		GeneratedAt:          nowUnix,
	}
}

func computeFreeLandSummary(
	world *WorldTerrain,
	unlocked []string,
	districtBindings map[string]string,
	roads []RoadCell,
	placements []BuildingInstance,
) TelemetryFreeLandSummary {
	roadsIdx := roadMap(roads)
	occIdx := occupancyMap(placements)

	summary := TelemetryFreeLandSummary{
		ByDistrict: make([]TelemetryDistrictLand, 0, len(unlocked)),
	}

	isBuildableFlat := func(x, z int) bool {
		cell, ok := world.At(x, z)
		if !ok {
			return false
		}
		if cell.Elevation != ElevationFlat || (cell.Terrain != TerrainGrass && cell.Terrain != TerrainForest) {
			return false
		}
		key := [2]int{x, z}
		if _, hasRoad := roadsIdx[key]; hasRoad {
			return false
		}
		if _, hasOcc := occIdx[key]; hasOcc {
			return false
		}
		return true
	}

	for _, distID := range unlocked {
		cx, cz, ok := ParseDistrictID(distID)
		if !ok {
			continue
		}
		dl := TelemetryDistrictLand{
			DistrictID:    distID,
			Binding:       districtBindings[distID],
			TotalTiles:    ChunkSize * ChunkSize,
			SampleFree1x1: []TileCoord{},
			SampleFree2x2: []TileCoord{},
		}
		x0, z0 := cx*ChunkSize, cz*ChunkSize
		for z := z0; z < z0+ChunkSize; z++ {
			for x := x0; x < x0+ChunkSize; x++ {
				cell, ok := world.At(x, z)
				if !ok {
					continue
				}
				key := [2]int{x, z}
				_, hasRoad := roadsIdx[key]
				_, hasOcc := occIdx[key]
				if hasRoad {
					dl.RoadTiles++
				}
				if hasOcc {
					dl.OccupiedTiles++
				}
				switch cell.Terrain {
				case TerrainWater:
					dl.WaterTiles++
				case TerrainHill:
					dl.HillTiles++
				}
				if isBuildableFlat(x, z) {
					dl.BuildableFlatTiles++
					if len(dl.SampleFree1x1) < maxSampleCoords {
						dl.SampleFree1x1 = append(dl.SampleFree1x1, TileCoord{X: x, Z: z})
					}
				}
			}
		}

		// Scan 2x2 buildable anchors inside this district.
		for z := z0; z < z0+ChunkSize-1; z++ {
			for x := x0; x < x0+ChunkSize-1; x++ {
				if isBuildableFlat(x, z) && isBuildableFlat(x+1, z) && isBuildableFlat(x, z+1) && isBuildableFlat(x+1, z+1) {
					dl.Free2x2Slots++
					if len(dl.SampleFree2x2) < maxSampleCoords {
						dl.SampleFree2x2 = append(dl.SampleFree2x2, TileCoord{X: x, Z: z})
					}
				}
			}
		}

		summary.TotalTiles += dl.TotalTiles
		summary.BuildableFlatTiles += dl.BuildableFlatTiles
		summary.OccupiedTiles += dl.OccupiedTiles
		summary.RoadTiles += dl.RoadTiles
		summary.WaterTiles += dl.WaterTiles
		summary.HillTiles += dl.HillTiles
		summary.Free2x2Slots += dl.Free2x2Slots
		summary.ByDistrict = append(summary.ByDistrict, dl)
	}
	return summary
}

func computePurchasableDistricts(unlocked []string, unlockedLookup map[string]bool) []PurchasableDistrictInfo {
	nextCost := DistrictUnlockCost(len(unlocked) + 1)
	seen := map[string]bool{}
	out := []PurchasableDistrictInfo{}
	for _, distID := range unlocked {
		cx, cz, ok := ParseDistrictID(distID)
		if !ok {
			continue
		}
		for _, off := range [4][2]int{{0, -1}, {1, 0}, {0, 1}, {-1, 0}} {
			nx, nz := cx+off[0], cz+off[1]
			if nx < 0 || nx >= ChunksPerAxis || nz < 0 || nz >= ChunksPerAxis {
				continue
			}
			cand := DistrictID(nx, nz)
			if unlockedLookup[cand] || seen[cand] {
				continue
			}
			seen[cand] = true
			out = append(out, PurchasableDistrictInfo{DistrictID: cand, Cost: nextCost})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DistrictID < out[j].DistrictID })
	return out
}

func computeBottlenecks(
	stats TelemetryBuildingStats,
	freeLand TelemetryFreeLandSummary,
	purchasable []PurchasableDistrictInfo,
) []TelemetryBottleneck {
	out := []TelemetryBottleneck{}

	if stats.TotalPlacements == 0 {
		out = append(out, TelemetryBottleneck{
			Code:       "STARTER_DEVELOPMENT",
			Severity:   "medium",
			Metric:     "totalPlacements=0",
			Suggestion: "Start by placing starter housing (residencial/*) and a corner shop (comercial/*) along the central crossroad.",
		})
	}
	if stats.TotalPlacements >= 3 && (stats.Energy == 0 || stats.Energy*6 < stats.TotalPlacements) {
		out = append(out, TelemetryBottleneck{
			Code:       "POWER_SHORTAGE",
			Severity:   "high",
			Metric:     fmt.Sprintf("energy=%d,buildings=%d", stats.Energy, stats.TotalPlacements),
			Suggestion: "Add a power generator from energia/* to avoid district power deficits.",
		})
	}
	if stats.TotalPlacements >= 3 && (stats.Water == 0 || stats.Water*6 < stats.TotalPlacements) {
		out = append(out, TelemetryBottleneck{
			Code:       "WATER_SHORTAGE",
			Severity:   "high",
			Metric:     fmt.Sprintf("water=%d,buildings=%d", stats.Water, stats.TotalPlacements),
			Suggestion: "Add a water supply or treatment building from agua/* to cover city water demand.",
		})
	}
	if stats.Residential > 0 && (stats.Jobs == 0 || stats.Residential > stats.Jobs*2) {
		out = append(out, TelemetryBottleneck{
			Code:       "JOBS_SHORTAGE",
			Severity:   "medium",
			Metric:     fmt.Sprintf("residential=%d,jobs=%d", stats.Residential, stats.Jobs),
			Suggestion: "Add commercial or industrial buildings (comercial/*, industrial/*) to balance jobs with population.",
		})
	} else if stats.Jobs > 0 && (stats.Residential == 0 || stats.Jobs > stats.Residential*2) {
		out = append(out, TelemetryBottleneck{
			Code:       "HOUSING_SHORTAGE",
			Severity:   "medium",
			Metric:     fmt.Sprintf("residential=%d,jobs=%d", stats.Residential, stats.Jobs),
			Suggestion: "Add residential buildings (residencial/*) to house workers for existing commercial/industrial zones.",
		})
	}
	if stats.TotalPlacements >= 5 && stats.Waste == 0 {
		out = append(out, TelemetryBottleneck{
			Code:       "WASTE_SHORTAGE",
			Severity:   "medium",
			Metric:     fmt.Sprintf("waste=%d,buildings=%d", stats.Waste, stats.TotalPlacements),
			Suggestion: "Place a waste recycling facility from residuos/* to prevent pollution penalties.",
		})
	}
	if stats.TotalPlacements >= 6 && stats.Transit == 0 {
		out = append(out, TelemetryBottleneck{
			Code:       "TRANSIT_CONGESTION",
			Severity:   "medium",
			Metric:     fmt.Sprintf("transit=%d,buildings=%d", stats.Transit, stats.TotalPlacements),
			Suggestion: "Relocate small houses if needed and place a 2x2 transit hub (transporte/*) to cut congestion.",
		})
	}
	if stats.Residential >= 3 && stats.Parks+stats.PublicService == 0 {
		out = append(out, TelemetryBottleneck{
			Code:       "LIVABILITY_LOW",
			Severity:   "low",
			Metric:     fmt.Sprintf("parks=%d,publicService=%d", stats.Parks, stats.PublicService),
			Suggestion: "Add a park (parques/*) or public service building (publicos/*) to boost livability.",
		})
	}
	if stats.TotalPlacements >= 2 && stats.RoadCount < 4 {
		out = append(out, TelemetryBottleneck{
			Code:       "ROAD_COVERAGE_LOW",
			Severity:   "medium",
			Metric:     fmt.Sprintf("roads=%d", stats.RoadCount),
			Suggestion: "Extend road connectivity so buildings stay accessible for commuters.",
		})
	}
	if freeLand.BuildableFlatTiles < 16 && len(purchasable) > 0 {
		out = append(out, TelemetryBottleneck{
			Code:       "LAND_SCARCITY",
			Severity:   "high",
			Metric:     fmt.Sprintf("buildableFlatTiles=%d", freeLand.BuildableFlatTiles),
			Suggestion: fmt.Sprintf("Unlock adjacent district %s (cost %d credits) to expand buildable land.", purchasable[0].DistrictID, purchasable[0].Cost),
		})
	}
	return out
}
