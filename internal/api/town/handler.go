package town

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

var (
	validAssetPathRe = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)
	allowedAssetExt  = map[string]bool{
		".glb":  true,
		".gltf": true,
		".bin":  true,
		".png":  true,
		".jpg":  true,
		".jpeg": true,
		".webp": true,
		".svg":  true,
		".json": true,
	}
)

// Handler serves the /api/town/* HTTP endpoints.
type Handler struct {
	Store     *Store
	Activity  ActivitySource
	AssetsDir string
}

// NewHandler creates a Handler backed by store, read-only activity source, and <dataDir>/town/assets.
func NewHandler(store *Store, activity ActivitySource, dataDir string) *Handler {
	return &Handler{
		Store:     store,
		Activity:  activity,
		AssetsDir: filepath.Join(dataDir, "town", "assets"),
	}
}

// Mount registers all /town/* routes onto the authenticated /api router group.
func (h *Handler) Mount(apiGroup *gin.RouterGroup) {
	if apiGroup == nil || h == nil || h.Store == nil {
		return
	}
	t := apiGroup.Group("/town")
	t.GET("/state", h.GetState)
	t.GET("/catalog", h.GetCatalog)
	t.POST("/settle", h.Settle)
	t.GET("/chunks/:cx/:cz/terrain", h.GetChunkTerrain)
	t.POST("/buy", h.Buy)
	t.PATCH("/placements/:id", h.PatchPlacement)
	t.DELETE("/placements/:id", h.DeletePlacement)
	t.POST("/placements/:id/stash", h.StashPlacement)
	t.POST("/inventory/:id/place", h.PlaceInventory)
	t.POST("/layout/apply", h.ApplyLayout)
	t.PUT("/roads", h.UpdateRoads)
	t.POST("/districts/unlock", h.UnlockDistrict)
	t.PUT("/bindings/districts/:districtId", h.BindDistrict)
	t.PUT("/bindings/buildings/:buildingId", h.BindBuilding)
	t.POST("/undo", h.Undo)
	t.GET("/assets/*path", h.ServeAsset)
}

// GetState is strictly read-only with zero disk write side effects.
func (h *Handler) GetState(c *gin.Context) {
	state, err := h.Store.Snapshot()
	if err != nil {
		writeErr(c, err)
		return
	}
	if chunksParam := strings.TrimSpace(c.Query("chunks")); chunksParam != "" {
		state = filterStateByChunks(state, chunksParam)
	}
	etag := fmt.Sprintf(`"v%d"`, state.Version)
	c.Header("ETag", etag)
	c.JSON(http.StatusOK, gin.H{"data": state})
}

// GetCatalog returns the full 18-category, 207-model catalog.
func (h *Handler) GetCatalog(c *gin.Context) {
	cat := h.Store.Catalog()
	if cat == nil {
		writeErr(c, apiErr(http.StatusInternalServerError, "CATALOG_UNAVAILABLE", "catalog not loaded"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": cat})
}

// Settle explicitly triggers incremental activity settlement for floating-text replay.
func (h *Handler) Settle(c *gin.Context) {
	res, err := h.Store.Settle(c.Request.Context(), h.Activity)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, res.Version))
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// GetChunkTerrain returns the authoritative 16x16 terrain slice for (cx, cz).
func (h *Handler) GetChunkTerrain(c *gin.Context) {
	cx, err1 := strconv.Atoi(c.Param("cx"))
	cz, err2 := strconv.Atoi(c.Param("cz"))
	if err1 != nil || err2 != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "INVALID_CHUNK", "cx and cz must be integers in [0, 7]"))
		return
	}
	chunk, ok := h.Store.World().Chunk(cx, cz)
	if !ok {
		writeErr(c, apiErr(http.StatusBadRequest, "INVALID_CHUNK", "chunk coordinates out of range"))
		return
	}
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.Header("ETag", fmt.Sprintf(`"seed-%d-c%d-%d"`, chunk.Seed, cx, cz))
	c.JSON(http.StatusOK, gin.H{"data": chunk})
}

// Buy places a new building with operationId idempotency and optimistic version lock.
func (h *Handler) Buy(c *gin.Context) {
	var req BuyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, inst, err := h.Store.Buy(req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "placement": inst}})
}

// PatchPlacement moves, rotates, locks/unlocks, labels, or upgrades a building.
func (h *Handler) PatchPlacement(c *gin.Context) {
	var req PatchPlacementRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, inst, err := h.Store.PatchPlacement(c.Param("id"), req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "placement": inst}})
}

// DeletePlacement demolishes an unlocked building and refunds 50% invested credits.
func (h *Handler) DeletePlacement(c *gin.Context) {
	var body struct {
		Version *int64 `json:"version"`
	}
	_ = c.ShouldBindJSON(&body)
	ver := body.Version
	if ver == nil {
		ver = parseVersionHint(c)
	}
	state, refund, err := h.Store.DeletePlacement(c.Param("id"), ver)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "refundCredits": refund}})
}

// StashPlacement moves an unlocked building into the city inventory.
func (h *Handler) StashPlacement(c *gin.Context) {
	var body struct {
		Version *int64 `json:"version"`
	}
	_ = c.ShouldBindJSON(&body)
	ver := body.Version
	if ver == nil {
		ver = parseVersionHint(c)
	}
	state, stashed, err := h.Store.StashPlacement(c.Param("id"), ver)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "stashed": stashed}})
}

// PlaceInventory re-places a stashed building onto the map for free.
func (h *Handler) PlaceInventory(c *gin.Context) {
	var req PlaceInventoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, inst, err := h.Store.PlaceInventory(c.Param("id"), req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "placement": inst}})
}

// ApplyLayout atomically commits batch stashes, moves, and inventory placements.
func (h *Handler) ApplyLayout(c *gin.Context) {
	var req LayoutApplyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, err := h.Store.ApplyLayout(req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": state})
}

// UpdateRoads batch-lays or clears up to 64 road/bridge cells.
func (h *Handler) UpdateRoads(c *gin.Context) {
	var req RoadsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, cost, err := h.Store.UpdateRoads(req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "creditsSpent": cost}})
}

// UnlockDistrict purchases an adjacent 16x16 district.
func (h *Handler) UnlockDistrict(c *gin.Context) {
	var req UnlockDistrictRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, cost, err := h.Store.UnlockDistrict(req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "creditsSpent": cost}})
}

// BindDistrict binds or unbinds an unlocked district to a Roami projectId.
func (h *Handler) BindDistrict(c *gin.Context) {
	var req BindDistrictRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, err := h.Store.BindDistrict(c.Param("districtId"), req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": state})
}

// BindBuilding binds or unbinds a placed building to a Roami project or swarm.
func (h *Handler) BindBuilding(c *gin.Context) {
	var req BindBuildingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, err := h.Store.BindBuilding(c.Param("buildingId"), req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": state})
}

// Undo restores the previous layout/balance snapshot without rolling back SettledDays.
func (h *Handler) Undo(c *gin.Context) {
	var body struct {
		Version *int64 `json:"version"`
	}
	_ = c.ShouldBindJSON(&body)
	ver := body.Version
	if ver == nil {
		ver = parseVersionHint(c)
	}
	state, err := h.Store.Undo(ver)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": state})
}

// ServeAsset serves whitelisted static assets from <dataDir>/town/assets/ with strict path-traversal guards.
func (h *Handler) ServeAsset(c *gin.Context) {
	// Reject traversal patterns on both raw and parsed paths before Gin/filepath cleans them.
	if strings.Contains(c.Request.URL.RawPath, "..") || strings.Contains(strings.ToLower(c.Request.URL.RawPath), "%2e") ||
		strings.Contains(c.Request.URL.Path, "..") {
		writeErr(c, apiErr(http.StatusBadRequest, "INVALID_ASSET_PATH", "path traversal is not allowed"))
		return
	}
	rel := strings.TrimPrefix(c.Param("path"), "/")
	if rel == "" || strings.Contains(rel, "..") || strings.Contains(rel, "\\") || !validAssetPathRe.MatchString(rel) {
		writeErr(c, apiErr(http.StatusBadRequest, "INVALID_ASSET_PATH", "invalid asset path"))
		return
	}
	ext := strings.ToLower(filepath.Ext(rel))
	if !allowedAssetExt[ext] {
		writeErr(c, apiErr(http.StatusForbidden, "DISALLOWED_ASSET_TYPE", "asset file extension is not whitelisted"))
		return
	}

	baseAbs, err := filepath.Abs(h.AssetsDir)
	if err != nil {
		writeErr(c, apiErr(http.StatusInternalServerError, "ASSET_DIR_ERROR", err.Error()))
		return
	}
	full := filepath.Clean(filepath.Join(baseAbs, filepath.FromSlash(rel)))
	if full != baseAbs && !strings.HasPrefix(full, baseAbs+string(filepath.Separator)) {
		writeErr(c, apiErr(http.StatusBadRequest, "INVALID_ASSET_PATH", "asset path escapes assets root"))
		return
	}

	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		writeErr(c, apiErr(http.StatusNotFound, "ASSET_NOT_FOUND", "asset not found"))
		return
	}

	// Verify symlinks cannot escape AssetsDir (fail-closed on any resolution error).
	realBase, err1 := filepath.EvalSymlinks(baseAbs)
	realFull, err2 := filepath.EvalSymlinks(full)
	if err1 != nil || err2 != nil {
		writeErr(c, apiErr(http.StatusForbidden, "INVALID_ASSET_PATH", "cannot resolve asset path"))
		return
	}
	if realFull != realBase && !strings.HasPrefix(realFull, realBase+string(filepath.Separator)) {
		writeErr(c, apiErr(http.StatusForbidden, "INVALID_ASSET_PATH", "symlink escapes assets root"))
		return
	}

	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.File(full)
}

func parseVersionHint(c *gin.Context) *int64 {
	if raw := strings.TrimSpace(c.Query("version")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return &v
		}
	}
	if ifMatch := strings.TrimSpace(c.GetHeader("If-Match")); ifMatch != "" {
		trimmed := strings.Trim(ifMatch, `"`)
		trimmed = strings.TrimPrefix(trimmed, "v")
		if v, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return &v
		}
	}
	return nil
}

func filterStateByChunks(state TownState, chunksParam string) TownState {
	allowed := map[string]bool{}
	for _, token := range strings.Split(chunksParam, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if !strings.HasPrefix(token, "chunk_") {
			token = "chunk_" + token
		}
		if _, _, ok := ParseDistrictID(token); ok {
			allowed[token] = true
		}
	}
	if len(allowed) == 0 {
		return state
	}
	filteredRoads := make([]RoadCell, 0, len(state.Roads))
	for _, r := range state.Roads {
		if allowed[DistrictID(r.X/ChunkSize, r.Z/ChunkSize)] {
			filteredRoads = append(filteredRoads, r)
		}
	}
	filteredPlacements := make([]BuildingInstance, 0, len(state.Placements))
	for _, b := range state.Placements {
		if allowed[DistrictID(b.X/ChunkSize, b.Z/ChunkSize)] {
			filteredPlacements = append(filteredPlacements, b)
		}
	}
	state.Roads = filteredRoads
	state.Placements = filteredPlacements
	return state
}

func writeErr(c *gin.Context, err error) {
	var ae *APIError
	if errors.As(err, &ae) {
		c.JSON(ae.Status, gin.H{"error": gin.H{"code": ae.Code, "message": ae.Message}})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL", "message": err.Error()}})
}
