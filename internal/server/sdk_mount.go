package server

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	sdkapi "github.com/ybz21/Roami/internal/api/sdk"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/terminal/pty"
	"github.com/ybz21/Roami/internal/worktree"
)

type sdkModule struct {
	mu      sync.RWMutex
	cfg     config.SDK
	cfgPath string
	mode    ServerMode
	auth    *auth.Auth
	handler *sdkapi.Handler
}

func newSDKModule() ServerModule {
	return &sdkModule{}
}

func (m *sdkModule) Name() string { return "sdk" }

func (m *sdkModule) currentConfig() config.SDK {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *sdkModule) Prepare(ctx MountContext) {
	m.mu.Lock()
	m.cfg = ctx.Config.SDK
	m.cfgPath = ctx.Config.ConfigPath
	m.mode = ctx.Mode
	m.auth = ctx.Auth
	m.mu.Unlock()

	if ctx.Auth != nil {
		ctx.Auth.SetSDKAPIKey(ctx.Config.SDK.APIKey)
	}
	var wt *worktree.Service
	var nativeBackend sessionbackend.SessionBackend
	if ctx.Mode == ModeStandalone {
		pty.SetAllowedOrigins(ctx.Config.SDK.AllowedOrigins)
		if ctx.API != nil {
			wt = ctx.API.WT
		}
		nativeBackend = ctx.Config.NativeSessionBackend
	}
	m.handler = sdkapi.NewHandler(
		ctx.Auth,
		ctx.Config.SDK,
		ctx.Config.DataDir,
		ctx.Config.Version,
		wt,
		nativeBackend,
	)
	if ctx.Config.ConfigPath != "" {
		m.handler.HomeDir = filepath.Dir(ctx.Config.ConfigPath)
	}
	if ctx.Mode == ModeStandalone && ctx.API != nil {
		m.handler.Transcripts = ctx.API
	}
}

func (m *sdkModule) Middleware(_ MountContext) []gin.HandlerFunc {
	return []gin.HandlerFunc{sdkCORSMiddleware(m.currentConfig)}
}

func (m *sdkModule) MountPublic(r *gin.Engine, _ MountContext) {
	if m.handler == nil {
		return
	}
	r.GET("/api/sdk/health", m.handler.Health)
	r.POST("/api/sdk/tokens", m.handler.IssueToken)
	r.GET("/embed/agent", sdkEmbedPage(m.currentConfig))
}

func (m *sdkModule) MountProtected(g *gin.RouterGroup, ctx MountContext) {
	if m.handler == nil {
		return
	}
	// Admin-only SDK configuration management (hot-reloads in memory on save).
	g.GET("/sdk/config", m.getConfig)
	g.PUT("/sdk/config", m.putConfig)

	if ctx.Mode != ModeStandalone {
		return
	}
	g.POST("/sdk/ws-ticket", m.handler.IssueWSTicket)
	g.GET("/sdk/agents", m.handler.Agents)
	g.POST("/sdk/workspaces", m.handler.CreateWorkspace)
	g.GET("/sdk/workspaces/:id/files", m.handler.ListWorkspaceFiles)
	g.PUT("/sdk/workspaces/:id/files", m.handler.PutWorkspaceFiles)
	g.GET("/sdk/workspaces/:id/file", m.handler.ReadWorkspaceFile)

	// Persistent session lifecycle & live inspection
	g.GET("/sdk/sessions", m.handler.ListSessions)
	g.POST("/sdk/sessions", m.handler.CreateSession)
	g.POST("/sdk/sessions/ensure", m.handler.EnsureSession)
	g.GET("/sdk/sessions/:id", m.handler.GetSession)
	g.PATCH("/sdk/sessions/:id", m.handler.PatchSession)
	g.GET("/sdk/sessions/:id/transcript", m.handler.Transcript)
	g.GET("/sdk/sessions/:id/tail", m.handler.TailSession)
	g.POST("/sdk/sessions/:id/messages", m.handler.SendMessage)
	g.POST("/sdk/sessions/:id/reset", m.handler.ResetSession)
	g.POST("/sdk/sessions/:id/interrupt", m.handler.InterruptSession)
	g.POST("/sdk/sessions/:id/switch-agent", m.handler.SwitchAgent)
	g.PATCH("/sdk/sessions/:id/overlay", m.handler.UpdateOverlay)
	g.DELETE("/sdk/sessions/:id", m.handler.DeleteSession)

	// Per-user uploaded Skill & imported MCP capability library
	g.GET("/sdk/skills", m.handler.ListSkills)
	g.POST("/sdk/skills/upload", m.handler.UploadSkill)
	g.PATCH("/sdk/skills/:id", m.handler.PatchSkill)
	g.DELETE("/sdk/skills/:id", m.handler.DeleteSkill)
	g.GET("/sdk/mcps", m.handler.ListMCPs)
	g.POST("/sdk/mcps/import", m.handler.ImportMCPs)
	g.PATCH("/sdk/mcps/:id", m.handler.PatchMCP)
	g.DELETE("/sdk/mcps/:id", m.handler.DeleteMCP)

	if ctx.API != nil {
		g.POST("/sdk/speech/transcribe", ctx.API.SpeechTranscribe)
	}
}

type sdkConfigView struct {
	Enabled         bool            `json:"enabled"`
	HasAPIKey       bool            `json:"hasApiKey"`
	APIKeyHint      string          `json:"apiKeyHint,omitempty"`
	AllowedOrigins  []string        `json:"allowedOrigins"`
	FrameAncestors  []string        `json:"frameAncestors"`
	AllowedRoots    []string        `json:"allowedRoots"`
	AllowedMCPHosts []string        `json:"allowedMcpHosts"`
	MaxUploadBytes  int64           `json:"maxUploadBytes"`
	ConfigPath      string          `json:"configPath,omitempty"`
	EnvOverrides    map[string]bool `json:"envOverrides"`
}

func requireAdminForSDKConfig(c *gin.Context) bool {
	if _, isEmbedToken := auth.SDKClaimsFromContext(c.Request.Context()); isEmbedToken {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "ADMIN_SESSION_REQUIRED", "message": "SDK configuration requires a Roami admin session"}})
		return false
	}
	return true
}

func maskAPIKeyHint(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return ""
	}
	if len(k) <= 8 {
		return "****"
	}
	return k[:6] + "…" + k[len(k)-4:]
}

func envPresent(keys ...string) bool {
	for _, k := range keys {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return true
		}
	}
	return false
}

func (m *sdkModule) buildView(cfg config.SDK, cfgPath string) sdkConfigView {
	ensureSlice := func(in []string) []string {
		if in == nil {
			return []string{}
		}
		return in
	}
	return sdkConfigView{
		Enabled:         cfg.Enabled,
		HasAPIKey:       strings.TrimSpace(cfg.APIKey) != "",
		APIKeyHint:      maskAPIKeyHint(cfg.APIKey),
		AllowedOrigins:  ensureSlice(cfg.AllowedOrigins),
		FrameAncestors:  ensureSlice(cfg.FrameAncestors),
		AllowedRoots:    ensureSlice(cfg.AllowedRoots),
		AllowedMCPHosts: ensureSlice(cfg.AllowedMCPHosts),
		MaxUploadBytes:  cfg.MaxUploadBytes,
		ConfigPath:      cfgPath,
		EnvOverrides: map[string]bool{
			"enabled":         envPresent("ROAMI_SDK_ENABLED", "ROAM_SDK_ENABLED"),
			"apiKey":          envPresent("ROAMI_SDK_API_KEY", "ROAM_SDK_API_KEY"),
			"allowedOrigins":  envPresent("ROAMI_SDK_ALLOWED_ORIGINS", "ROAM_SDK_ALLOWED_ORIGINS"),
			"frameAncestors":  envPresent("ROAMI_SDK_FRAME_ANCESTORS", "ROAM_SDK_FRAME_ANCESTORS"),
			"allowedRoots":    envPresent("ROAMI_SDK_ALLOWED_ROOTS", "ROAM_SDK_ALLOWED_ROOTS"),
			"allowedMcpHosts": envPresent("ROAMI_SDK_ALLOWED_MCP_HOSTS", "ROAM_SDK_ALLOWED_MCP_HOSTS"),
		},
	}
}

func (m *sdkModule) getConfig(c *gin.Context) {
	if !requireAdminForSDKConfig(c) {
		return
	}
	m.mu.RLock()
	cfg, cfgPath := m.cfg, m.cfgPath
	m.mu.RUnlock()
	c.JSON(http.StatusOK, gin.H{"data": m.buildView(cfg, cfgPath)})
}

func generateSDKAPIKey() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "rsk_" + hex.EncodeToString(b), nil
}

func (m *sdkModule) putConfig(c *gin.Context) {
	if !requireAdminForSDKConfig(c) {
		return
	}
	var body struct {
		Enabled         *bool    `json:"enabled"`
		APIKey          *string  `json:"apiKey"`
		GenerateAPIKey  bool     `json:"generateApiKey"`
		ClearAPIKey     bool     `json:"clearApiKey"`
		AllowedOrigins  []string `json:"allowedOrigins"`
		FrameAncestors  []string `json:"frameAncestors"`
		AllowedRoots    []string `json:"allowedRoots"`
		AllowedMCPHosts []string `json:"allowedMcpHosts"`
		MaxUploadBytes  *int64   `json:"maxUploadBytes"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}

	m.mu.RLock()
	next := m.cfg
	cfgPath := m.cfgPath
	mode := m.mode
	authSvc := m.auth
	m.mu.RUnlock()

	if body.Enabled != nil {
		next.Enabled = *body.Enabled
	}
	var generatedKey string
	switch {
	case body.GenerateAPIKey:
		k, err := generateSDKAPIKey()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "KEY_GENERATION_FAILED", "message": err.Error()}})
			return
		}
		generatedKey = k
		next.APIKey = k
	case body.ClearAPIKey:
		next.APIKey = ""
	case body.APIKey != nil:
		trimmed := strings.TrimSpace(*body.APIKey)
		if trimmed != "" {
			next.APIKey = trimmed
		}
	}
	if body.AllowedOrigins != nil {
		next.AllowedOrigins = config.CleanStringList(body.AllowedOrigins)
	}
	if body.FrameAncestors != nil {
		next.FrameAncestors = config.CleanStringList(body.FrameAncestors)
	}
	if body.AllowedRoots != nil {
		next.AllowedRoots = config.CleanStringList(body.AllowedRoots)
	}
	if body.AllowedMCPHosts != nil {
		next.AllowedMCPHosts = config.CleanStringList(body.AllowedMCPHosts)
	}
	if body.MaxUploadBytes != nil && *body.MaxUploadBytes > 0 {
		next.MaxUploadBytes = *body.MaxUploadBytes
	}
	if next.MaxUploadBytes <= 0 {
		next.MaxUploadBytes = 100 << 20
	}

	if cfgPath != "" {
		if err := config.SaveSDK(cfgPath, next); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "SAVE_FAILED", "message": err.Error()}})
			return
		}
	}

	// Hot-reload live auth, CORS/CSP, handler policy, and PTY allowed origins without restart.
	m.mu.Lock()
	m.cfg = next
	m.mu.Unlock()
	if authSvc != nil {
		authSvc.SetSDKAPIKey(next.APIKey)
	}
	if m.handler != nil {
		m.handler.UpdateConfig(next)
	}
	if mode == ModeStandalone {
		pty.SetAllowedOrigins(next.AllowedOrigins)
	}

	resp := gin.H{
		"saved":       true,
		"hotReloaded": true,
		"config":      m.buildView(next, cfgPath),
	}
	if generatedKey != "" {
		resp["generatedApiKey"] = generatedKey
	}
	c.JSON(http.StatusOK, gin.H{"data": resp})
}
