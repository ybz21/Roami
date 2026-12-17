package sdkapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/api/respond"
	"github.com/ybz21/Roami/internal/sdk"
	"github.com/ybz21/Roami/internal/server/auth"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

const defaultMaxActiveSessionsPerUser = 4

var ansiEscapeRe = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

// newProviderUUID generates a standards-compliant RFC 4122 UUIDv4 for Claude/Codex session IDs.
func newProviderUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(b[0:4]),
		hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]),
		hex.EncodeToString(b[8:10]),
		hex.EncodeToString(b[10:16]),
	)
}

func (h *Handler) requestPrincipal(c *gin.Context) sdk.Principal {
	if claims, ok := auth.SDKClaimsFromContext(c.Request.Context()); ok && claims != nil {
		return sdk.Principal{
			AppID:    claims.AppID,
			TenantID: claims.TenantID,
			UserID:   claims.Subject,
		}.Normalize()
	}
	return sdk.Principal{AppID: "default", TenantID: "default", UserID: "admin"}
}

func deriveSessionTitle(prompt string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(prompt, "\n", " "))
	if clean == "" {
		return "新对话"
	}
	runes := []rune(clean)
	if len(runes) > 28 {
		return string(runes[:28]) + "…"
	}
	return clean
}

func (h *Handler) toPersistedSession(rec *SessionRecord) *sdk.PersistedSession {
	return &sdk.PersistedSession{
		ID:                rec.ID,
		Owner:             rec.Owner.Normalize(),
		ScopeKey:          rec.ScopeKey,
		Title:             rec.Title,
		Agent:             rec.Agent,
		Model:             rec.Model,
		WorkspaceID:       rec.WorkspaceID,
		Workdir:           rec.Workdir,
		Branch:            rec.Branch,
		Folders:           rec.Folders,
		Skills:            rec.Skills,
		MCPs:              rec.MCPs,
		ContextEnvelope:   rec.ContextEnvelope,
		Generation:        rec.Generation,
		ProviderSessionID: rec.ProviderSessionID,
		RuntimePaneID:     rec.ID,
		TranscriptRoot:    rec.TranscriptRoot,
		State:             rec.State,
		LastActiveAt:      rec.LastActiveAt,
		CreatedAt:         rec.CreatedAt,
	}
}

func fromPersistedSession(p *sdk.PersistedSession) *SessionRecord {
	if p == nil {
		return nil
	}
	return &SessionRecord{
		ID:                p.ID,
		Owner:             p.Owner.Normalize(),
		ScopeKey:          p.ScopeKey,
		Title:             p.Title,
		WorkspaceID:       p.WorkspaceID,
		Agent:             p.Agent,
		Model:             p.Model,
		Workdir:           p.Workdir,
		Branch:            p.Branch,
		Folders:           p.Folders,
		Skills:            p.Skills,
		MCPs:              p.MCPs,
		ContextEnvelope:   p.ContextEnvelope,
		Generation:        p.Generation,
		ProviderSessionID: p.ProviderSessionID,
		TranscriptRoot:    p.TranscriptRoot,
		State:             p.State,
		NativeSession:     p.State == "running",
		LastActiveAt:      p.LastActiveAt,
		CreatedAt:         p.CreatedAt,
	}
}

func (h *Handler) persistSession(rec *SessionRecord) {
	if h.Store == nil || rec == nil {
		return
	}
	_ = h.Store.SaveSession(h.toPersistedSession(rec))
}

func (h *Handler) loadSessionForOwner(owner sdk.Principal, id string) (*SessionRecord, bool) {
	owner = owner.Normalize()
	h.mu.RLock()
	rec, ok := h.sessions[id]
	h.mu.RUnlock()
	if ok {
		if !rec.Owner.Equals(owner) {
			return nil, false
		}
		return rec, true
	}
	if h.Store == nil {
		return nil, false
	}
	persisted, err := h.Store.GetSession(owner, id)
	if err != nil || persisted == nil {
		return nil, false
	}
	loaded := fromPersistedSession(persisted)
	h.mu.Lock()
	h.sessions[id] = loaded
	h.mu.Unlock()
	return loaded, true
}

func (h *Handler) mergeWithUserLibrary(owner sdk.Principal, sessionSkills []sdk.SkillInput, sessionMCPs []sdk.MCPServerInput) ([]sdk.SkillInput, []sdk.MCPServerInput) {
	if h.Store == nil {
		return sessionSkills, sessionMCPs
	}
	userSkills, _ := h.Store.ListUserSkills(owner)
	userMCPs, _ := h.Store.ListUserMCPs(owner)
	return sdk.MergeOverlayCapabilities(sessionSkills, userSkills, sessionMCPs, userMCPs)
}

func (h *Handler) refreshRuntimeState(ctx context.Context, rec *SessionRecord) {
	if rec == nil || h.NativeBackend == nil || normalizeAgentKind(rec.Agent) == nativeRuntimeAgentKind {
		return
	}
	st, err := h.NativeBackend.Observe(ctx, rec.ID)
	alive := err == nil && st.Status == sessionbackend.StatusAlive
	h.mu.Lock()
	rec.NativeSession = alive
	if alive {
		rec.State = "running"
	} else if rec.State == "running" {
		rec.State = "hibernated"
	}
	h.mu.Unlock()
}

// CanAttachNativeSession reports whether an SDK EmbedToken / WS ticket may attach to
// sessionID's native Agent view. Only owned, registered non-shell SDK Agent sessions are allowed.
func (h *Handler) CanAttachNativeSession(claims *auth.SDKClaims, sessionID string) bool {
	if h == nil || claims == nil || !claims.HasScope("terminal:attach") {
		return false
	}
	owner := sdk.Principal{
		AppID:    claims.AppID,
		TenantID: claims.TenantID,
		UserID:   claims.Subject,
	}.Normalize()
	rec, ok := h.loadSessionForOwner(owner, sessionID)
	if !ok || rec == nil {
		return false
	}
	kind := normalizeAgentKind(rec.Agent)
	return kind != nativeRuntimeAgentKind && isRegisteredAgent(kind)
}

func (h *Handler) resolvedTranscriptRoot(agentKind, overlayRoot string) string {
	if strings.TrimSpace(overlayRoot) != "" {
		return overlayRoot
	}
	if normalizeAgentKind(agentKind) == "mcode" {
		return agentlifecycle.MCodeProfile(h.DataDir)
	}
	return ""
}

func (h *Handler) ensureRuntimeRunning(ctx context.Context, rec *SessionRecord, policy sdk.Policy, resume bool) {
	if rec == nil || h.NativeBackend == nil || normalizeAgentKind(rec.Agent) == nativeRuntimeAgentKind {
		return
	}
	if st, err := h.NativeBackend.Observe(ctx, rec.ID); err == nil {
		if st.Status == sessionbackend.StatusAlive {
			h.mu.Lock()
			rec.NativeSession = true
			rec.State = "running"
			h.mu.Unlock()
			return
		}
		// Clean up exited agent pane before restarting the agent process directly.
		_ = h.NativeBackend.Close(ctx, rec.ID)
	}

	plan, err := h.prepareNativeLaunch(ctx, rec.Agent, rec.Model, rec.Workdir)
	if err != nil {
		return
	}
	mergedSkills, mergedMCPs := h.mergeWithUserLibrary(rec.Owner, rec.Skills, rec.MCPs)
	overlay, err := sdk.Materialize(h.DataDir, sdk.OverlaySpec{
		SessionID:         rec.ID,
		Owner:             rec.Owner,
		DataDir:           h.DataDir,
		ProviderSessionID: rec.ProviderSessionID,
		Resume:            resume && rec.ProviderSessionID != "",
		Agent:             rec.Agent,
		Model:             rec.Model,
		Workdir:           rec.Workdir,
		Folders:           rec.Folders,
		Skills:            mergedSkills,
		MCPs:              mergedMCPs,
	}, policy.SecretBindings)
	if err != nil {
		return
	}
	label := rec.Title
	if strings.TrimSpace(label) == "" {
		label = fmt.Sprintf("sdk:%s", rec.Agent)
	}
	resumeID := ""
	if resume {
		resumeID = rec.ProviderSessionID
	}
	if started, err := h.startAgentNativePane(ctx, nativePaneLaunchOpts{
		SessionID: rec.ID,
		Owner:     rec.Owner,
		Policy:    policy,
		Label:     label,
		Workdir:   rec.Workdir,
		Folders:   rec.Folders,
		Plan:      plan,
		Model:     rec.Model,
		Overlay:   overlay,
		ResumeID:  resumeID,
	}); err == nil && started {
		h.mu.Lock()
		rec.Overlay = overlay
		rec.TranscriptRoot = h.resolvedTranscriptRoot(rec.Agent, overlay.TranscriptRoot)
		rec.NativeSession = true
		rec.State = "running"
		rec.LastActiveAt = time.Now().UTC()
		h.mu.Unlock()
		h.persistSession(rec)
		h.enforcePerUserActiveLimit(ctx, rec.Owner, rec.ID)
	}
}

func (h *Handler) enforcePerUserActiveLimit(ctx context.Context, owner sdk.Principal, keepID string) {
	if h.Store == nil || h.NativeBackend == nil {
		return
	}
	running, err := h.Store.ListRunningByOwner(owner)
	if err != nil || len(running) <= defaultMaxActiveSessionsPerUser {
		return
	}
	excess := len(running) - defaultMaxActiveSessionsPerUser
	for _, item := range running {
		if excess <= 0 {
			break
		}
		if item.ID == keepID {
			continue
		}
		_ = h.NativeBackend.Close(ctx, item.ID)
		item.State = "hibernated"
		_ = h.Store.SaveSession(item)
		h.mu.Lock()
		if cached, ok := h.sessions[item.ID]; ok {
			cached.State = "hibernated"
			cached.NativeSession = false
		}
		h.mu.Unlock()
		excess--
	}
}

func (h *Handler) createOwnedSession(c *gin.Context, req createSessionRequest) (*SessionRecord, bool) {
	owner := h.requestPrincipal(c)
	claims, _ := auth.SDKClaimsFromContext(c.Request.Context())
	agentKind := normalizeAgentKind(req.Agent)
	if agentKind == "" {
		if claims != nil && strings.TrimSpace(claims.DefaultAgent) != "" {
			agentKind = normalizeAgentKind(claims.DefaultAgent)
		} else {
			agentKind = defaultSDKAgentKind()
		}
	}
	if !isRegisteredAgent(agentKind) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "UNKNOWN_AGENT_KIND", "message": fmt.Sprintf("agent %q is not registered", agentKind)}})
		return nil, false
	}
	if !claims.AllowsAgent(agentKind) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "FORBIDDEN_BY_POLICY", "message": fmt.Sprintf("agent %q not allowed", agentKind)}})
		return nil, false
	}
	policy := h.effectivePolicy(c)
	if resolvedModel, mErr := h.resolveAgentModel(agentKind, req.Model); mErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "MODEL_NOT_CONFIGURED", "message": mErr.Error()}})
		return nil, false
	} else {
		req.Model = resolvedModel
	}
	for _, s := range req.Skills {
		if err := sdk.ValidateSkill(s, policy); err != nil {
			writePolicyError(c, err)
			return nil, false
		}
	}
	for _, m := range req.MCPs {
		if err := sdk.ValidateMCP(m, policy); err != nil {
			writePolicyError(c, err)
			return nil, false
		}
	}

	var launchPlan *preparedNativeLaunch
	if h.NativeBackend != nil && agentKind != nativeRuntimeAgentKind && agentlifecycle.RequiresScopedLaunch(agentKind) {
		var prepErr error
		launchPlan, prepErr = h.prepareNativeLaunch(c.Request.Context(), agentKind, req.Model, h.DataDir)
		if prepErr != nil {
			respond.LifecycleError(c, prepErr)
			return nil, false
		}
	}

	var ws *sdk.WorkspaceRecord
	if req.WorkspaceID != "" {
		var ok bool
		ws, ok = h.Workspaces.GetForOwner(owner, req.WorkspaceID)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "WORKSPACE_NOT_FOUND"}})
			return nil, false
		}
	} else {
		wsReq := sdk.WorkspaceRequest{Mode: "managed", Folders: req.Folders}
		if req.Workspace != nil {
			wsReq = *req.Workspace
			if len(wsReq.Folders) == 0 && len(req.Folders) > 0 {
				wsReq.Folders = req.Folders
			}
		}
		var err error
		ws, err = h.Workspaces.CreateForOwner(owner, wsReq, policy)
		if err != nil {
			writePolicyError(c, err)
			return nil, false
		}
	}

	sessID := newSDKSessionID()
	providerID := newProviderUUID()
	mergedSkills, mergedMCPs := h.mergeWithUserLibrary(owner, req.Skills, req.MCPs)
	overlay, err := sdk.Materialize(h.DataDir, sdk.OverlaySpec{
		SessionID:         sessID,
		Owner:             owner,
		DataDir:           h.DataDir,
		ProviderSessionID: providerID,
		Agent:             agentKind,
		Model:             req.Model,
		Workdir:           ws.Workdir,
		Folders:           ws.Folders,
		Skills:            mergedSkills,
		MCPs:              mergedMCPs,
	}, policy.SecretBindings)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "OVERLAY_FAILED", "message": err.Error()}})
		return nil, false
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Label)
	}
	if title == "" && strings.TrimSpace(req.Prompt) != "" {
		title = deriveSessionTitle(req.Prompt)
	}
	if title == "" {
		title = "新对话"
	}

	nativeStarted := false
	if h.NativeBackend != nil && agentKind != nativeRuntimeAgentKind {
		if launchPlan == nil {
			var prepErr error
			launchPlan, prepErr = h.prepareNativeLaunch(c.Request.Context(), agentKind, req.Model, ws.Workdir)
			if prepErr != nil {
				_ = sdk.Cleanup(h.DataDir, sessID)
				respond.LifecycleError(c, prepErr)
				return nil, false
			}
		}
		if started, err := h.startAgentNativePane(c.Request.Context(), nativePaneLaunchOpts{
			SessionID: sessID,
			Owner:     owner,
			Policy:    policy,
			Label:     fmt.Sprintf("sdk:%s", agentKind),
			Workdir:   ws.Workdir,
			Folders:   ws.Folders,
			Plan:      launchPlan,
			Model:     req.Model,
			Overlay:   overlay,
			Prompt:    req.Prompt,
		}); err == nil && started {
			nativeStarted = true
		}
	}

	now := time.Now().UTC()
	state := "created"
	if nativeStarted {
		state = "running"
	}
	rec := &SessionRecord{
		ID:                sessID,
		Owner:             owner,
		ScopeKey:          strings.TrimSpace(req.ScopeKey),
		Title:             title,
		WorkspaceID:       ws.ID,
		Agent:             agentKind,
		Model:             req.Model,
		Workdir:           ws.Workdir,
		Branch:            ws.Branch,
		Folders:           ws.Folders,
		Skills:            req.Skills,
		MCPs:              req.MCPs,
		ContextEnvelope:   req.ContextEnvelope,
		Generation:        1,
		ProviderSessionID: providerID,
		TranscriptRoot:    h.resolvedTranscriptRoot(agentKind, overlay.TranscriptRoot),
		State:             state,
		Overlay:           overlay,
		NativeSession:     nativeStarted,
		LastActiveAt:      now,
		CreatedAt:         now,
	}
	h.mu.Lock()
	h.sessions[sessID] = rec
	h.mu.Unlock()
	h.persistSession(rec)
	h.enforcePerUserActiveLimit(c.Request.Context(), owner, sessID)
	return rec, true
}

// EnsureSession POST /api/sdk/sessions/ensure — idempotently resumes an existing active session
// for (owner, scopeKey) or the user's most recent session, creating one only if none exists.
func (h *Handler) EnsureSession(c *gin.Context) {
	var req createSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	owner := h.requestPrincipal(c)
	if h.Store != nil {
		if existing, err := h.Store.FindActiveByScope(owner, req.ScopeKey); err == nil && existing != nil {
			rec, ok := h.loadSessionForOwner(owner, existing.ID)
			if ok {
				h.refreshRuntimeState(c.Request.Context(), rec)
				// Ensure the workspace & runtime are ready when resuming.
				if !rec.NativeSession && normalizeAgentKind(rec.Agent) != nativeRuntimeAgentKind {
					h.ensureRuntimeRunning(c.Request.Context(), rec, h.effectivePolicy(c), true)
				}
				c.JSON(http.StatusOK, gin.H{"data": gin.H{
					"session": rec,
					"resumed": true,
				}})
				return
			}
		}
	}
	rec, ok := h.createOwnedSession(c, req)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"session": rec,
		"resumed": false,
	}})
}

// ListSessions GET /api/sdk/sessions — lists sessions owned exclusively by the caller.
func (h *Handler) ListSessions(c *gin.Context) {
	owner := h.requestPrincipal(c)
	scopeKey := strings.TrimSpace(c.Query("scopeKey"))
	includeArchived := c.Query("includeArchived") == "1" || c.Query("includeArchived") == "true"

	if h.Store == nil {
		h.mu.RLock()
		out := make([]*SessionRecord, 0, len(h.sessions))
		for _, rec := range h.sessions {
			if !rec.Owner.Equals(owner) {
				continue
			}
			if scopeKey != "" && rec.ScopeKey != scopeKey {
				continue
			}
			out = append(out, rec)
		}
		h.mu.RUnlock()
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"sessions": out}})
		return
	}

	rows, err := h.Store.ListSessions(owner, scopeKey, includeArchived)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "LIST_FAILED", "message": err.Error()}})
		return
	}
	out := make([]*SessionRecord, 0, len(rows))
	for _, row := range rows {
		rec := fromPersistedSession(row)
		h.refreshRuntimeState(c.Request.Context(), rec)
		out = append(out, rec)
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"sessions": out}})
}

// ResetSession POST /api/sdk/sessions/:id/reset — clears conversation context (new provider_session_id
// & fresh agent process) while preserving workspace files, skills, MCPs, and scopeKey binding.
func (h *Handler) ResetSession(c *gin.Context) {
	owner := h.requestPrincipal(c)
	rec, ok := h.loadSessionForOwner(owner, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	if h.NativeBackend != nil && rec.NativeSession {
		_ = h.NativeBackend.Close(c.Request.Context(), rec.ID)
	}
	_ = sdk.Cleanup(h.DataDir, rec.ID)

	policy := h.effectivePolicy(c)
	newProviderID := newProviderUUID()
	mergedSkills, mergedMCPs := h.mergeWithUserLibrary(owner, rec.Skills, rec.MCPs)
	overlay, err := sdk.Materialize(h.DataDir, sdk.OverlaySpec{
		SessionID:         rec.ID,
		Owner:             owner,
		DataDir:           h.DataDir,
		ProviderSessionID: newProviderID,
		Resume:            false,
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

	nativeStarted := false
	if h.NativeBackend != nil && normalizeAgentKind(rec.Agent) != nativeRuntimeAgentKind {
		if plan, prepErr := h.prepareNativeLaunch(c.Request.Context(), rec.Agent, rec.Model, rec.Workdir); prepErr == nil {
			if started, err := h.startAgentNativePane(c.Request.Context(), nativePaneLaunchOpts{
				SessionID: rec.ID,
				Owner:     owner,
				Policy:    policy,
				Label:     fmt.Sprintf("sdk:%s", rec.Agent),
				Workdir:   rec.Workdir,
				Folders:   rec.Folders,
				Plan:      plan,
				Model:     rec.Model,
				Overlay:   overlay,
			}); err == nil && started {
				nativeStarted = true
			}
		}
	}

	h.mu.Lock()
	rec.Generation++
	rec.ProviderSessionID = newProviderID
	rec.TranscriptRoot = h.resolvedTranscriptRoot(rec.Agent, overlay.TranscriptRoot)
	rec.Overlay = overlay
	rec.NativeSession = nativeStarted
	if nativeStarted {
		rec.State = "running"
	} else {
		rec.State = "created"
	}
	rec.LastActiveAt = time.Now().UTC()
	h.mu.Unlock()
	h.persistSession(rec)

	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"session": rec,
		"reset":   true,
	}})
}

func cloneFolderMounts(src []sdk.FolderMount) []sdk.FolderMount {
	if len(src) == 0 {
		return []sdk.FolderMount{}
	}
	out := make([]sdk.FolderMount, len(src))
	for i, f := range src {
		cp := f
		if len(f.Files) > 0 {
			cp.Files = append([]sdk.VirtualFileEntry(nil), f.Files...)
		}
		out[i] = cp
	}
	return out
}

func cloneSkillInputs(src []sdk.SkillInput) []sdk.SkillInput {
	if len(src) == 0 {
		return []sdk.SkillInput{}
	}
	out := make([]sdk.SkillInput, len(src))
	for i, s := range src {
		cp := s
		if len(s.Files) > 0 {
			cp.Files = append([]sdk.VirtualFileEntry(nil), s.Files...)
		}
		out[i] = cp
	}
	return out
}

func cloneMCPInputs(src []sdk.MCPServerInput) []sdk.MCPServerInput {
	if len(src) == 0 {
		return []sdk.MCPServerInput{}
	}
	out := make([]sdk.MCPServerInput, len(src))
	for i, m := range src {
		cp := m
		if len(m.Args) > 0 {
			cp.Args = append([]string(nil), m.Args...)
		}
		if len(m.Headers) > 0 {
			cp.Headers = maps.Clone(m.Headers)
		}
		if len(m.HeaderSecretRefs) > 0 {
			cp.HeaderSecretRefs = maps.Clone(m.HeaderSecretRefs)
		}
		if len(m.ReadOnlyTools) > 0 {
			cp.ReadOnlyTools = append([]string(nil), m.ReadOnlyTools...)
		}
		out[i] = cp
	}
	return out
}

// resolveInheritedWorkspace resolves the authoritative workspace binding from prev so switching
// agents never creates a new empty workspace or drifts to a different workdir.
func (h *Handler) resolveInheritedWorkspace(owner sdk.Principal, prev *SessionRecord) (workspaceID, workdir, branch string, folders []sdk.FolderMount) {
	workspaceID = strings.TrimSpace(prev.WorkspaceID)
	workdir = strings.TrimSpace(prev.Workdir)
	branch = prev.Branch
	folders = cloneFolderMounts(prev.Folders)

	if workspaceID != "" && h.Workspaces != nil {
		if ws, ok := h.Workspaces.GetForOwner(owner, workspaceID); ok && ws != nil {
			if strings.TrimSpace(ws.Workdir) != "" {
				workdir = ws.Workdir
			}
			if branch == "" {
				branch = ws.Branch
			}
			if len(folders) == 0 && len(ws.Folders) > 0 {
				folders = cloneFolderMounts(ws.Folders)
			}
		}
	}
	return workspaceID, workdir, branch, folders
}

// SwitchAgent POST /api/sdk/sessions/:id/switch-agent — switches to a new agent under either
// "clean" or "handoff" strategy while strictly inheriting the source session's workspaceId,
// workdir, uploaded files, mounted folders, skills, MCPs, scopeKey, and contextEnvelope.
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
	strategy := strings.ToLower(strings.TrimSpace(req.Strategy))
	if strategy == "" {
		strategy = "clean"
	}
	if strategy != "clean" && strategy != "handoff" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": `strategy must be "clean" or "handoff"`}})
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
	if resolvedModel, mErr := h.resolveAgentModel(targetAgent, req.Model); mErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "MODEL_NOT_CONFIGURED", "message": mErr.Error()}})
		return
	} else {
		req.Model = resolvedModel
	}

	workspaceID, workdir, branch, folders := h.resolveInheritedWorkspace(owner, prev)
	if workdir == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "WORKSPACE_NOT_FOUND", "message": "source session workspace is unavailable"}})
		return
	}
	skills := cloneSkillInputs(prev.Skills)
	mcps := cloneMCPInputs(prev.MCPs)
	var contextEnvelope map[string]any
	if len(prev.ContextEnvelope) > 0 {
		contextEnvelope = maps.Clone(prev.ContextEnvelope)
	}

	var launchPlan *preparedNativeLaunch
	if h.NativeBackend != nil && targetAgent != nativeRuntimeAgentKind {
		var prepErr error
		launchPlan, prepErr = h.prepareNativeLaunch(c.Request.Context(), targetAgent, req.Model, workdir)
		if prepErr != nil {
			respond.LifecycleError(c, prepErr)
			return
		}
	}
	policy := h.effectivePolicy(c)
	newID := newSDKSessionID()
	providerID := newProviderUUID()
	mergedSkills, mergedMCPs := h.mergeWithUserLibrary(owner, skills, mcps)
	overlay, err := sdk.Materialize(h.DataDir, sdk.OverlaySpec{
		SessionID:         newID,
		Owner:             owner,
		DataDir:           h.DataDir,
		ProviderSessionID: providerID,
		Agent:             targetAgent,
		Model:             req.Model,
		Workdir:           workdir,
		Folders:           folders,
		Skills:            mergedSkills,
		MCPs:              mergedMCPs,
	}, policy.SecretBindings)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "OVERLAY_FAILED", "message": err.Error()}})
		return
	}

	nativeStarted := false
	if h.NativeBackend != nil && targetAgent != nativeRuntimeAgentKind {
		prompt := ""
		if strategy == "handoff" && strings.TrimSpace(req.HandoffBrief) != "" {
			prompt = req.HandoffBrief
		}
		if started, err := h.startAgentNativePane(c.Request.Context(), nativePaneLaunchOpts{
			SessionID: newID,
			Owner:     owner,
			Policy:    policy,
			Label:     fmt.Sprintf("sdk:%s", targetAgent),
			Workdir:   workdir,
			Folders:   folders,
			Plan:      launchPlan,
			Model:     req.Model,
			Overlay:   overlay,
			Prompt:    prompt,
		}); err == nil && started {
			nativeStarted = true
		}
	}

	now := time.Now().UTC()
	if !now.After(prev.LastActiveAt) {
		now = prev.LastActiveAt.Add(time.Microsecond)
	}
	state := "created"
	if nativeStarted {
		state = "running"
	}
	rec := &SessionRecord{
		ID:                newID,
		Owner:             owner,
		ScopeKey:          prev.ScopeKey,
		Title:             prev.Title,
		WorkspaceID:       workspaceID,
		Agent:             targetAgent,
		Model:             req.Model,
		Workdir:           workdir,
		Branch:            branch,
		Folders:           folders,
		Skills:            skills,
		MCPs:              mcps,
		ContextEnvelope:   contextEnvelope,
		Generation:        1,
		ProviderSessionID: providerID,
		TranscriptRoot:    h.resolvedTranscriptRoot(targetAgent, overlay.TranscriptRoot),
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
		"strategy":          strategy,
	}})
}

// InterruptSession POST /api/sdk/sessions/:id/interrupt — sends Ctrl+C (0x03) to stop an active agent turn.
func (h *Handler) InterruptSession(c *gin.Context) {
	owner := h.requestPrincipal(c)
	rec, ok := h.loadSessionForOwner(owner, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	interrupted := false
	if h.NativeBackend != nil && rec.NativeSession {
		target := sessionbackend.Target{SessionID: rec.ID}
		clientID := fmt.Sprintf("sdk-int-%d", time.Now().UnixNano())
		if lease, err := h.NativeBackend.ClaimControl(c.Request.Context(), target, clientID); err == nil {
			if err := h.NativeBackend.WriteInput(c.Request.Context(), target, lease.ControlGen, []byte{0x03}); err == nil {
				interrupted = true
			}
			_ = h.NativeBackend.ReleaseControl(c.Request.Context(), target, clientID, lease.ControlGen)
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"sessionId": rec.ID, "interrupted": interrupted}})
}

// PatchSession PATCH /api/sdk/sessions/:id — renames title, updates contextEnvelope, or archives a session.
func (h *Handler) PatchSession(c *gin.Context) {
	owner := h.requestPrincipal(c)
	rec, ok := h.loadSessionForOwner(owner, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	var req struct {
		Title           *string        `json:"title,omitempty"`
		Model           *string        `json:"model,omitempty"`
		Archived        *bool          `json:"archived,omitempty"`
		ContextEnvelope map[string]any `json:"contextEnvelope,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	nextModel := ""
	modelChanged := false
	if req.Model != nil {
		resolved, mErr := h.resolveAgentModel(rec.Agent, *req.Model)
		if mErr != nil {
			code := "BAD_REQUEST"
			if errors.Is(mErr, errModelNotConfigured) {
				code = "MODEL_NOT_CONFIGURED"
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": code, "message": mErr.Error()}})
			return
		}
		nextModel = resolved
		modelChanged = nextModel != rec.Model
	}

	h.mu.Lock()
	if req.Title != nil {
		rec.Title = strings.TrimSpace(*req.Title)
	}
	if req.Model != nil {
		rec.Model = nextModel
	}
	if req.ContextEnvelope != nil {
		rec.ContextEnvelope = req.ContextEnvelope
	}
	archived := req.Archived != nil && *req.Archived
	if archived {
		rec.State = "archived"
		if h.NativeBackend != nil && rec.NativeSession {
			_ = h.NativeBackend.Close(c.Request.Context(), rec.ID)
			rec.NativeSession = false
		}
	}
	rec.LastActiveAt = time.Now().UTC()
	h.mu.Unlock()

	// For agents whose TUI does not accept "/model <name>" (e.g. MCode), cleanly relaunch
	// the process with "--model <canonical>" and "--session <id>" so switching models never
	// traps the TUI in an interactive "Add provider" modal.
	if modelChanged && !archived && modelSwitchModeFor(rec.Agent) == "restart" &&
		h.NativeBackend != nil && normalizeAgentKind(rec.Agent) != nativeRuntimeAgentKind {
		policy := h.effectivePolicy(c)
		_ = h.NativeBackend.Close(c.Request.Context(), rec.ID)
		if plan, prepErr := h.prepareNativeLaunch(c.Request.Context(), rec.Agent, rec.Model, rec.Workdir); prepErr == nil {
			mergedSkills, mergedMCPs := h.mergeWithUserLibrary(owner, rec.Skills, rec.MCPs)
			if overlay, ovErr := sdk.Materialize(h.DataDir, sdk.OverlaySpec{
				SessionID:         rec.ID,
				Owner:             owner,
				DataDir:           h.DataDir,
				ProviderSessionID: rec.ProviderSessionID,
				Resume:            rec.ProviderSessionID != "",
				Agent:             rec.Agent,
				Model:             rec.Model,
				Workdir:           rec.Workdir,
				Folders:           rec.Folders,
				Skills:            mergedSkills,
				MCPs:              mergedMCPs,
			}, policy.SecretBindings); ovErr == nil {
				if started, startErr := h.startAgentNativePane(c.Request.Context(), nativePaneLaunchOpts{
					SessionID: rec.ID,
					Owner:     owner,
					Policy:    policy,
					Label:     fmt.Sprintf("sdk:%s", rec.Agent),
					Workdir:   rec.Workdir,
					Folders:   rec.Folders,
					Plan:      plan,
					Model:     rec.Model,
					Overlay:   overlay,
					ResumeID:  rec.ProviderSessionID,
				}); startErr == nil && started {
					h.mu.Lock()
					rec.Overlay = overlay
					rec.TranscriptRoot = h.resolvedTranscriptRoot(rec.Agent, overlay.TranscriptRoot)
					rec.NativeSession = true
					rec.State = "running"
					h.mu.Unlock()
				}
			}
		}
	}

	h.persistSession(rec)
	c.JSON(http.StatusOK, gin.H{"data": rec})
}

// TailSession GET /api/sdk/sessions/:id/tail — returns cleaned recent PTY output lines for LiveTail preview.
func (h *Handler) TailSession(c *gin.Context) {
	owner := h.requestPrincipal(c)
	rec, ok := h.loadSessionForOwner(owner, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	h.refreshRuntimeState(c.Request.Context(), rec)
	if !rec.NativeSession || h.NativeBackend == nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"lines": []string{}, "running": false}})
		return
	}
	res, err := h.NativeBackend.Capture(c.Request.Context(), sessionbackend.Target{SessionID: rec.ID}, sessionbackend.CaptureOpts{Lines: 40})
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"lines": []string{}, "running": rec.NativeSession}})
		return
	}
	cleaned := ansiEscapeRe.ReplaceAllString(res.Text, "")
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	rawLines := strings.Split(cleaned, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, ln := range rawLines {
		if strings.TrimSpace(ln) != "" {
			lines = append(lines, strings.TrimRight(ln, " \t"))
		}
	}
	if len(lines) > 24 {
		lines = lines[len(lines)-24:]
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"lines": lines, "running": true}})
}

// ReadWorkspaceFile GET /api/sdk/workspaces/:id/file?path=... — previews a workspace file safely.
func (h *Handler) ReadWorkspaceFile(c *gin.Context) {
	owner := h.requestPrincipal(c)
	wsID := c.Param("id")
	relPath := strings.TrimSpace(c.Query("path"))
	if relPath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "path query param is required"}})
		return
	}
	data, truncated, err := h.Workspaces.ReadFileForOwner(owner, wsID, relPath, 512<<10)
	if err != nil {
		writePolicyError(c, err)
		return
	}
	isBinary := !utf8.Valid(data) || strings.ContainsRune(string(data), 0)
	content := ""
	if !isBinary {
		content = string(data)
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"path":      relPath,
		"size":      len(data),
		"truncated": truncated,
		"isBinary":  isBinary,
		"content":   content,
	}})
}
