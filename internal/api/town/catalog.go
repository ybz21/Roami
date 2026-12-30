package town

import (
	_ "embed"
	"encoding/json"
	"math"
	"sync"
)

//go:embed catalog.json
var embeddedCatalogJSON []byte

// TierCost describes the currency needed to upgrade a building to Tier 2 or Tier 3.
type TierCost struct {
	Credits int `json:"credits"`
	Compute int `json:"compute"`
}

// CatalogItem is a single placeable/unlockable model entry from catalog.json.
type CatalogItem struct {
	ModelID    string   `json:"modelId"`
	Category   string   `json:"category"`
	CategoryZh string   `json:"categoryZh"`
	NameZh     string   `json:"nameZh"`
	Footprint  string   `json:"footprint"`
	W          int      `json:"w"`
	H          int      `json:"h"`
	Terrain    string   `json:"terrain"`
	UnlockLv   int      `json:"unlockLv"`
	Credits    int      `json:"credits"`
	Compute    int      `json:"compute"`
	Reputation int      `json:"reputation"`
	XP         int      `json:"xp"`
	Tier2      TierCost `json:"tier2"`
	Tier3      TierCost `json:"tier3"`
	Effect     string   `json:"effect"`
	MVP        bool     `json:"mvp"`
	Prod       bool     `json:"prod"`
	Water      bool     `json:"water"`
	Tris       int      `json:"tris"`
	KB         float64  `json:"kb"`
}

// Catalog holds all 18 categories and 209 models embedded from catalog.json.
type Catalog struct {
	Version         string        `json:"version"`
	Upstream        string        `json:"upstream"`
	TotalModels     int           `json:"totalModels"`
	TotalCategories int           `json:"totalCategories"`
	Items           []CatalogItem `json:"items"`

	byID map[string]CatalogItem
}

var (
	catalogOnce sync.Once
	catalogInst *Catalog
	catalogErr  error
)

// DefaultCatalog returns the embedded 209-model catalog singleton.
func DefaultCatalog() (*Catalog, error) {
	catalogOnce.Do(func() {
		var cat Catalog
		if err := json.Unmarshal(embeddedCatalogJSON, &cat); err != nil {
			catalogErr = err
			return
		}
		cat.byID = make(map[string]CatalogItem, len(cat.Items))
		for _, item := range cat.Items {
			cat.byID[item.ModelID] = item
		}
		catalogInst = &cat
	})
	return catalogInst, catalogErr
}

// ByID looks up a catalog item by its modelId.
func (c *Catalog) ByID(modelID string) (CatalogItem, bool) {
	if c == nil {
		return CatalogItem{}, false
	}
	item, ok := c.byID[modelID]
	return item, ok
}

// LevelXPThresholds defines cumulative XP required for Lv.1 through Lv.20.
var LevelXPThresholds = [20]int{
	0, 120, 280, 500,
	800, 1200, 1700, 2300,
	3000, 3900, 5000, 6300,
	7800, 9500, 11500, 14000,
	17000, 20500, 25000, 30000,
}

// LevelForXP maps cumulative city XP to a city level in [1, 20].
func LevelForXP(xp int) int {
	lv := 1
	for i := 1; i < len(LevelXPThresholds); i++ {
		if xp >= LevelXPThresholds[i] {
			lv = i + 1
		} else {
			break
		}
	}
	return lv
}

// DistrictUnlockCost returns the exponential credit cost for unlocking the nth district (n >= 2).
func DistrictUnlockCost(nthDistrict int) int {
	if nthDistrict <= 1 {
		return 0
	}
	return int(math.Round(100 * math.Pow(1.15, float64(nthDistrict-2))))
}
