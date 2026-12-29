package town

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	defaultVariantCacheMaxBytes = 200 * 1024 * 1024 // 200 MB LRU cap for variants/{detail,pbr,motion}
	maxSingleVariantBytes       = 32 * 1024 * 1024  // 32 MB safety cap per fetched GLB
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
	allowedAssetPrefixes = []string{
		"models/",
		"variants/detail/",
		"variants/pbr/",
		"variants/motion/",
		"icons/",
		"characters/",
	}
	variantAssetPrefixes = []string{
		"variants/detail/",
		"variants/pbr/",
		"variants/motion/",
	}
)

// Handler serves the /api/town/* HTTP endpoints.
type Handler struct {
	Store               *Store
	Activity            ActivitySource
	Tunnel              *TunnelClient
	AssetsDir           string
	VariantUpstream     string
	VariantCacheMaxByte int64
	HTTPClient          *http.Client
	variantMu           sync.Mutex
}

// NewHandler creates a Handler backed by store, read-only activity source, and <dataDir>/town/assets.
func NewHandler(store *Store, activity ActivitySource, dataDir string) *Handler {
	return &Handler{
		Store:               store,
		Activity:            activity,
		Tunnel:              NewTunnelClient(store),
		AssetsDir:           filepath.Join(dataDir, "town", "assets"),
		VariantUpstream:     strings.TrimRight(strings.TrimSpace(os.Getenv("ROAMI_TOWN_ASSET_UPSTREAM")), "/"),
		VariantCacheMaxByte: defaultVariantCacheMaxBytes,
		HTTPClient:          &http.Client{Timeout: 15 * time.Second},
	}
}

// StartTunnel restores the outbound read-only tunnel if VisitingConfig was persisted as invite/public.
// When mode is "off" (default), this performs zero writes and launches no goroutines.
func (h *Handler) StartTunnel() {
	if h == nil || h.Store == nil || h.Tunnel == nil {
		return
	}
	_, cfg, err := h.Store.VisitingConfig()
	if err != nil || cfg.Mode == VisitingModeOff || cfg.RelayURL == "" {
		return
	}
	h.Tunnel.Reconcile(cfg)
}

// Close shuts down the outbound visiting tunnel if active.
func (h *Handler) Close() {
	if h != nil && h.Tunnel != nil {
		h.Tunnel.Close()
	}
}

func (h *Handler) notifyTunnel(state TownState) {
	if h != nil && h.Tunnel != nil {
		h.Tunnel.NotifyStateChanged(state)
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
	t.GET("/telemetry", h.GetTelemetry)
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
	t.POST("/blueprints", h.SubmitBlueprint)
	t.POST("/blueprints/:id/approve", h.ApproveBlueprint)
	t.POST("/blueprints/:id/reject", h.RejectBlueprint)
	t.POST("/undo", h.Undo)
	t.GET("/visiting", h.GetVisiting)
	t.PUT("/visiting", h.UpdateVisiting)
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
	h.notifyTunnel(state)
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
	h.notifyTunnel(state)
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
	h.notifyTunnel(state)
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
	h.notifyTunnel(state)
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
	h.notifyTunnel(state)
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
	h.notifyTunnel(state)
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
	h.notifyTunnel(state)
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
	h.notifyTunnel(state)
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

// GetTelemetry returns a strictly read-only, prompt-injection-sanitized city health report.
func (h *Handler) GetTelemetry(c *gin.Context) {
	telemetry, err := h.Store.Telemetry()
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, telemetry.Version))
	c.JSON(http.StatusOK, gin.H{"data": telemetry})
}

// SubmitBlueprint validates and queues a multi-op agent planner proposal.
func (h *Handler) SubmitBlueprint(c *gin.Context) {
	var req SubmitBlueprintRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	state, bp, err := h.Store.SubmitBlueprint(req)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusCreated, gin.H{"data": gin.H{"state": state, "blueprint": bp}})
}

// ApproveBlueprint enforces least-privilege planner guard, re-validates against latest state,
// captures an Undo snapshot, atomically executes all ops, and writes an audit record.
func (h *Handler) ApproveBlueprint(c *gin.Context) {
	// Least-privilege guard: planner credentials are strictly forbidden from approving blueprints.
	if strings.EqualFold(strings.TrimSpace(c.GetHeader(HeaderTownRole)), TownRolePlanner) {
		writeErr(c, apiErr(http.StatusForbidden, "FORBIDDEN_PLANNER_APPROVE", "planner credentials cannot approve blueprints"))
		return
	}
	var req ApproveBlueprintRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, bp, audit, err := h.Store.ApproveBlueprint(c.Param("id"), req.Version)
	if err != nil {
		writeErr(c, err)
		return
	}
	h.notifyTunnel(state)
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "blueprint": bp, "audit": audit}})
}

// RejectBlueprint removes a pending blueprint proposal and logs the rejection.
func (h *Handler) RejectBlueprint(c *gin.Context) {
	if strings.EqualFold(strings.TrimSpace(c.GetHeader(HeaderTownRole)), TownRolePlanner) {
		writeErr(c, apiErr(http.StatusForbidden, "FORBIDDEN_PLANNER_APPROVE", "planner credentials cannot reject blueprints"))
		return
	}
	var req RejectBlueprintRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	state, audit, err := h.Store.RejectBlueprint(c.Param("id"), req.Version)
	if err != nil {
		writeErr(c, err)
		return
	}
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"state": state, "rejectedId": c.Param("id"), "audit": audit}})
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
	h.notifyTunnel(state)
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": state})
}

// GetVisiting returns the persisted VisitingConfig and live outbound tunnel status without write side effects.
func (h *Handler) GetVisiting(c *gin.Context) {
	version, cfg, err := h.Store.VisitingConfig()
	if err != nil {
		writeErr(c, err)
		return
	}
	status := h.Tunnel.Status()
	status.Mode = cfg.Mode
	status.CityID = cfg.CityID
	status.RelayURL = cfg.RelayURL
	c.Header("ETag", fmt.Sprintf(`"v%d"`, version))
	c.JSON(http.StatusOK, gin.H{"data": VisitingResponse{
		Version: version,
		Config:  cfg,
		Status:  status,
	}})
}

// UpdateVisiting updates VisitingConfig with optimistic version locking and reconciles the outbound tunnel.
func (h *Handler) UpdateVisiting(c *gin.Context) {
	var req UpdateVisitingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, apiErr(http.StatusBadRequest, "BAD_JSON", err.Error()))
		return
	}
	if req.Version == nil {
		req.Version = parseVersionHint(c)
	}
	// If enabling visiting with blank relayUrl, default to this gateway's own /api/city-relay/host/register endpoint.
	if mode := strings.ToLower(strings.TrimSpace(req.Mode)); mode != "" && mode != VisitingModeOff {
		emptyRelay := req.RelayURL == nil || strings.TrimSpace(*req.RelayURL) == ""
		if emptyRelay && c.Request != nil && c.Request.Host != "" {
			scheme := "ws"
			if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
				scheme = "wss"
			}
			derived := fmt.Sprintf("%s://%s/api/city-relay/host/register", scheme, c.Request.Host)
			req.RelayURL = &derived
		}
	}
	state, cfg, err := h.Store.UpdateVisiting(req)
	if err != nil {
		writeErr(c, err)
		return
	}
	if h.Tunnel != nil {
		h.Tunnel.Reconcile(cfg)
	}
	status := h.Tunnel.Status()
	status.Mode = cfg.Mode
	status.CityID = cfg.CityID
	status.RelayURL = cfg.RelayURL
	c.Header("ETag", fmt.Sprintf(`"v%d"`, state.Version))
	c.JSON(http.StatusOK, gin.H{"data": VisitingResponse{
		Version: state.Version,
		Config:  cfg,
		Status:  status,
	}})
}

// ServeAsset serves whitelisted static assets from <dataDir>/town/assets/ with strict path-traversal guards.
// Supports base models/ as well as variants/{detail,pbr,motion}/* (with optional on-demand LRU proxy caching;
// missing variants return 404 so the frontend silently degrades).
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
	if !hasAllowedAssetPrefix(rel) {
		writeErr(c, apiErr(http.StatusForbidden, "DISALLOWED_ASSET_PATH", "asset path prefix is not whitelisted"))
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

	// Verify symlink containment on AssetsDir and existing parent chain BEFORE any disk write or touch.
	realBase, errBase := filepath.EvalSymlinks(baseAbs)
	if errBase != nil {
		writeErr(c, apiErr(http.StatusForbidden, "INVALID_ASSET_PATH", "cannot resolve assets root"))
		return
	}
	checkDir := filepath.Dir(full)
	for {
		if _, stErr := os.Stat(checkDir); stErr == nil {
			realDir, errDir := filepath.EvalSymlinks(checkDir)
			if errDir != nil || (realDir != realBase && !strings.HasPrefix(realDir, realBase+string(filepath.Separator))) {
				writeErr(c, apiErr(http.StatusForbidden, "INVALID_ASSET_PATH", "symlink escapes assets root"))
				return
			}
			break
		}
		parent := filepath.Dir(checkDir)
		if parent == checkDir {
			break
		}
		checkDir = parent
	}

	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		// On-demand proxy cache for variants/{detail,pbr,motion}/* when an upstream mirror is configured.
		if isVariantAssetPath(rel) && h.VariantUpstream != "" {
			if fetchedErr := h.fetchAndCacheVariant(baseAbs, full, rel); fetchedErr == nil {
				info, err = os.Stat(full)
			}
		}
		if err != nil || info == nil || info.IsDir() {
			writeErr(c, apiErr(http.StatusNotFound, "ASSET_NOT_FOUND", "asset not found"))
			return
		}
	}

	// Verify final resolved file cannot escape AssetsDir (fail-closed on any resolution error).
	realFull, err2 := filepath.EvalSymlinks(full)
	if err2 != nil {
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

func hasAllowedAssetPrefix(rel string) bool {
	for _, p := range allowedAssetPrefixes {
		if strings.HasPrefix(rel, p) && len(rel) > len(p) {
			return true
		}
	}
	return false
}

func isVariantAssetPath(rel string) bool {
	for _, p := range variantAssetPrefixes {
		if strings.HasPrefix(rel, p) && len(rel) > len(p) {
			return true
		}
	}
	return false
}

func (h *Handler) fetchAndCacheVariant(baseAbs, full, rel string) error {
	h.variantMu.Lock()
	defer h.variantMu.Unlock()

	if info, err := os.Stat(full); err == nil && !info.IsDir() {
		return nil
	}
	client := h.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	upstreamURL := strings.TrimRight(h.VariantUpstream, "/") + "/" + rel
	resp, err := client.Get(upstreamURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSingleVariantBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxSingleVariantBytes {
		return errors.New("invalid variant payload size")
	}
	if strings.EqualFold(filepath.Ext(rel), ".glb") {
		if len(data) < 12 || !bytes.Equal(data[:4], []byte("glTF")) {
			return errors.New("invalid GLB magic header")
		}
	}

	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	tmp := full + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, full); err != nil {
		_ = os.Remove(tmp)
		return err
	}

	maxBytes := h.VariantCacheMaxByte
	if maxBytes <= 0 {
		maxBytes = defaultVariantCacheMaxBytes
	}
	enforceVariantLRUCache(filepath.Join(baseAbs, "variants"), maxBytes, full)
	return nil
}

func enforceVariantLRUCache(variantsRoot string, maxBytes int64, keepPath string) {
	type cachedFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []cachedFile
	var total int64
	_ = filepath.Walk(variantsRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() || strings.HasSuffix(path, ".tmp") {
			return nil
		}
		files = append(files, cachedFile{path: path, size: info.Size(), modTime: info.ModTime()})
		total += info.Size()
		return nil
	})
	if total <= maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, f := range files {
		if total <= maxBytes {
			break
		}
		if f.path == keepPath {
			continue
		}
		if err := os.Remove(f.path); err == nil {
			total -= f.size
		}
	}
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
