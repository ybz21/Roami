// Package sdkapi exposes the HTTP control plane for remote Roami Agent UI SDK clients.
package sdkapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/api/respond"
	"github.com/ybz21/Roami/internal/sdk"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/worktree"
)

type SessionRecord struct {
	ID                string                   `json:"sessionId"`
	Owner             sdk.Principal            `json:"-"`
	ScopeKey          string                   `json:"scopeKey,omitempty"`
	Title             string                   `json:"title"`
	WorkspaceID       string                   `json:"workspaceId"`
	Agent             string                   `json:"agent"`
	Model             string                   `json:"model,omitempty"`
	Workdir           string                   `json:"workdir"`
	Branch            string                   `json:"branch,omitempty"`
	Folders           []sdk.FolderMount        `json:"folders"`
	Skills            []sdk.SkillInput         `json:"skills"`
	MCPs              []sdk.MCPServerInput     `json:"mcps"`
	ContextEnvelope   map[string]any           `json:"contextEnvelope,omitempty"`
	Generation        int                      `json:"generation"`
	ProviderSessionID string                   `json:"providerSessionId,omitempty"`
	TranscriptRoot    string                   `json:"-"`
	State             string                   `json:"state"`
	Overlay           *sdk.MaterializedOverlay `json:"overlay"`
	NativeSession     bool                     `json:"nativeSession"`
	LastActiveAt      time.Time                `json:"lastActiveAt"`
	CreatedAt         time.Time                `json:"createdAt"`
}

// TranscriptDelegate resolves real agent conversation transcripts for an SDK session.
type TranscriptDelegate interface {
	ClaudeTranscript(c *gin.Context)
	ClaudeTranscriptFromRoot(c *gin.Context, projectsRoot, workdir, providerSessionID string)
	CodexTranscript(c *gin.Context)
	OpenCodeTranscript(c *gin.Context)
	PiTranscript(c *gin.Context)
	MCodeTranscript(c *gin.Context)
	AntigravityTranscript(c *gin.Context)
}

// Handler serves /api/sdk/* endpoints for remote third-party UI SDKs.
type Handler struct {
	Auth          *auth.Auth
	Config        config.SDK
	DataDir       string
	Version       string
	Store         *sdk.StateStore
	Workspaces    *sdk.WorkspaceStore
	Worktree      *worktree.Service
	NativeBackend sessionbackend.SessionBackend
	Transcripts   TranscriptDelegate

	cfgMu    sync.RWMutex
	mu       sync.RWMutex
	sessions map[string]*SessionRecord
}

// CurrentConfig returns a snapshot of the live SDK configuration.
func (h *Handler) CurrentConfig() config.SDK {
	h.cfgMu.RLock()
	defer h.cfgMu.RUnlock()
	return h.Config
}

// UpdateConfig hot-reloads the live SDK configuration in memory.
func (h *Handler) UpdateConfig(next config.SDK) {
	h.cfgMu.Lock()
	h.Config = next
	h.cfgMu.Unlock()
}

func NewHandler(a *auth.Auth, cfg config.SDK, dataDir, version string, wt *worktree.Service, native sessionbackend.SessionBackend) *Handler {
	var store *sdk.StateStore
	if strings.TrimSpace(dataDir) != "" {
		if opened, err := sdk.OpenStateStore(dataDir); err == nil {
			store = opened
		}
	}
	return &Handler{
		Auth:          a,
		Config:        cfg,
		DataDir:       dataDir,
		Version:       version,
		Store:         store,
		Workspaces:    sdk.NewWorkspaceStoreWithDB(dataDir, store),
		Worktree:      wt,
		NativeBackend: native,
		sessions:      make(map[string]*SessionRecord),
	}
}

// Health GET /api/sdk/health — allows a remote SDK client to probe server URL reachability and capabilities.
func (h *Handler) Health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"ok":             true,
		"sdkVersion":     "1.0.0",
		"roamiVersion":   h.Version,
		"nativeTerminal": h.NativeBackend != nil,
		"agents":         len(agent.Descriptors()) + 1,
		"serverTime":     time.Now().UTC().Format(time.RFC3339),
	}})
}

// IssueToken POST /api/sdk/tokens — called by a third-party BFF (with Master SDK API Key)
// or by an already-authenticated admin session to mint a scoped EmbedToken.
func (h *Handler) IssueToken(c *gin.Context) {
	authedByKey := false
	if key := strings.TrimSpace(c.GetHeader("X-Roami-SDK-Key")); key != "" && h.Auth.VerifySDKAPIKey(key) {
		authedByKey = true
	} else if raw := strings.TrimSpace(c.GetHeader("Authorization")); len(raw) > 7 && strings.EqualFold(raw[:7], "Bearer ") {
		if h.Auth.VerifySDKAPIKey(raw[7:]) {
			authedByKey = true
		}
	}
	authedByAdmin := auth.IsInternal(c.Request)
	if !authedByKey && !authedByAdmin {
		if tok, err := c.Cookie(auth.CookieName); err == nil && tok != "" {
			// Verify via a lightweight helper check: delegate to VerifyAdminCookie if needed.
			authedByAdmin = h.Auth.VerifyCookieToken(tok)
		}
	}
	cfg := h.CurrentConfig()
	if !authedByKey && !authedByAdmin {
		msg := "valid SDK API key or admin session required"
		if strings.TrimSpace(cfg.APIKey) == "" {
			msg = "SDK API key is not configured on this Roami server; configure sdk.api_key in Settings > Agent UI SDK or config.yaml"
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED", "message": msg}})
		return
	}

	var req struct {
		Subject              string            `json:"subject"`
		AppID                string            `json:"appId"`
		TenantID             string            `json:"tenantId"`
		TTLSeconds           int               `json:"ttlSeconds"`
		Scopes               []string          `json:"scopes"`
		AllowedAgents        []string          `json:"allowedAgents"`
		DefaultAgent         string            `json:"defaultAgent"`
		AllowedRoots         []string          `json:"allowedRoots"`
		AllowCreateEphemeral *bool             `json:"allowCreateEphemeral"`
		AllowWorktree        *bool             `json:"allowWorktree"`
		MaxUploadBytes       int64             `json:"maxUploadBytes"`
		ReadOnly             bool              `json:"readOnly"`
		AllowInlineSkills    *bool             `json:"allowInlineSkills"`
		AllowedMCPHosts      []string          `json:"allowedMcpHosts"`
		AllowedStdioTemplate []string          `json:"allowedStdioTemplates"`
		PinnedSkills         []string          `json:"pinnedSkills"`
		PinnedMCPs           []string          `json:"pinnedMcps"`
		SecretBindings       map[string]string `json:"secretBindings"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}

	// Narrow requested roots against server-configured AllowedRoots if set.
	roots := req.AllowedRoots
	if len(roots) == 0 {
		roots = append([]string(nil), cfg.AllowedRoots...)
	} else if len(cfg.AllowedRoots) > 0 {
		for _, r := range roots {
			if _, err := sdk.ValidatePathWithinRoots(r, cfg.AllowedRoots); err != nil {
				c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "FORBIDDEN_BY_POLICY", "message": "requested root exceeds server allowed_roots"}})
				return
			}
		}
	}

	mcpHosts := req.AllowedMCPHosts
	if len(mcpHosts) == 0 {
		mcpHosts = append([]string(nil), cfg.AllowedMCPHosts...)
	}
	maxUpload := req.MaxUploadBytes
	if maxUpload <= 0 || (cfg.MaxUploadBytes > 0 && maxUpload > cfg.MaxUploadBytes) {
		maxUpload = cfg.MaxUploadBytes
	}
	allowEphemeral := true
	if req.AllowCreateEphemeral != nil {
		allowEphemeral = *req.AllowCreateEphemeral
	}
	allowWorktree := true
	if req.AllowWorktree != nil {
		allowWorktree = *req.AllowWorktree
	}
	allowInlineSkills := true
	if req.AllowInlineSkills != nil {
		allowInlineSkills = *req.AllowInlineSkills
	}

	claims := auth.SDKClaims{
		Subject:              req.Subject,
		AppID:                req.AppID,
		TenantID:             req.TenantID,
		Scopes:               req.Scopes,
		AllowedAgents:        req.AllowedAgents,
		DefaultAgent:         req.DefaultAgent,
		AllowedRoots:         roots,
		AllowCreateEphemeral: allowEphemeral,
		AllowWorktree:        allowWorktree,
		MaxUploadBytes:       maxUpload,
		ReadOnly:             req.ReadOnly,
		AllowInlineSkills:    allowInlineSkills,
		AllowedMCPHosts:      mcpHosts,
		AllowedStdioTemplate: req.AllowedStdioTemplate,
		PinnedSkills:         req.PinnedSkills,
		PinnedMCPs:           req.PinnedMCPs,
		SecretBindings:       req.SecretBindings,
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	token, exp, err := h.Auth.IssueSDKToken(claims, ttl)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "TOKEN_ISSUE_FAILED", "message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"token":     token,
		"expiresAt": exp,
	}})
}

// IssueWSTicket POST /api/sdk/ws-ticket — mints a 30s single-use WebSocket ticket for remote terminal connections.
func (h *Handler) IssueWSTicket(c *gin.Context) {
	claims, _ := auth.SDKClaimsFromContext(c.Request.Context())
	if claims != nil && !claims.HasScope("terminal:attach") {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "FORBIDDEN_BY_POLICY", "message": "missing terminal:attach scope"}})
		return
	}
	ticket := h.Auth.IssueWSTicket(claims, 30*time.Second)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"ticket":    ticket,
		"expiresIn": 30,
	}})
}

// Agents GET /api/sdk/agents — dynamically exposes all host-registered agents filtered by EmbedToken policy.
func (h *Handler) Agents(c *gin.Context) {
	claims, _ := auth.SDKClaimsFromContext(c.Request.Context())
	type agentInfo struct {
		Kind                 string `json:"kind"`
		DisplayName          string `json:"displayName"`
		Command              string `json:"command,omitempty"`
		Interactive          bool   `json:"interactive"`
		Models               bool   `json:"models"`
		RenderedChat         bool   `json:"renderedChat"`
		HotReloadable        bool   `json:"hotReloadable"`
		RequiresScopedLaunch bool   `json:"requiresScopedLaunch,omitempty"`
		OverlayMode          string `json:"overlayMode"`
	}
	descriptors := agent.Descriptors()
	list := make([]agentInfo, 0, len(descriptors)+1)
	for _, d := range descriptors {
		if !claims.AllowsAgent(d.Kind) {
			continue
		}
		list = append(list, agentInfo{
			Kind:                 d.Kind,
			DisplayName:          d.DisplayName,
			Command:              d.Command,
			Interactive:          d.Interactive,
			Models:               d.Models,
			RenderedChat:         d.Interactive,
			HotReloadable:        sdk.IsHotReloadable(d.Kind),
			RequiresScopedLaunch: agentlifecycle.RequiresScopedLaunch(d.Kind),
			OverlayMode:          sdk.OverlayModeFor(d.Kind),
		})
	}
	if claims.AllowsAgent(nativeRuntimeAgentKind) {
		list = append(list, agentInfo{
			Kind:          nativeRuntimeAgentKind,
			DisplayName:   "Roami",
			Interactive:   true,
			Models:        true,
			RenderedChat:  true,
			HotReloadable: sdk.IsHotReloadable(nativeRuntimeAgentKind),
			OverlayMode:   sdk.OverlayModeFor(nativeRuntimeAgentKind),
		})
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"agents": list}})
}

func (h *Handler) effectivePolicy(c *gin.Context) sdk.Policy {
	claims, ok := auth.SDKClaimsFromContext(c.Request.Context())
	if !ok {
		cfg := h.CurrentConfig()
		// Authenticated via admin cookie: derive defaults from server SDK config.
		roots := cfg.AllowedRoots
		if len(roots) == 0 {
			roots = []string{"*"}
		}
		return sdk.Policy{
			AllowedRoots:         roots,
			AllowCreateEphemeral: true,
			AllowWorktree:        true,
			MaxUploadBytes:       cfg.MaxUploadBytes,
			AllowInlineSkills:    true,
			AllowedMCPHosts:      cfg.AllowedMCPHosts,
		}
	}
	return sdk.Policy{
		AllowedRoots:          claims.AllowedRoots,
		AllowCreateEphemeral:  claims.AllowCreateEphemeral,
		AllowWorktree:         claims.AllowWorktree,
		MaxUploadBytes:        claims.MaxUploadBytes,
		ReadOnly:              claims.ReadOnly,
		AllowInlineSkills:     claims.AllowInlineSkills,
		AllowedMCPHosts:       claims.AllowedMCPHosts,
		AllowedStdioTemplates: claims.AllowedStdioTemplate,
		SecretBindings:        claims.SecretBindings,
	}
}

func writePolicyError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, sdk.ErrForbiddenPath):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "FORBIDDEN_BY_POLICY", "message": err.Error()}})
	case errors.Is(err, sdk.ErrMCPStdioForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "MCP_STDIO_FORBIDDEN", "message": err.Error()}})
	case errors.Is(err, sdk.ErrMCPHostForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "MCP_HOST_FORBIDDEN", "message": err.Error()}})
	case errors.Is(err, sdk.ErrReadOnlyWorkspace):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "WORKSPACE_READ_ONLY", "message": err.Error()}})
	case errors.Is(err, sdk.ErrUploadTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"code": "UPLOAD_TOO_LARGE", "message": err.Error()}})
	case errors.Is(err, sdk.ErrWorkspaceNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "WORKSPACE_NOT_FOUND", "message": err.Error()}})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
	}
}

// CreateWorkspace POST /api/sdk/workspaces — binds a host directory, materializes uploaded files,
// or creates an isolated Git worktree, along with mounted context folders.
func (h *Handler) CreateWorkspace(c *gin.Context) {
	var req sdk.WorkspaceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	owner := h.requestPrincipal(c)
	policy := h.effectivePolicy(c)
	rec, err := h.Workspaces.CreateForOwner(owner, req, policy)
	if err != nil {
		writePolicyError(c, err)
		return
	}
	// If worktree mode and worktree service is wired, materialize a real git worktree.
	if rec.Mode == "worktree" && h.Worktree != nil {
		branch := req.Branch
		if branch == "" {
			branch = "sdk/" + rec.ID
		}
		if wtResp, wtErr := h.Worktree.Create(c.Request.Context(), worktree.CreateReq{
			Dir:     rec.Workdir,
			Branch:  branch,
			Base:    req.BaseBranch,
			Dirname: rec.ID,
		}); wtErr == nil && wtResp.Path != "" {
			rec.Workdir = wtResp.Path
			rec.Branch = wtResp.Branch
			if h.Store != nil {
				_ = h.Store.SaveWorkspace(owner, rec)
			}
		}
	}
	files, _ := h.Workspaces.ListFilesForOwner(owner, rec.ID)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"workspace": rec,
		"files":     files,
	}})
}

// ListWorkspaceFiles GET /api/sdk/workspaces/:id/files
func (h *Handler) ListWorkspaceFiles(c *gin.Context) {
	id := c.Param("id")
	owner := h.requestPrincipal(c)
	rec, ok := h.Workspaces.GetForOwner(owner, id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "WORKSPACE_NOT_FOUND"}})
		return
	}
	files, err := h.Workspaces.ListFilesForOwner(owner, id)
	if err != nil {
		writePolicyError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"workspace": rec,
		"files":     files,
	}})
}

// PutWorkspaceFiles PUT /api/sdk/workspaces/:id/files — uploads additional files into a workspace.
func (h *Handler) PutWorkspaceFiles(c *gin.Context) {
	id := c.Param("id")
	owner := h.requestPrincipal(c)
	var req struct {
		Files []sdk.VirtualFileEntry `json:"files"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	policy := h.effectivePolicy(c)
	written, err := h.Workspaces.PutFilesForOwner(owner, id, req.Files, policy.MaxUploadBytes)
	if err != nil {
		writePolicyError(c, err)
		return
	}
	files, _ := h.Workspaces.ListFilesForOwner(owner, id)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"writtenBytes": written,
		"files":        files,
	}})
}

type createSessionRequest struct {
	Agent           string                `json:"agent"`
	Model           string                `json:"model,omitempty"`
	ScopeKey        string                `json:"scopeKey,omitempty"`
	Title           string                `json:"title,omitempty"`
	WorkspaceID     string                `json:"workspaceId,omitempty"`
	Workspace       *sdk.WorkspaceRequest `json:"workspace,omitempty"`
	Folders         []sdk.FolderMount     `json:"folders,omitempty"`
	Skills          []sdk.SkillInput      `json:"skills,omitempty"`
	MCPs            []sdk.MCPServerInput  `json:"mcps,omitempty"`
	ContextEnvelope map[string]any        `json:"contextEnvelope,omitempty"`
	Label           string                `json:"label,omitempty"`
	Prompt          string                `json:"prompt,omitempty"`
}

func newSDKSessionID() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return fmt.Sprintf("sdk-%s-%s", time.Now().Format("20060102-150405"), hex.EncodeToString(b))
}

// CreateSession POST /api/sdk/sessions — atomically validates policy, materializes overlay,
// and starts the selected agent in an isolated session.
func (h *Handler) CreateSession(c *gin.Context) {
	var req createSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	rec, ok := h.createOwnedSession(c, req)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rec})
}

func (h *Handler) launchAgentInNativePane(ctx context.Context, sessionID string, plan *preparedNativeLaunch, model string, overlay *sdk.MaterializedOverlay, prompt string) {
	cmd := buildNativeLaunchCommand(plan, model, overlay, prompt)
	if cmd == "" {
		return
	}
	_, _ = h.NativeBackend.Submit(ctx, sessionbackend.Target{SessionID: sessionID}, sessionbackend.SubmitReq{
		RequestID:   "launch-" + sessionID,
		Payload:     cmd,
		SubmitEnter: true,
	})
}

// SendMessage POST /api/sdk/sessions/:id/messages — delivers a user prompt to the active SDK session
// (auto-waking a hibernated/restarted session if needed).
func (h *Handler) SendMessage(c *gin.Context) {
	owner := h.requestPrincipal(c)
	rec, ok := h.loadSessionForOwner(owner, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	var req struct {
		Text      string `json:"text"`
		RequestID string `json:"requestId,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Text) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "text is required"}})
		return
	}
	reqID := strings.TrimSpace(req.RequestID)
	if reqID == "" {
		reqID = fmt.Sprintf("msg-%d", time.Now().UnixNano())
	}

	policy := h.effectivePolicy(c)
	h.ensureRuntimeRunning(c.Request.Context(), rec, policy, true)

	// Auto-generate a clean short title from the first prompt when untitled.
	h.mu.Lock()
	if rec.Title == "" || strings.HasPrefix(rec.Title, "sdk:") || rec.Title == "新对话" {
		rec.Title = deriveSessionTitle(req.Text)
	}
	rec.LastActiveAt = time.Now().UTC()
	h.mu.Unlock()
	h.persistSession(rec)

	delivered := false
	if rec.NativeSession && h.NativeBackend != nil {
		if _, err := h.NativeBackend.Submit(c.Request.Context(), sessionbackend.Target{SessionID: rec.ID}, sessionbackend.SubmitReq{
			RequestID:      reqID,
			Payload:        req.Text,
			SubmitEnter:    true,
			BracketedPaste: strings.Contains(req.Text, "\n"),
		}); err == nil {
			delivered = true
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"sessionId": rec.ID,
		"requestId": reqID,
		"delivered": delivered,
		"agent":     rec.Agent,
		"title":     rec.Title,
	}})
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// GetSession GET /api/sdk/sessions/:id
func (h *Handler) GetSession(c *gin.Context) {
	owner := h.requestPrincipal(c)
	rec, ok := h.loadSessionForOwner(owner, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	h.refreshRuntimeState(c.Request.Context(), rec)
	c.JSON(http.StatusOK, gin.H{"data": rec})
}

// Transcript GET /api/sdk/sessions/:id/transcript — reads from the session's isolated per-user
// transcript directory (works even when the session is hibernated, never touching host ~/.claude).
func (h *Handler) Transcript(c *gin.Context) {
	owner := h.requestPrincipal(c)
	rec, ok := h.loadSessionForOwner(owner, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	if h.Transcripts == nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []any{}, "nextOffset": 0, "file": ""}})
		return
	}
	kind := normalizeAgentKind(rec.Agent)
	if kind == "claude" && rec.TranscriptRoot != "" {
		h.Transcripts.ClaudeTranscriptFromRoot(c, rec.TranscriptRoot, rec.Workdir, rec.ProviderSessionID)
		return
	}
	if !rec.NativeSession {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []any{}, "nextOffset": 0, "file": ""}})
		return
	}
	c.Params = append(c.Params, gin.Param{Key: "name", Value: rec.ID})
	switch kind {
	case "claude":
		h.Transcripts.ClaudeTranscript(c)
	case "codex":
		h.Transcripts.CodexTranscript(c)
	case "opencode":
		h.Transcripts.OpenCodeTranscript(c)
	case "pi":
		h.Transcripts.PiTranscript(c)
	case "mcode":
		h.Transcripts.MCodeTranscript(c)
	case "antigravity":
		h.Transcripts.AntigravityTranscript(c)
	default:
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []any{}, "nextOffset": 0, "file": ""}})
	}
}

// SwitchAgent POST /api/sdk/sessions/:id/switch-agent — switches to a new agent while keeping
// the same workspace, folders, skills, and MCPs.
func (h *Handler) SwitchAgent(c *gin.Context) {
	owner := h.requestPrincipal(c)
	prevID := c.Param("id")
	prev, ok := h.loadSessionForOwner(owner, prevID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	var req struct {
		Agent        string `json:"agent"`
		Model        string `json:"model,omitempty"`
		Strategy     string `json:"strategy,omitempty"` // "clean" | "handoff"
		HandoffBrief string `json:"handoffBrief,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Agent) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "agent is required"}})
		return
	}
	targetAgent := normalizeAgentKind(req.Agent)
	if !isRegisteredAgent(targetAgent) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "UNKNOWN_AGENT_KIND", "message": fmt.Sprintf("agent %q is not registered", targetAgent)}})
		return
	}
	claims, _ := auth.SDKClaimsFromContext(c.Request.Context())
	if !claims.AllowsAgent(targetAgent) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "FORBIDDEN_BY_POLICY", "message": "agent not allowed"}})
		return
	}
	var launchPlan *preparedNativeLaunch
	if h.NativeBackend != nil && targetAgent != nativeRuntimeAgentKind {
		var prepErr error
		launchPlan, prepErr = h.prepareNativeLaunch(c.Request.Context(), targetAgent, req.Model, prev.Workdir)
		if prepErr != nil {
			respond.LifecycleError(c, prepErr)
			return
		}
	}
	policy := h.effectivePolicy(c)
	newID := newSDKSessionID()
	providerID := newProviderUUID()
	mergedSkills, mergedMCPs := h.mergeWithUserLibrary(owner, prev.Skills, prev.MCPs)
	overlay, err := sdk.Materialize(h.DataDir, sdk.OverlaySpec{
		SessionID:         newID,
		Owner:             owner,
		DataDir:           h.DataDir,
		ProviderSessionID: providerID,
		Agent:             targetAgent,
		Model:             req.Model,
		Workdir:           prev.Workdir,
		Folders:           prev.Folders,
		Skills:            mergedSkills,
		MCPs:              mergedMCPs,
	}, policy.SecretBindings)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "OVERLAY_FAILED", "message": err.Error()}})
		return
	}

	nativeStarted := false
	if h.NativeBackend != nil && targetAgent != nativeRuntimeAgentKind {
		paneEnv := mergeLaunchEnv(overlay, launchPlan.scopedEnv)
		_, err := h.NativeBackend.Create(c.Request.Context(), sessionbackend.CreateSpec{
			SessionID:  newID,
			Label:      fmt.Sprintf("sdk:%s", targetAgent),
			Dir:        prev.Workdir,
			Env:        paneEnv,
			LoginShell: true,
		})
		if err == nil {
			nativeStarted = true
			prompt := ""
			if req.Strategy == "handoff" && strings.TrimSpace(req.HandoffBrief) != "" {
				prompt = req.HandoffBrief
			}
			h.launchAgentInNativePane(c.Request.Context(), newID, launchPlan, req.Model, overlay, prompt)
		}
	}

	now := time.Now().UTC()
	state := "created"
	if nativeStarted {
		state = "running"
	}
	rec := &SessionRecord{
		ID:                newID,
		Owner:             owner,
		ScopeKey:          prev.ScopeKey,
		Title:             prev.Title,
		WorkspaceID:       prev.WorkspaceID,
		Agent:             targetAgent,
		Model:             req.Model,
		Workdir:           prev.Workdir,
		Branch:            prev.Branch,
		Folders:           prev.Folders,
		Skills:            prev.Skills,
		MCPs:              prev.MCPs,
		ContextEnvelope:   prev.ContextEnvelope,
		Generation:        1,
		ProviderSessionID: providerID,
		TranscriptRoot:    overlay.TranscriptRoot,
		State:             state,
		Overlay:           overlay,
		NativeSession:     nativeStarted,
		LastActiveAt:      now,
		CreatedAt:         now,
	}
	h.mu.Lock()
	h.sessions[newID] = rec
	h.mu.Unlock()
	h.persistSession(rec)
	h.enforcePerUserActiveLimit(c.Request.Context(), owner, newID)

	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"session":           rec,
		"previousSessionId": prevID,
		"strategy":          req.Strategy,
	}})
}

// UpdateOverlay PATCH /api/sdk/sessions/:id/overlay — dynamically updates session skills/MCPs/folders.
func (h *Handler) UpdateOverlay(c *gin.Context) {
	owner := h.requestPrincipal(c)
	rec, ok := h.loadSessionForOwner(owner, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	var req struct {
		Skills []sdk.SkillInput     `json:"skills,omitempty"`
		MCPs   []sdk.MCPServerInput `json:"mcps,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	policy := h.effectivePolicy(c)
	skills := rec.Skills
	if req.Skills != nil {
		for _, s := range req.Skills {
			if err := sdk.ValidateSkill(s, policy); err != nil {
				writePolicyError(c, err)
				return
			}
		}
		skills = req.Skills
	}
	mcps := rec.MCPs
	if req.MCPs != nil {
		for _, m := range req.MCPs {
			if err := sdk.ValidateMCP(m, policy); err != nil {
				writePolicyError(c, err)
				return
			}
		}
		mcps = req.MCPs
	}

	mergedSkills, mergedMCPs := h.mergeWithUserLibrary(owner, skills, mcps)
	overlay, err := sdk.Materialize(h.DataDir, sdk.OverlaySpec{
		SessionID:         rec.ID,
		Owner:             owner,
		DataDir:           h.DataDir,
		ProviderSessionID: rec.ProviderSessionID,
		Agent:             rec.Agent,
		Model:             rec.Model,
		Workdir:           rec.Workdir,
		Folders:           rec.Folders,
		Skills:            mergedSkills,
		MCPs:              mergedMCPs,
	}, policy.SecretBindings)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "OVERLAY_FAILED", "message": err.Error()}})
		return
	}

	h.mu.Lock()
	rec.Skills = skills
	rec.MCPs = mcps
	rec.Overlay = overlay
	rec.TranscriptRoot = overlay.TranscriptRoot
	rec.LastActiveAt = time.Now().UTC()
	h.mu.Unlock()
	h.persistSession(rec)

	applied := "restart_required"
	if overlay.HotReloadable {
		applied = "hot"
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"applied": applied,
		"overlay": overlay,
		"session": rec,
	}})
}

// DeleteSession DELETE /api/sdk/sessions/:id — kills the native session, marks it deleted, and removes its overlay.
func (h *Handler) DeleteSession(c *gin.Context) {
	owner := h.requestPrincipal(c)
	id := c.Param("id")
	rec, ok := h.loadSessionForOwner(owner, id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	h.mu.Lock()
	delete(h.sessions, id)
	h.mu.Unlock()
	if h.Store != nil {
		_ = h.Store.DeleteSession(owner, id)
	}
	if rec.NativeSession && h.NativeBackend != nil {
		_ = h.NativeBackend.Close(c.Request.Context(), rec.ID)
	}
	_ = sdk.Cleanup(h.DataDir, rec.ID)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"deleted": true, "sessionId": id}})
}
