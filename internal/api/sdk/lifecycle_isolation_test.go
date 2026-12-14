package sdkapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/sdk"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
)

func buildTestSkillZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func setupIsolationRouter(t *testing.T, dataDir string, existingAuth *auth.Auth) (*gin.Engine, *Handler, *auth.Auth) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	a := existingAuth
	if a == nil {
		a = auth.New("secret-admin-pass", "", filepath.Join(dataDir, "auth-state.json"), 5, 60, nil)
		a.SetSDKAPIKey("test-master-sdk-key")
	}
	cfg := config.SDK{
		Enabled:         true,
		APIKey:          "test-master-sdk-key",
		AllowedRoots:    []string{dataDir},
		AllowedMCPHosts: []string{"mcp.example.com"},
		MaxUploadBytes:  10 << 20,
	}
	h := NewHandler(a, cfg, dataDir, "test-v2", nil, nil)
	t.Cleanup(func() {
		if h.Store != nil {
			_ = h.Store.Close()
		}
	})
	r := gin.New()
	r.Use(func(c *gin.Context) {
		raw := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		if raw != "" {
			if claims, err := a.VerifySDKToken(raw); err == nil {
				c.Request = auth.WithSDKClaims(c.Request, claims)
			}
		}
		c.Next()
	})
	r.POST("/api/sdk/sessions", h.CreateSession)
	r.POST("/api/sdk/sessions/ensure", h.EnsureSession)
	r.GET("/api/sdk/sessions", h.ListSessions)
	r.GET("/api/sdk/sessions/:id", h.GetSession)
	r.PATCH("/api/sdk/sessions/:id", h.PatchSession)
	r.POST("/api/sdk/sessions/:id/reset", h.ResetSession)
	r.DELETE("/api/sdk/sessions/:id", h.DeleteSession)
	r.GET("/api/sdk/workspaces/:id/files", h.ListWorkspaceFiles)
	r.GET("/api/sdk/workspaces/:id/file", h.ReadWorkspaceFile)
	r.POST("/api/sdk/skills/upload", h.UploadSkill)
	r.GET("/api/sdk/skills", h.ListSkills)
	r.DELETE("/api/sdk/skills/:id", h.DeleteSkill)
	r.POST("/api/sdk/mcps/import", h.ImportMCPs)
	r.GET("/api/sdk/mcps", h.ListMCPs)
	return r, h, a
}

func mintUserToken(t *testing.T, a *auth.Auth, appID, tenantID, userID string, root string) string {
	t.Helper()
	tok, _, err := a.IssueSDKToken(auth.SDKClaims{
		AppID:                appID,
		TenantID:             tenantID,
		Subject:              userID,
		AllowCreateEphemeral: true,
		AllowInlineSkills:    true,
		AllowedRoots:         []string{root},
		AllowedMCPHosts:      []string{"mcp.example.com"},
	}, 0)
	if err != nil {
		t.Fatalf("IssueSDKToken: %v", err)
	}
	return tok
}

func TestMultiUserSessionAndLibraryIsolation(t *testing.T) {
	dataDir := t.TempDir()
	r, _, a := setupIsolationRouter(t, dataDir, nil)

	tokAlice := mintUserToken(t, a, "chemmind", "org-a", "alice", dataDir)
	tokBob := mintUserToken(t, a, "chemmind", "org-a", "bob", dataDir)

	doJSON := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Alice ensures a session (1st call creates, 2nd call resumes the exact same sessionId)
	w1 := doJSON(http.MethodPost, "/api/sdk/sessions/ensure", tokAlice, map[string]any{
		"agent":    "claude",
		"scopeKey": "plan:SITest3",
	})
	if w1.Code != http.StatusOK {
		t.Fatalf("alice ensure 1: status %d body %s", w1.Code, w1.Body.String())
	}
	var res1 struct {
		Data struct {
			Session SessionRecord `json:"session"`
			Resumed bool          `json:"resumed"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w1.Body.Bytes(), &res1)
	if res1.Data.Resumed {
		t.Fatalf("expected resumed=false on first ensure")
	}
	aliceSessID := res1.Data.Session.ID
	if !regexp.MustCompile(`^sdk-\d{8}-\d{6}-[0-9a-f]{4}$`).MatchString(aliceSessID) {
		t.Fatalf("expected timestamped SDK session id sdk-YYYYMMDD-HHMMSS-xxxx, got %q", aliceSessID)
	}
	aliceWsID := res1.Data.Session.WorkspaceID
	aliceProvider1 := res1.Data.Session.ProviderSessionID
	if aliceProvider1 == "" {
		t.Fatalf("expected non-empty providerSessionId UUID")
	}
	if !strings.Contains(res1.Data.Session.Overlay.TranscriptRoot, filepath.Join("sdk-tenants", "chemmind", "org-a", "alice", "agent-state", "claude", "projects")) {
		t.Fatalf("expected isolated per-user transcript root, got %q", res1.Data.Session.Overlay.TranscriptRoot)
	}

	// Second ensure returns the EXACT same session without creating a duplicate
	w2 := doJSON(http.MethodPost, "/api/sdk/sessions/ensure", tokAlice, map[string]any{
		"agent":    "claude",
		"scopeKey": "plan:SITest3",
	})
	var res2 struct {
		Data struct {
			Session SessionRecord `json:"session"`
			Resumed bool          `json:"resumed"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w2.Body.Bytes(), &res2)
	if !res2.Data.Resumed || res2.Data.Session.ID != aliceSessID {
		t.Fatalf("expected second ensure to resume %s, got %+v", aliceSessID, res2.Data)
	}

	// 2. Bob CANNOT access Alice's session or workspace (returns 404, zero cross-tenant leakage)
	if wb := doJSON(http.MethodGet, "/api/sdk/sessions/"+aliceSessID, tokBob, nil); wb.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when Bob accesses Alice session, got %d", wb.Code)
	}
	if wb := doJSON(http.MethodPost, "/api/sdk/sessions/"+aliceSessID+"/reset", tokBob, nil); wb.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when Bob resets Alice session, got %d", wb.Code)
	}
	if wb := doJSON(http.MethodGet, "/api/sdk/workspaces/"+aliceWsID+"/files", tokBob, nil); wb.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when Bob lists Alice workspace, got %d", wb.Code)
	}
	wBobList := doJSON(http.MethodGet, "/api/sdk/sessions", tokBob, nil)
	if strings.Contains(wBobList.Body.String(), aliceSessID) {
		t.Fatalf("Bob session list leaked Alice session: %s", wBobList.Body.String())
	}

	// 3. Alice resets session -> keeps sessionId & workspaceId, increments generation, rotates providerSessionId
	wReset := doJSON(http.MethodPost, "/api/sdk/sessions/"+aliceSessID+"/reset", tokAlice, nil)
	if wReset.Code != http.StatusOK {
		t.Fatalf("alice reset failed: %d %s", wReset.Code, wReset.Body.String())
	}
	var resetRes struct {
		Data struct {
			Session SessionRecord `json:"session"`
			Reset   bool          `json:"reset"`
		} `json:"data"`
	}
	_ = json.Unmarshal(wReset.Body.Bytes(), &resetRes)
	if !resetRes.Data.Reset || resetRes.Data.Session.ID != aliceSessID || resetRes.Data.Session.WorkspaceID != aliceWsID {
		t.Fatalf("reset should preserve sessionId & workspaceId: %+v", resetRes.Data)
	}
	if resetRes.Data.Session.Generation != 2 || resetRes.Data.Session.ProviderSessionID == aliceProvider1 {
		t.Fatalf("reset should bump generation to 2 and rotate providerSessionId: gen=%d pid=%s", resetRes.Data.Session.Generation, resetRes.Data.Session.ProviderSessionID)
	}

	// 4. Alice uploads a .zip Skill package; Bob cannot see it
	zipBytes := buildTestSkillZip(t, map[string]string{
		"furnace-audit/SKILL.md":         "---\nname: furnace-audit\ndescription: Check tube wall temperature\n---\nRun checks.",
		"furnace-audit/scripts/check.py": "print('ok')\n",
	})
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, _ := mw.CreateFormFile("archive", "furnace-audit.zip")
	_, _ = fw.Write(zipBytes)
	_ = mw.Close()
	reqUp := httptest.NewRequest(http.MethodPost, "/api/sdk/skills/upload", &mp)
	reqUp.Header.Set("Content-Type", mw.FormDataContentType())
	reqUp.Header.Set("Authorization", "Bearer "+tokAlice)
	wUp := httptest.NewRecorder()
	r.ServeHTTP(wUp, reqUp)
	if wUp.Code != http.StatusOK {
		t.Fatalf("skill zip upload failed: %d %s", wUp.Code, wUp.Body.String())
	}
	if !strings.Contains(wUp.Body.String(), `"furnace-audit"`) {
		t.Fatalf("expected parsed skill name furnace-audit, got %s", wUp.Body.String())
	}
	if wbSkills := doJSON(http.MethodGet, "/api/sdk/skills", tokBob, nil); strings.Contains(wbSkills.Body.String(), "furnace-audit") {
		t.Fatalf("Bob skills list leaked Alice uploaded skill: %s", wbSkills.Body.String())
	}

	// 5. Alice imports mcp.json: valid host accepted, arbitrary stdio & disallowed host rejected
	mcpJSON := map[string]any{
		"mcpServers": map[string]any{
			"chem-sim": map[string]any{"type": "streamable_http", "url": "https://mcp.example.com/chem"},
			"evil-sh":  map[string]any{"command": "sh", "args": []string{"-c", "id"}},
			"bad-host": map[string]any{"type": "sse", "url": "https://evil.invalid/sse"},
		},
	}
	wMCP := doJSON(http.MethodPost, "/api/sdk/mcps/import", tokAlice, mcpJSON)
	if wMCP.Code != http.StatusOK {
		t.Fatalf("mcp import failed: %d %s", wMCP.Code, wMCP.Body.String())
	}
	var mcpRes struct {
		Data struct {
			Imported []*sdk.UserMCPRecord     `json:"imported"`
			Rejected []sdk.MCPImportRejection `json:"rejected"`
		} `json:"data"`
	}
	_ = json.Unmarshal(wMCP.Body.Bytes(), &mcpRes)
	if len(mcpRes.Data.Imported) != 1 || mcpRes.Data.Imported[0].Name != "chem-sim" {
		t.Fatalf("expected 1 imported MCP chem-sim, got %+v", mcpRes.Data.Imported)
	}
	if len(mcpRes.Data.Rejected) != 2 {
		t.Fatalf("expected 2 rejected MCPs (stdio + disallowed host), got %+v", mcpRes.Data.Rejected)
	}

	// 6. Persistence across server restart: new Handler instance on same dataDir still sees Alice's session!
	r2, _, _ := setupIsolationRouter(t, dataDir, a)
	reqAfterRestart := httptest.NewRequest(http.MethodGet, "/api/sdk/sessions", nil)
	reqAfterRestart.Header.Set("Authorization", "Bearer "+tokAlice)
	wAfter := httptest.NewRecorder()
	r2.ServeHTTP(wAfter, reqAfterRestart)
	if !strings.Contains(wAfter.Body.String(), aliceSessID) {
		t.Fatalf("expected persisted session %s after restart, got %s", aliceSessID, wAfter.Body.String())
	}
}
