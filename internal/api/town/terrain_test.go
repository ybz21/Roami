package town

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateWorldDeterminismAndStarterChunk(t *testing.T) {
	w1 := GenerateWorld(DefaultSeed)
	w2 := GenerateWorld(DefaultSeed)
	h1 := w1.GoldenHash()
	h2 := w2.GoldenHash()
	if h1 != h2 {
		t.Fatalf("GoldenHash not deterministic: %s vs %s", h1, h2)
	}
	// Pin golden hash so accidental terrain drift is caught immediately.
	const expectedGoldenHash = "fc000ade83c6d466ee1ede8e37c6437ad6998e0ec383c1ec51c01a665d67b92f"
	if h1 != expectedGoldenHash {
		t.Fatalf("GoldenHash drifted: got %s, want %s", h1, expectedGoldenHash)
	}

	chunk, ok := w1.Chunk(StarterChunkX, StarterChunkZ)
	if !ok {
		t.Fatalf("starter chunk not found")
	}
	if len(chunk.Cells) != ChunkSize*ChunkSize {
		t.Fatalf("chunk cell count = %d, want %d", len(chunk.Cells), ChunkSize*ChunkSize)
	}

	buildableFlat := 0
	waterCount := 0
	for _, cell := range chunk.Cells {
		if (cell.Terrain == TerrainGrass || cell.Terrain == TerrainForest) && cell.Elevation == ElevationFlat {
			buildableFlat++
		}
		if cell.Terrain == TerrainWater {
			waterCount++
		}
	}
	ratio := float64(buildableFlat) / float64(len(chunk.Cells))
	if ratio < 0.70 {
		t.Fatalf("starter chunk buildable flat ratio = %.2f%%, want >= 70%%", ratio*100)
	}
	if waterCount == 0 {
		t.Fatalf("starter chunk must contain a corner lake")
	}

	roads := StarterRoads(w1)
	if len(roads) < 20 {
		t.Fatalf("expected initial crossroad in starter chunk, got %d tiles", len(roads))
	}
	for _, r := range roads {
		cell, ok := w1.At(r.X, r.Z)
		if !ok || cell.Terrain == TerrainWater || cell.Elevation != ElevationFlat {
			t.Fatalf("starter road tile (%d,%d) placed on invalid terrain %+v", r.X, r.Z, cell)
		}
	}
}

func TestTerrainWhitelistMatrix(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatalf("DefaultCatalog: %v", err)
	}
	w := GenerateWorld(DefaultSeed)

	// Unlock all 64 districts for terrain matrix testing.
	allUnlocked := map[string]bool{}
	for cz := 0; cz < ChunksPerAxis; cz++ {
		for cx := 0; cx < ChunksPerAxis; cx++ {
			allUnlocked[DistrictID(cx, cz)] = true
		}
	}
	emptyRoads := map[[2]int]RoadCell{}
	emptyOcc := map[[2]int]string{}

	findTile := func(pred func(x, z int, c TerrainCell) bool) (int, int) {
		t.Helper()
		for z := 0; z < WorldSize; z++ {
			for x := 0; x < WorldSize; x++ {
				c, _ := w.At(x, z)
				if pred(x, z, c) {
					return x, z
				}
			}
		}
		t.Fatalf("no tile matching predicate found in world")
		return 0, 0
	}

	grassX, grassZ := findTile(func(x, z int, c TerrainCell) bool { return c.Terrain == TerrainGrass })
	hillX, hillZ := findTile(func(x, z int, c TerrainCell) bool { return c.Terrain == TerrainHill })
	rampX, rampZ := findTile(func(x, z int, c TerrainCell) bool { return c.Terrain == TerrainRamp })
	waterEdgeX, waterEdgeZ := findTile(func(x, z int, c TerrainCell) bool {
		if c.Terrain != TerrainWater {
			return false
		}
		return hasNeighbor(x, z, func(nx, nz int) bool {
			nc, _ := w.At(nx, nz)
			return nc.Terrain != TerrainWater
		})
	})
	deepWaterX, deepWaterZ := findTile(func(x, z int, c TerrainCell) bool {
		if c.Terrain != TerrainWater {
			return false
		}
		return !hasNeighbor(x, z, func(nx, nz int) bool {
			nc, _ := w.At(nx, nz)
			return nc.Terrain != TerrainWater
		})
	})
	lakesideLandX, lakesideLandZ := findTile(func(x, z int, c TerrainCell) bool {
		if c.Terrain != TerrainGrass && c.Terrain != TerrainSand {
			return false
		}
		return hasNeighbor(x, z, func(nx, nz int) bool {
			nc, _ := w.At(nx, nz)
			return nc.Terrain == TerrainWater
		})
	})

	house, _ := cat.ByID("residencial/casa_simples")
	cellTower, _ := cat.ByID("energia/torre_celular")
	slopeHouse, _ := cat.ByID("residencial/casa_encosta")
	boat, _ := cat.ByID("beira_rio/barco_pesca")
	pier, _ := cat.ByID("beira_rio/trapiche")
	capybara, _ := cat.ByID("beira_rio/capivara")

	// Regular house: allowed on grass, rejected on hill/ramp/water.
	if err := ValidatePlacement(w, house, grassX, grassZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != nil {
		t.Fatalf("house on grass failed: %v", err)
	}
	if err := ValidatePlacement(w, house, hillX, hillZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != ErrInvalidTerrain {
		t.Fatalf("house on hill = %v, want ErrInvalidTerrain", err)
	}
	if err := ValidatePlacement(w, house, rampX, rampZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != ErrInvalidTerrain {
		t.Fatalf("house on ramp = %v, want ErrInvalidTerrain", err)
	}
	if err := ValidatePlacement(w, house, deepWaterX, deepWaterZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != ErrInvalidTerrain {
		t.Fatalf("house on water = %v, want ErrInvalidTerrain", err)
	}

	// Hill whitelist: allowed on hill & grass.
	if err := ValidatePlacement(w, cellTower, hillX, hillZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != nil {
		t.Fatalf("torre_celular on hill failed: %v", err)
	}

	// Ramp building: allowed on ramp, rejected on grass.
	if err := ValidatePlacement(w, slopeHouse, rampX, rampZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != nil {
		t.Fatalf("casa_encosta on ramp failed: %v", err)
	}
	if err := ValidatePlacement(w, slopeHouse, grassX, grassZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != ErrInvalidTerrain {
		t.Fatalf("casa_encosta on grass = %v, want ErrInvalidTerrain", err)
	}

	// Open water facility: allowed on deep water, rejected on grass.
	if err := ValidatePlacement(w, boat, deepWaterX, deepWaterZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != nil {
		t.Fatalf("barco_pesca on water failed: %v", err)
	}
	if err := ValidatePlacement(w, boat, grassX, grassZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != ErrInvalidTerrain {
		t.Fatalf("barco_pesca on grass = %v, want ErrInvalidTerrain", err)
	}

	// Waterfront facility: requires water adjacent to land.
	if err := ValidatePlacement(w, pier, waterEdgeX, waterEdgeZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != nil {
		t.Fatalf("trapiche on edge water failed: %v", err)
	}
	if err := ValidatePlacement(w, pier, deepWaterX, deepWaterZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != ErrAdjacentRequired {
		t.Fatalf("trapiche on deep water = %v, want ErrAdjacentRequired", err)
	}

	// Lakeside decor: requires grass/sand adjacent to water.
	if err := ValidatePlacement(w, capybara, lakesideLandX, lakesideLandZ, 0, allUnlocked, emptyRoads, emptyOcc, ""); err != nil {
		t.Fatalf("capivara on lakeside land failed: %v", err)
	}

	// Locked district rejection.
	onlyStarter := map[string]bool{StarterDistrictID: true}
	if err := ValidatePlacement(w, house, 0, 0, 0, onlyStarter, emptyRoads, emptyOcc, ""); err != ErrDistrictLocked {
		t.Fatalf("house in locked district = %v, want ErrDistrictLocked", err)
	}

	// Rotation footprint swap.
	if ew, eh := EffectiveFootprint(2, 3, 1); ew != 3 || eh != 2 {
		t.Fatalf("EffectiveFootprint(2,3,1) = (%d,%d), want (3,2)", ew, eh)
	}
}

func TestCatalogIntegrityAndFormulas(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatalf("DefaultCatalog: %v", err)
	}
	if len(cat.Items) != 209 {
		t.Fatalf("catalog items = %d, want 209", len(cat.Items))
	}
	computeCenter, ok := cat.ByID("energia/compute_center")
	if !ok {
		t.Fatalf("expected energia/compute_center in catalog")
	}
	if computeCenter.Category != "energia" || computeCenter.W != 2 || computeCenter.H != 2 || computeCenter.UnlockLv != 1 || computeCenter.Credits != 80 || computeCenter.Compute != 0 || computeCenter.Reputation != 0 || computeCenter.XP != 120 {
		t.Fatalf("unexpected compute_center catalog entry: %+v", computeCenter)
	}
	substation, ok := cat.ByID("energia/subestacao")
	if !ok || substation.UnlockLv != 1 || substation.Credits != 45 || substation.NameZh != "社区发电站" {
		t.Fatalf("unexpected subestacao catalog entry: %+v (ok=%v)", substation, ok)
	}
	well, ok := cat.ByID("agua/poco_artesiano")
	if !ok || well.UnlockLv != 1 || well.Credits != 40 {
		t.Fatalf("unexpected poco_artesiano catalog entry: %+v (ok=%v)", well, ok)
	}
	cellTower, ok := cat.ByID("energia/torre_celular")
	if !ok || cellTower.UnlockLv != 1 || cellTower.Credits != 50 {
		t.Fatalf("unexpected torre_celular catalog entry: %+v (ok=%v)", cellTower, ok)
	}
	skyport, ok := cat.ByID("transporte/skyport_hub")
	if !ok {
		t.Fatalf("expected transporte/skyport_hub in catalog")
	}
	if skyport.Category != "transporte" || skyport.W != 2 || skyport.H != 2 || skyport.UnlockLv != 6 || skyport.Credits != 420 || skyport.Compute != 80 || skyport.Reputation != 40 || skyport.XP != 160 {
		t.Fatalf("unexpected skyport catalog entry: %+v", skyport)
	}
	cats := map[string]bool{}
	for _, it := range cat.Items {
		cats[it.Category] = true
		if it.ModelID == "" || it.W <= 0 || it.H <= 0 || it.UnlockLv < 1 || it.UnlockLv > 20 {
			t.Fatalf("invalid catalog item: %+v", it)
		}
	}
	if len(cats) != 18 {
		t.Fatalf("catalog categories = %d, want 18", len(cats))
	}

	// Verify embedded catalog.json stays in sync with design catalog.json.
	designPath := filepath.Join("..", "..", "..", "docs", "design", "20261226-heat-town-game", "catalog.json")
	if designBytes, err := os.ReadFile(designPath); err == nil {
		if !bytes.Equal(bytes.TrimSpace(designBytes), bytes.TrimSpace(embeddedCatalogJSON)) {
			t.Fatalf("embedded catalog.json differs from %s", designPath)
		}
	}

	if LevelForXP(0) != 1 || LevelForXP(119) != 1 || LevelForXP(120) != 2 || LevelForXP(30000) != 20 {
		t.Fatalf("LevelForXP thresholds unexpected")
	}
	if DistrictUnlockCost(2) != 100 || DistrictUnlockCost(3) != 115 || DistrictUnlockCost(4) != 132 {
		t.Fatalf("DistrictUnlockCost unexpected: %d, %d, %d", DistrictUnlockCost(2), DistrictUnlockCost(3), DistrictUnlockCost(4))
	}
}
