package worldcli

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

const (
	maxSampleFree1x1 = 12
	maxSampleFree2x2 = 8
)

func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func writeError(out, stderr io.Writer, asJSON bool, defaultCode string, err error) {
	code := defaultCode
	msg := err.Error()
	if apiCode, apiMsg, ok := extractAPIError(err); ok {
		if apiCode != "" {
			code = apiCode
		}
		if apiMsg != "" {
			msg = apiMsg
		}
	}
	if asJSON {
		_ = writeJSON(out, map[string]any{
			"error": map[string]string{
				"code":    code,
				"message": msg,
			},
		})
		return
	}
	fmt.Fprintf(stderr, "错误 [%s]: %s\n", code, msg)
}

type stateView struct {
	Version               int64       `json:"version"`
	CityLevel             int         `json:"cityLevel"`
	CityXP                int         `json:"cityXp"`
	Funds                 int         `json:"funds"`
	Reputation            int         `json:"reputation"`
	Balance               TownBalance `json:"balance"`
	UnlockedDistricts     []string    `json:"unlockedDistricts"`
	BuildingCount         int         `json:"buildingCount"`
	RoadCount             int         `json:"roadCount"`
	InventoryCount        int         `json:"inventoryCount"`
	PendingBlueprintCount int         `json:"pendingBlueprintCount"`
	CanUndo               bool        `json:"canUndo"`
	State                 *TownState  `json:"state"`
}

func renderState(w io.Writer, state *TownState, asJSON bool) error {
	unlocked := append([]string{}, state.UnlockedDistricts...)
	sort.Strings(unlocked)
	view := stateView{
		Version:               state.Version,
		CityLevel:             state.CityLevel,
		CityXP:                state.CityXP,
		Funds:                 state.Balance.Credits,
		Reputation:            state.Balance.Reputation,
		Balance:               state.Balance,
		UnlockedDistricts:     unlocked,
		BuildingCount:         len(state.Placements),
		RoadCount:             len(state.Roads),
		InventoryCount:        len(state.Inventory),
		PendingBlueprintCount: len(state.PendingBlueprints),
		CanUndo:               state.CanUndo,
		State:                 state,
	}
	if asJSON {
		return writeJSON(w, view)
	}
	fmt.Fprintf(w, "Roami World 城市状态 (version=%d)\n", view.Version)
	fmt.Fprintf(w, "  城市等级: Lv.%d (XP %d)\n", view.CityLevel, view.CityXP)
	fmt.Fprintf(w, "  资金: %d  |  声望: %d\n", view.Funds, view.Reputation)
	fmt.Fprintf(w, "  已解锁片区 (%d): %s\n", len(unlocked), strings.Join(unlocked, ", "))
	fmt.Fprintf(w, "  已建建筑: %d  |  仓库库存: %d  |  道路格数: %d\n", view.BuildingCount, view.InventoryCount, view.RoadCount)
	undoText := "否"
	if view.CanUndo {
		undoText = "是"
	}
	fmt.Fprintf(w, "  待审蓝图: %d  |  可撤销上一步: %s\n", view.PendingBlueprintCount, undoText)
	return nil
}

type catalogFilters struct {
	Category  string `json:"category,omitempty"`
	Unlocked  bool   `json:"unlocked"`
	CityLevel int    `json:"cityLevel,omitempty"`
	Search    string `json:"search,omitempty"`
}

type catalogView struct {
	Total   int            `json:"total"`
	Matched int            `json:"matched"`
	Filters catalogFilters `json:"filters"`
	Items   []CatalogItem  `json:"items"`
}

func filterCatalog(cat *Catalog, category string, unlockedOnly bool, cityLevel int, search string) catalogView {
	catLower := strings.ToLower(category)
	searchLower := strings.ToLower(search)

	items := make([]CatalogItem, 0, len(cat.Items))
	for _, item := range cat.Items {
		if unlockedOnly && item.UnlockLv > cityLevel {
			continue
		}
		if catLower != "" {
			if strings.ToLower(item.Category) != catLower && !strings.Contains(strings.ToLower(item.CategoryZh), catLower) {
				continue
			}
		}
		if searchLower != "" {
			haystack := strings.ToLower(item.ModelID + " " + item.NameZh + " " + item.Category + " " + item.CategoryZh + " " + item.Effect)
			if !strings.Contains(haystack, searchLower) {
				continue
			}
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].UnlockLv != items[j].UnlockLv {
			return items[i].UnlockLv < items[j].UnlockLv
		}
		if items[i].Category != items[j].Category {
			return items[i].Category < items[j].Category
		}
		return items[i].ModelID < items[j].ModelID
	})
	total := cat.TotalModels
	if total == 0 {
		total = len(cat.Items)
	}
	return catalogView{
		Total:   total,
		Matched: len(items),
		Filters: catalogFilters{
			Category:  category,
			Unlocked:  unlockedOnly,
			CityLevel: cityLevel,
			Search:    search,
		},
		Items: items,
	}
}

func renderCatalog(w io.Writer, view catalogView, asJSON bool) error {
	if asJSON {
		return writeJSON(w, view)
	}
	header := fmt.Sprintf("建筑目录：匹配 %d / 共 %d 项", view.Matched, view.Total)
	if view.Filters.Unlocked {
		header += fmt.Sprintf("（仅展示 Lv.%d 已解锁）", view.Filters.CityLevel)
	}
	fmt.Fprintln(w, header)
	if len(view.Items) == 0 {
		fmt.Fprintln(w, "  （无匹配建筑）")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "MODEL_ID\t名称\t分类\t占地\t等级\t资金\t地形")
	for _, item := range view.Items {
		fp := item.Footprint
		if fp == "" {
			fp = fmt.Sprintf("%dx%d", item.W, item.H)
		}
		terrain := item.Terrain
		if item.Water && terrain == "" {
			terrain = "water"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s(%s)\t%s\tLv.%d\t%d\t%s\n",
			item.ModelID, item.NameZh, item.CategoryZh, item.Category, fp, item.UnlockLv, item.Credits, terrain)
	}
	return tw.Flush()
}

type tileCoord struct {
	X int `json:"x"`
	Z int `json:"z"`
}

type chunkMapStats struct {
	TotalTiles    int `json:"totalTiles"`
	FreeLand      int `json:"freeLand"`
	FreeWater     int `json:"freeWater"`
	Free2x2Slots  int `json:"free2x2Slots"`
	RoadTiles     int `json:"roadTiles"`
	BuildingTiles int `json:"buildingTiles"`
	HillTiles     int `json:"hillTiles"`
}

type chunkMapView struct {
	ChunkID       string             `json:"chunkId"`
	CX            int                `json:"cx"`
	CZ            int                `json:"cz"`
	Unlocked      bool               `json:"unlocked"`
	Version       int64              `json:"version"`
	XRange        [2]int             `json:"xRange"`
	ZRange        [2]int             `json:"zRange"`
	ASCII         []string           `json:"ascii"`
	Legend        map[string]string  `json:"legend"`
	Stats         chunkMapStats      `json:"stats"`
	SampleFree1x1 []tileCoord        `json:"sampleFree1x1"`
	SampleFree2x2 []tileCoord        `json:"sampleFree2x2"`
	Buildings     []BuildingInstance `json:"buildings"`
	Roads         []RoadCell         `json:"roads"`
}

func terrainGlyph(terrain string) byte {
	switch terrain {
	case "grass":
		return '.'
	case "forest":
		return 'F'
	case "sand":
		return 'S'
	case "water":
		return '~'
	case "hill", "ramp":
		return 'H'
	default:
		return '.'
	}
}

func isBuildableFlatTerrain(terrain string) bool {
	return terrain == "grass" || terrain == "forest" || terrain == "sand"
}

func buildChunkMapView(chunk *ChunkTerrain, state *TownState) (chunkMapView, error) {
	size := chunk.ChunkSize
	if size <= 0 {
		size = chunkSize
	}
	if len(chunk.Cells) < size*size {
		return chunkMapView{}, fmt.Errorf("片区地形数据不完整：期望 %d 格，实际 %d 格", size*size, len(chunk.Cells))
	}
	x0 := chunk.CX * size
	z0 := chunk.CZ * size
	x1 := x0 + size - 1
	z1 := z0 + size - 1
	chunkID := fmt.Sprintf("chunk_%d_%d", chunk.CX, chunk.CZ)
	unlocked := slices.Contains(state.UnlockedDistricts, chunkID)

	roadAt := make(map[[2]int]RoadCell)
	chunkRoads := make([]RoadCell, 0)
	for _, r := range state.Roads {
		if r.X >= x0 && r.X <= x1 && r.Z >= z0 && r.Z <= z1 {
			roadAt[[2]int{r.X, r.Z}] = r
			chunkRoads = append(chunkRoads, r)
		}
	}

	bldgAt := make(map[[2]int]string)
	chunkBuildings := make([]BuildingInstance, 0)
	for _, b := range state.Placements {
		bw, bh := b.W, b.H
		if bw <= 0 {
			bw = 1
		}
		if bh <= 0 {
			bh = 1
		}
		intersects := false
		for dz := 0; dz < bh; dz++ {
			for dx := 0; dx < bw; dx++ {
				gx, gz := b.X+dx, b.Z+dz
				if gx >= x0 && gx <= x1 && gz >= z0 && gz <= z1 {
					bldgAt[[2]int{gx, gz}] = b.ID
					intersects = true
				}
			}
		}
		if intersects {
			chunkBuildings = append(chunkBuildings, b)
		}
	}

	freeFlat := make([]bool, size*size)
	ascii := make([]string, size)
	stats := chunkMapStats{TotalTiles: size * size}
	sample1x1 := make([]tileCoord, 0, maxSampleFree1x1)

	for lz := 0; lz < size; lz++ {
		row := make([]byte, size)
		gz := z0 + lz
		for lx := 0; lx < size; lx++ {
			gx := x0 + lx
			idx := lz*size + lx
			cell := chunk.Cells[idx]
			key := [2]int{gx, gz}
			if _, hasB := bldgAt[key]; hasB {
				row[lx] = 'B'
				stats.BuildingTiles++
				continue
			}
			if _, hasR := roadAt[key]; hasR {
				row[lx] = '#'
				stats.RoadTiles++
				continue
			}
			row[lx] = terrainGlyph(cell.Terrain)
			switch cell.Terrain {
			case "water":
				stats.FreeWater++
			case "hill", "ramp":
				stats.HillTiles++
			default:
				if isBuildableFlatTerrain(cell.Terrain) {
					freeFlat[idx] = true
					stats.FreeLand++
					if len(sample1x1) < maxSampleFree1x1 {
						sample1x1 = append(sample1x1, tileCoord{X: gx, Z: gz})
					}
				}
			}
		}
		ascii[lz] = string(row)
	}

	sample2x2 := make([]tileCoord, 0, maxSampleFree2x2)
	for lz := 0; lz+1 < size; lz++ {
		for lx := 0; lx+1 < size; lx++ {
			i00 := lz*size + lx
			i10 := lz*size + (lx + 1)
			i01 := (lz+1)*size + lx
			i11 := (lz+1)*size + (lx + 1)
			if !freeFlat[i00] || !freeFlat[i10] || !freeFlat[i01] || !freeFlat[i11] {
				continue
			}
			e0 := chunk.Cells[i00].Elevation
			if math.Abs(chunk.Cells[i10].Elevation-e0) > 1e-6 ||
				math.Abs(chunk.Cells[i01].Elevation-e0) > 1e-6 ||
				math.Abs(chunk.Cells[i11].Elevation-e0) > 1e-6 {
				continue
			}
			stats.Free2x2Slots++
			if len(sample2x2) < maxSampleFree2x2 {
				sample2x2 = append(sample2x2, tileCoord{X: x0 + lx, Z: z0 + lz})
			}
		}
	}

	sort.Slice(chunkBuildings, func(i, j int) bool {
		if chunkBuildings[i].Z != chunkBuildings[j].Z {
			return chunkBuildings[i].Z < chunkBuildings[j].Z
		}
		return chunkBuildings[i].X < chunkBuildings[j].X
	})

	return chunkMapView{
		ChunkID:  chunkID,
		CX:       chunk.CX,
		CZ:       chunk.CZ,
		Unlocked: unlocked,
		Version:  state.Version,
		XRange:   [2]int{x0, x1},
		ZRange:   [2]int{z0, z1},
		ASCII:    ascii,
		Legend: map[string]string{
			".": "草地",
			"F": "森林",
			"S": "沙滩",
			"~": "海域",
			"H": "丘陵",
			"#": "道路",
			"B": "建筑",
		},
		Stats:         stats,
		SampleFree1x1: sample1x1,
		SampleFree2x2: sample2x2,
		Buildings:     chunkBuildings,
		Roads:         chunkRoads,
	}, nil
}

func renderMap(w io.Writer, view chunkMapView, asJSON bool) error {
	if asJSON {
		return writeJSON(w, view)
	}
	lockText := "未解锁"
	if view.Unlocked {
		lockText = "已解锁"
	}
	fmt.Fprintf(w, "片区: %s (%s)  世界坐标: X[%d..%d] Z[%d..%d]  (北↑ 南↓, version=%d)\n",
		view.ChunkID, lockText, view.XRange[0], view.XRange[1], view.ZRange[0], view.ZRange[1], view.Version)

	size := len(view.ASCII)
	// Print column headers for global X (hundreds/tens/ones as needed) so any model reads exact X directly.
	var tensRow, onesRow strings.Builder
	var hundredsRow strings.Builder
	needHundreds := view.XRange[1] >= 100
	for lx := 0; lx < size; lx++ {
		gx := view.XRange[0] + lx
		if needHundreds {
			if gx >= 100 {
				hundredsRow.WriteByte(byte('0' + gx/100))
			} else {
				hundredsRow.WriteByte(' ')
			}
		}
		tensRow.WriteByte(byte('0' + (gx/10)%10))
		onesRow.WriteByte(byte('0' + gx%10))
	}
	if needHundreds {
		fmt.Fprintf(w, "       %s\n", hundredsRow.String())
	}
	fmt.Fprintf(w, "    X: %s\n", tensRow.String())
	fmt.Fprintf(w, "       %s\n", onesRow.String())
	for lz, line := range view.ASCII {
		fmt.Fprintf(w, "z=%3d  %s\n", view.ZRange[0]+lz, line)
	}
	fmt.Fprintln(w, "图例: .草地 F森林 S沙滩 ~海域 H丘陵 #道路 B建筑")
	fmt.Fprintf(w, "统计: 空闲平地=%d  空闲2x2槽=%d  空闲海域=%d  道路=%d  建筑占地=%d  丘陵=%d\n",
		view.Stats.FreeLand, view.Stats.Free2x2Slots, view.Stats.FreeWater, view.Stats.RoadTiles, view.Stats.BuildingTiles, view.Stats.HillTiles)
	if len(view.SampleFree1x1) > 0 {
		fmt.Fprintf(w, "空闲1x1示例: %s\n", formatCoords(view.SampleFree1x1))
	}
	if len(view.SampleFree2x2) > 0 {
		fmt.Fprintf(w, "空闲2x2示例: %s\n", formatCoords(view.SampleFree2x2))
	}
	if len(view.Buildings) > 0 {
		fmt.Fprintf(w, "片区建筑 (%d):\n", len(view.Buildings))
		for _, b := range view.Buildings {
			label := ""
			if b.Label != "" {
				label = fmt.Sprintf(" [%s]", b.Label)
			}
			fmt.Fprintf(w, "  - %s  %s  (%d,%d) %dx%d rot=%d%s\n", b.ID, b.ModelID, b.X, b.Z, b.W, b.H, b.Rot, label)
		}
	}
	return nil
}

func formatCoords(coords []tileCoord) string {
	parts := make([]string, len(coords))
	for i, c := range coords {
		parts[i] = fmt.Sprintf("(%d,%d)", c.X, c.Z)
	}
	return strings.Join(parts, " ")
}

func renderBuy(w io.Writer, res *BuyResult, asJSON bool) error {
	if asJSON {
		return writeJSON(w, res)
	}
	p := res.Placement
	fmt.Fprintf(w, "已建造 %s (id=%s) 于 (%d,%d) 朝向=%d\n", p.ModelID, p.ID, p.X, p.Z, p.Rot)
	if p.Label != "" {
		fmt.Fprintf(w, "  标签: %s\n", p.Label)
	}
	fmt.Fprintf(w, "  剩余资金: %d  |  城市等级: Lv.%d  |  version=%d\n",
		res.State.Balance.Credits, res.State.CityLevel, res.State.Version)
	return nil
}

func renderRoad(w io.Writer, res *RoadsResult, cellCount int, asJSON bool) error {
	if asJSON {
		return writeJSON(w, res)
	}
	fmt.Fprintf(w, "已更新 %d 格道路（花费资金 %d）\n", cellCount, res.CreditsSpent)
	fmt.Fprintf(w, "  当前道路总数: %d  |  剩余资金: %d  |  version=%d\n",
		len(res.State.Roads), res.State.Balance.Credits, res.State.Version)
	return nil
}

func renderUnlock(w io.Writer, districtID string, res *UnlockDistrictResult, asJSON bool) error {
	if asJSON {
		return writeJSON(w, res)
	}
	fmt.Fprintf(w, "已解锁片区 %s（花费资金 %d）\n", districtID, res.CreditsSpent)
	fmt.Fprintf(w, "  已解锁片区 (%d): %s\n", len(res.State.UnlockedDistricts), strings.Join(res.State.UnlockedDistricts, ", "))
	fmt.Fprintf(w, "  剩余资金: %d  |  version=%d\n", res.State.Balance.Credits, res.State.Version)
	return nil
}

func renderPropose(w io.Writer, res *SubmitBlueprintResult, asJSON bool) error {
	if asJSON {
		return writeJSON(w, res)
	}
	bp := res.Blueprint
	fmt.Fprintf(w, "已提交蓝图提案 %s（等待人类市长审批）\n", bp.ID)
	fmt.Fprintf(w, "  作者: %s  |  步骤数: %d  |  预计花费资金: %d\n", bp.Author, len(bp.Ops), bp.EstimatedCredits)
	fmt.Fprintf(w, "  摘要: %s\n", bp.Summary)
	fmt.Fprintf(w, "  当前待审蓝图: %d  |  version=%d\n", len(res.State.PendingBlueprints), res.State.Version)
	return nil
}

func renderBlueprints(w io.Writer, state *TownState, asJSON bool) error {
	if asJSON {
		return writeJSON(w, map[string]any{
			"version":    state.Version,
			"count":      len(state.PendingBlueprints),
			"blueprints": state.PendingBlueprints,
		})
	}
	fmt.Fprintf(w, "待审蓝图 (%d) (version=%d)\n", len(state.PendingBlueprints), state.Version)
	if len(state.PendingBlueprints) == 0 {
		fmt.Fprintln(w, "  （暂无待审蓝图）")
		return nil
	}
	for _, bp := range state.PendingBlueprints {
		exp := ""
		if bp.ExpiresAt > 0 {
			exp = "  过期: " + time.Unix(bp.ExpiresAt, 0).Format("2006-01-02 15:04")
		}
		fmt.Fprintf(w, "  - %s  [%s]  步骤=%d  预计资金=%d%s\n", bp.ID, bp.Author, len(bp.Ops), bp.EstimatedCredits, exp)
		if bp.Summary != "" {
			fmt.Fprintf(w, "    摘要: %s\n", bp.Summary)
		}
	}
	return nil
}

func renderApprove(w io.Writer, res *ApproveBlueprintResult, asJSON bool) error {
	if asJSON {
		return writeJSON(w, res)
	}
	fmt.Fprintf(w, "已批准并执行蓝图 %s（执行 %d 步，花费资金 %d）\n",
		res.Blueprint.ID, res.Audit.OpsCount, res.Audit.CreditsSpent)
	fmt.Fprintf(w, "  剩余资金: %d  |  城市等级: Lv.%d  |  version=%d\n",
		res.State.Balance.Credits, res.State.CityLevel, res.State.Version)
	return nil
}

func renderReject(w io.Writer, res *RejectBlueprintResult, asJSON bool) error {
	if asJSON {
		return writeJSON(w, res)
	}
	fmt.Fprintf(w, "已驳回蓝图 %s（剩余待审 %d，version=%d）\n",
		res.RejectedID, len(res.State.PendingBlueprints), res.State.Version)
	return nil
}

func renderUndo(w io.Writer, state *TownState, asJSON bool) error {
	if asJSON {
		return writeJSON(w, state)
	}
	fmt.Fprintf(w, "已回滚上一步操作 (version=%d)\n", state.Version)
	fmt.Fprintf(w, "  当前资金: %d  |  已建建筑: %d  |  道路格数: %d\n",
		state.Balance.Credits, len(state.Placements), len(state.Roads))
	return nil
}
