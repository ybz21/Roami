package worldcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ybz21/Roami/internal/cli/webclient"
)

// TownBalance holds the city's spendable and milestone resources.
type TownBalance struct {
	Credits    int `json:"credits"`
	Compute    int `json:"compute"`
	Reputation int `json:"reputation"`
}

// RoadCell represents one paved road or bridge tile.
type RoadCell struct {
	X    int    `json:"x"`
	Z    int    `json:"z"`
	Kind string `json:"kind"`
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

// StashedBuilding is a building stored in the city inventory.
type StashedBuilding struct {
	ID              string `json:"id"`
	ModelID         string `json:"modelId"`
	Tier            int    `json:"tier"`
	InvestedCredits int    `json:"investedCredits"`
	Label           string `json:"label,omitempty"`
	BuiltAt         int64  `json:"builtAt"`
}

// BlueprintOp describes one atomic operation inside a blueprint proposal.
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

// TownBlueprint represents a pending multi-op layout proposal.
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

// BlueprintAuditEntry records approval or rejection audit details.
type BlueprintAuditEntry struct {
	ID            string `json:"id"`
	BlueprintID   string `json:"blueprintId"`
	Action        string `json:"action"`
	Author        string `json:"author,omitempty"`
	Summary       string `json:"summary,omitempty"`
	OpsCount      int    `json:"opsCount"`
	CreditsSpent  int    `json:"creditsSpent"`
	ComputeSpent  int    `json:"computeSpent"`
	BeforeVersion int64  `json:"beforeVersion"`
	AfterVersion  int64  `json:"afterVersion"`
	At            int64  `json:"at"`
}

// TownState mirrors GET /api/town/state.
type TownState struct {
	SchemaVersion     int                `json:"schemaVersion"`
	Version           int64              `json:"version"`
	Seed              int64              `json:"seed"`
	MapSize           int                `json:"mapSize"`
	ChunkSize         int                `json:"chunkSize"`
	BaselineDay       string             `json:"baselineDay"`
	CityLevel         int                `json:"cityLevel"`
	CityXP            int                `json:"cityXp"`
	UnlockedDistricts []string           `json:"unlockedDistricts"`
	Balance           TownBalance        `json:"balance"`
	Roads             []RoadCell         `json:"roads"`
	Placements        []BuildingInstance `json:"placements"`
	Inventory         []StashedBuilding  `json:"inventory"`
	DistrictBindings  map[string]string  `json:"districtBindings"`
	BuildingBindings  map[string]string  `json:"buildingBindings"`
	PendingBlueprints []TownBlueprint    `json:"pendingBlueprints"`
	CanUndo           bool               `json:"canUndo"`
	UpdatedAt         int64              `json:"updatedAt"`
}

// CatalogItem mirrors one model entry returned by GET /api/town/catalog.
type CatalogItem struct {
	ModelID    string `json:"modelId"`
	Category   string `json:"category"`
	CategoryZh string `json:"categoryZh"`
	NameZh     string `json:"nameZh"`
	Footprint  string `json:"footprint"`
	W          int    `json:"w"`
	H          int    `json:"h"`
	Terrain    string `json:"terrain"`
	UnlockLv   int    `json:"unlockLv"`
	Credits    int    `json:"credits"`
	Compute    int    `json:"compute"`
	Reputation int    `json:"reputation"`
	XP         int    `json:"xp"`
	Effect     string `json:"effect"`
	Water      bool   `json:"water"`
}

// Catalog mirrors GET /api/town/catalog.
type Catalog struct {
	Version         string        `json:"version"`
	Upstream        string        `json:"upstream"`
	TotalModels     int           `json:"totalModels"`
	TotalCategories int           `json:"totalCategories"`
	Items           []CatalogItem `json:"items"`
}

// TerrainCell mirrors one tile in GET /api/town/chunks/:cx/:cz/terrain.
type TerrainCell struct {
	Terrain   string  `json:"terrain"`
	Elevation float64 `json:"elevation"`
	RampDir   int     `json:"rampDir,omitempty"`
}

// ChunkTerrain mirrors GET /api/town/chunks/:cx/:cz/terrain.
type ChunkTerrain struct {
	Seed      int64         `json:"seed"`
	CX        int           `json:"cx"`
	CZ        int           `json:"cz"`
	ChunkSize int           `json:"chunkSize"`
	Cells     []TerrainCell `json:"cells"`
}

// BuyRequest is the payload for POST /api/town/buy.
type BuyRequest struct {
	OperationID string `json:"operationId"`
	Version     int64  `json:"version"`
	ModelID     string `json:"modelId"`
	X           int    `json:"x"`
	Z           int    `json:"z"`
	Rot         int    `json:"rot"`
	Slot        *int   `json:"slot,omitempty"`
	Label       string `json:"label,omitempty"`
}

// BuyResult mirrors POST /api/town/buy response data.
type BuyResult struct {
	State     TownState        `json:"state"`
	Placement BuildingInstance `json:"placement"`
}

// RoadOp is one road cell mutation for PUT /api/town/roads.
type RoadOp struct {
	X    int    `json:"x"`
	Z    int    `json:"z"`
	Kind string `json:"kind"`
}

// RoadsRequest is the payload for PUT /api/town/roads.
type RoadsRequest struct {
	OperationID string   `json:"operationId,omitempty"`
	Version     int64    `json:"version"`
	Cells       []RoadOp `json:"cells"`
}

// RoadsResult mirrors PUT /api/town/roads response data.
type RoadsResult struct {
	State        TownState `json:"state"`
	CreditsSpent int       `json:"creditsSpent"`
}

// UnlockDistrictRequest is the payload for POST /api/town/districts/unlock.
type UnlockDistrictRequest struct {
	Version    int64  `json:"version"`
	DistrictID string `json:"districtId"`
}

// UnlockDistrictResult mirrors POST /api/town/districts/unlock response data.
type UnlockDistrictResult struct {
	State        TownState `json:"state"`
	CreditsSpent int       `json:"creditsSpent"`
}

// SubmitBlueprintRequest is the payload for POST /api/town/blueprints.
type SubmitBlueprintRequest struct {
	Author      string        `json:"author,omitempty"`
	Summary     string        `json:"summary,omitempty"`
	BaseVersion int64         `json:"baseVersion,omitempty"`
	TTLSeconds  int64         `json:"ttlSeconds,omitempty"`
	Ops         []BlueprintOp `json:"ops"`
}

// SubmitBlueprintResult mirrors POST /api/town/blueprints response data.
type SubmitBlueprintResult struct {
	State     TownState     `json:"state"`
	Blueprint TownBlueprint `json:"blueprint"`
}

// ApproveBlueprintResult mirrors POST /api/town/blueprints/:id/approve response data.
type ApproveBlueprintResult struct {
	State     TownState           `json:"state"`
	Blueprint TownBlueprint       `json:"blueprint"`
	Audit     BlueprintAuditEntry `json:"audit"`
}

// RejectBlueprintResult mirrors POST /api/town/blueprints/:id/reject response data.
type RejectBlueprintResult struct {
	State      TownState           `json:"state"`
	RejectedID string              `json:"rejectedId"`
	Audit      BlueprintAuditEntry `json:"audit"`
}

type apiClient struct {
	conn *webclient.Connection
}

func connectAPI(server string) (*apiClient, error) {
	conn, err := webclient.Connect(server)
	if err != nil {
		return nil, err
	}
	return &apiClient{conn: conn}, nil
}

func decodeEnvelope[T any](raw []byte, label string) (*T, error) {
	var envelope struct {
		Data *T `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("解析%s响应失败: %w", label, err)
	}
	if envelope.Data == nil {
		return nil, fmt.Errorf("解析%s响应失败: 响应缺少 data 字段", label)
	}
	return envelope.Data, nil
}

func (c *apiClient) GetState() (*TownState, error) {
	raw, err := c.conn.Request(http.MethodGet, "/api/town/state", nil)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[TownState](raw, "城市状态")
}

func (c *apiClient) GetCatalog() (*Catalog, error) {
	raw, err := c.conn.Request(http.MethodGet, "/api/town/catalog", nil)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[Catalog](raw, "建筑目录")
}

func (c *apiClient) GetChunkTerrain(cx, cz int) (*ChunkTerrain, error) {
	path := fmt.Sprintf("/api/town/chunks/%d/%d/terrain", cx, cz)
	raw, err := c.conn.Request(http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[ChunkTerrain](raw, "片区地形")
}

func (c *apiClient) Buy(req BuyRequest) (*BuyResult, error) {
	raw, err := c.conn.Request(http.MethodPost, "/api/town/buy", req)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[BuyResult](raw, "建造建筑")
}

func (c *apiClient) UpdateRoads(req RoadsRequest) (*RoadsResult, error) {
	raw, err := c.conn.Request(http.MethodPut, "/api/town/roads", req)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[RoadsResult](raw, "铺设道路")
}

func (c *apiClient) UnlockDistrict(req UnlockDistrictRequest) (*UnlockDistrictResult, error) {
	raw, err := c.conn.Request(http.MethodPost, "/api/town/districts/unlock", req)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[UnlockDistrictResult](raw, "解锁片区")
}

func (c *apiClient) SubmitBlueprint(req SubmitBlueprintRequest) (*SubmitBlueprintResult, error) {
	raw, err := c.conn.Request(http.MethodPost, "/api/town/blueprints", req)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[SubmitBlueprintResult](raw, "提交蓝图提案")
}

func (c *apiClient) ApproveBlueprint(id string, version int64) (*ApproveBlueprintResult, error) {
	path := "/api/town/blueprints/" + url.PathEscape(id) + "/approve"
	raw, err := c.conn.Request(http.MethodPost, path, map[string]int64{"version": version})
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[ApproveBlueprintResult](raw, "批准蓝图")
}

func (c *apiClient) RejectBlueprint(id string, version int64) (*RejectBlueprintResult, error) {
	path := "/api/town/blueprints/" + url.PathEscape(id) + "/reject"
	raw, err := c.conn.Request(http.MethodPost, path, map[string]int64{"version": version})
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[RejectBlueprintResult](raw, "驳回蓝图")
}

func (c *apiClient) Undo(version int64) (*TownState, error) {
	raw, err := c.conn.Request(http.MethodPost, "/api/town/undo", map[string]int64{"version": version})
	if err != nil {
		return nil, err
	}
	return decodeEnvelope[TownState](raw, "回滚操作")
}

func extractAPIError(err error) (code, message string, ok bool) {
	var failure *webclient.Failure
	if !errors.As(err, &failure) {
		return "", "", false
	}
	var nested struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(failure.Raw, &nested) == nil && (nested.Error.Code != "" || nested.Error.Message != "") {
		return strings.TrimSpace(nested.Error.Code), strings.TrimSpace(nested.Error.Message), true
	}
	var flat struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(failure.Raw, &flat) == nil && strings.TrimSpace(flat.Error) != "" {
		return strings.TrimSpace(flat.Error), strings.TrimSpace(flat.Error), true
	}
	return "", "", false
}
