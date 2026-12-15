package sdkapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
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
	r.POST("/api/sdk/sessions/:id/switch-agent", h.SwitchAgent)
	r.DELETE("/api/sdk/sessions/:id", h.DeleteSession)
	r.GET("/api/sdk/workspaces/:id/files", h.ListWorkspaceFiles)
	r.PUT("/api/sdk/workspaces/:id/files", h.PutWorkspaceFiles)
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

func TestSwitchAgentPreservesWorkspaceFilesAndCapabilities(t *testing.T) {
	dataDir := t.TempDir()
	projectDir := filepath.Join(dataDir, "project-alpha")
	docsDir := filepath.Join(dataDir, "shared-docs")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("mkdir projectDir: %v", err)
	}
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatalf("mkdir docsDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "README.md"), []byte("# Alpha\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}

	r, _, a := setupIsolationRouter(t, dataDir, nil)
	tokAlice := mintUserToken(t, a, "chemmind", "org-a", "alice", dataDir)

	doJSON := func(router *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tokAlice)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// 1. Path workspace with mounted folder, inline skill, MCP, and contextEnvelope.
	wCreate := doJSON(r, http.MethodPost, "/api/sdk/sessions", map[string]any{
		"agent":    "claude",
		"scopeKey": "plan:alpha",
		"title":    "Alpha Plan",
		"workspace": map[string]any{
			"mode": "path",
			"path": projectDir,
		},
		"folders": []map[string]any{
			{"alias": "docs", "type": "path", "path": docsDir, "access": "ro"},
		},
		"skills": []map[string]any{
			{"source": "inline", "name": "chem-check", "skillMd": "---\nname: chem-check\n---\nCheck feed."},
		},
		"mcps": []map[string]any{
			{"name": "chem-sim", "transport": "streamable_http", "url": "https://mcp.example.com/chem"},
		},
		"contextEnvelope": map[string]any{"planId": "alpha-42"},
	})
	if wCreate.Code != http.StatusOK {
		t.Fatalf("create path session: %d %s", wCreate.Code, wCreate.Body.String())
	}
	var createRes struct {
		Data SessionRecord `json:"data"`
	}
	if err := json.Unmarshal(wCreate.Body.Bytes(), &createRes); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	orig := createRes.Data
	if orig.WorkspaceID == "" || orig.Workdir != projectDir {
		t.Fatalf("unexpected initial workspace: id=%q workdir=%q", orig.WorkspaceID, orig.Workdir)
	}

	// Switch agent under clean strategy -> must keep exact workspaceId, workdir, folders, skills, mcps, scopeKey, contextEnvelope.
	wClean := doJSON(r, http.MethodPost, "/api/sdk/sessions/"+orig.ID+"/switch-agent", map[string]any{
		"agent":    "codex",
		"strategy": "clean",
	})
	if wClean.Code != http.StatusOK {
		t.Fatalf("switch-agent clean: %d %s", wClean.Code, wClean.Body.String())
	}
	var switchRes struct {
		Data struct {
			Session           SessionRecord `json:"session"`
			PreviousSessionID string        `json:"previousSessionId"`
			Strategy          string        `json:"strategy"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wClean.Body.Bytes(), &switchRes); err != nil {
		t.Fatalf("decode clean switch response: %v", err)
	}
	cleanSess := switchRes.Data.Session
	if switchRes.Data.Strategy != "clean" || switchRes.Data.PreviousSessionID != orig.ID {
		t.Fatalf("unexpected clean switch metadata: %+v", switchRes.Data)
	}
	if cleanSess.WorkspaceID != orig.WorkspaceID || cleanSess.Workdir != orig.Workdir {
		t.Fatalf("clean switch drifted workspace: got (%q, %q), want (%q, %q)", cleanSess.WorkspaceID, cleanSess.Workdir, orig.WorkspaceID, orig.Workdir)
	}
	if cleanSess.ScopeKey != "plan:alpha" || cleanSess.Title != "Alpha Plan" {
		t.Fatalf("clean switch lost scope/title: scope=%q title=%q", cleanSess.ScopeKey, cleanSess.Title)
	}
	if len(cleanSess.Folders) != 1 || cleanSess.Folders[0].Alias != "docs" ||
		len(cleanSess.Skills) != 1 || cleanSess.Skills[0].Name != "chem-check" ||
		len(cleanSess.MCPs) != 1 || cleanSess.MCPs[0].Name != "chem-sim" ||
		cleanSess.ContextEnvelope["planId"] != "alpha-42" {
		t.Fatalf("clean switch lost capabilities/context: folders=%+v skills=%+v mcps=%+v ctx=%+v",
			cleanSess.Folders, cleanSess.Skills, cleanSess.MCPs, cleanSess.ContextEnvelope)
	}

	// Switch agent under handoff strategy -> must keep exact workspaceId, workdir, and capabilities.
	wHandoff := doJSON(r, http.MethodPost, "/api/sdk/sessions/"+cleanSess.ID+"/switch-agent", map[string]any{
		"agent":        "claude",
		"strategy":     "handoff",
		"handoffBrief": "Continue analyzing Alpha Plan",
	})
	if wHandoff.Code != http.StatusOK {
		t.Fatalf("switch-agent handoff: %d %s", wHandoff.Code, wHandoff.Body.String())
	}
	var handoffRes struct {
		Data struct {
			Session  SessionRecord `json:"session"`
			Strategy string        `json:"strategy"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wHandoff.Body.Bytes(), &handoffRes); err != nil {
		t.Fatalf("decode handoff switch response: %v", err)
	}
	handoffSess := handoffRes.Data.Session
	if handoffRes.Data.Strategy != "handoff" || handoffSess.WorkspaceID != orig.WorkspaceID || handoffSess.Workdir != orig.Workdir {
		t.Fatalf("handoff switch drifted workspace: got (%q, %q, %q), want (%q, %q)", handoffRes.Data.Strategy, handoffSess.WorkspaceID, handoffSess.Workdir, orig.WorkspaceID, orig.Workdir)
	}
	if len(handoffSess.Folders) != 1 || len(handoffSess.Skills) != 1 || len(handoffSess.MCPs) != 1 {
		t.Fatalf("handoff switch lost capabilities: folders=%+v skills=%+v mcps=%+v", handoffSess.Folders, handoffSess.Skills, handoffSess.MCPs)
	}

	// EnsureSession on the same scope resumes the latest switched session with the exact same workspaceId & workdir.
	wEnsure := doJSON(r, http.MethodPost, "/api/sdk/sessions/ensure", map[string]any{
		"agent":    "claude",
		"scopeKey": "plan:alpha",
	})
	if wEnsure.Code != http.StatusOK {
		t.Fatalf("ensure after switch: %d %s", wEnsure.Code, wEnsure.Body.String())
	}
	var ensureRes struct {
		Data struct {
			Session SessionRecord `json:"session"`
			Resumed bool          `json:"resumed"`
		} `json:"data"`
	}
	_ = json.Unmarshal(wEnsure.Body.Bytes(), &ensureRes)
	if !ensureRes.Data.Resumed || ensureRes.Data.Session.ID != handoffSess.ID ||
		ensureRes.Data.Session.WorkspaceID != orig.WorkspaceID || ensureRes.Data.Session.Workdir != orig.Workdir {
		t.Fatalf("ensure after switch drifted: %+v", ensureRes.Data)
	}

	// Invalid strategy returns 400.
	wBadStrategy := doJSON(r, http.MethodPost, "/api/sdk/sessions/"+handoffSess.ID+"/switch-agent", map[string]any{
		"agent":    "codex",
		"strategy": "invalid",
	})
	if wBadStrategy.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid strategy, got %d %s", wBadStrategy.Code, wBadStrategy.Body.String())
	}

	// 2. Upload/managed workspace with uploaded files survives server restart + switch-agent (both clean & handoff).
	wUploadCreate := doJSON(r, http.MethodPost, "/api/sdk/sessions", map[string]any{
		"agent":    "claude",
		"scopeKey": "upload:case",
		"workspace": map[string]any{
			"mode": "upload",
			"files": []map[string]any{
				{"path": "inputs/feed.csv", "content": "temp,yield\n820,0.41\n"},
			},
		},
	})
	if wUploadCreate.Code != http.StatusOK {
		t.Fatalf("create upload session: %d %s", wUploadCreate.Code, wUploadCreate.Body.String())
	}
	var uploadCreateRes struct {
		Data SessionRecord `json:"data"`
	}
	_ = json.Unmarshal(wUploadCreate.Body.Bytes(), &uploadCreateRes)
	uploadOrig := uploadCreateRes.Data

	wPutFile := doJSON(r, http.MethodPut, "/api/sdk/workspaces/"+uploadOrig.WorkspaceID+"/files", map[string]any{
		"files": []map[string]any{
			{"path": "notes/obs.txt", "content": "tube-1 steady\n"},
		},
	})
	if wPutFile.Code != http.StatusOK {
		t.Fatalf("put workspace file: %d %s", wPutFile.Code, wPutFile.Body.String())
	}

	// Simulate server restart: fresh handler with empty in-memory maps backed by same SQLite DB.
	r2, _, _ := setupIsolationRouter(t, dataDir, a)
	for _, tc := range []struct {
		fromID   string
		agent    string
		strategy string
	}{
		{uploadOrig.ID, "codex", "clean"},
	} {
		wSw := doJSON(r2, http.MethodPost, "/api/sdk/sessions/"+tc.fromID+"/switch-agent", map[string]any{
			"agent":    tc.agent,
			"strategy": tc.strategy,
		})
		if wSw.Code != http.StatusOK {
			t.Fatalf("post-restart switch-agent %s: %d %s", tc.strategy, wSw.Code, wSw.Body.String())
		}
		var sw struct {
			Data struct {
				Session SessionRecord `json:"session"`
			} `json:"data"`
		}
		_ = json.Unmarshal(wSw.Body.Bytes(), &sw)
		if sw.Data.Session.WorkspaceID != uploadOrig.WorkspaceID || sw.Data.Session.Workdir != uploadOrig.Workdir {
			t.Fatalf("post-restart %s switch drifted upload workspace: got (%q, %q), want (%q, %q)",
				tc.strategy, sw.Data.Session.WorkspaceID, sw.Data.Session.Workdir, uploadOrig.WorkspaceID, uploadOrig.Workdir)
		}

		// Both original and additionally uploaded files remain accessible in the same workspace.
		wList := doJSON(r2, http.MethodGet, "/api/sdk/workspaces/"+sw.Data.Session.WorkspaceID+"/files", nil)
		if wList.Code != http.StatusOK || !strings.Contains(wList.Body.String(), "inputs/feed.csv") || !strings.Contains(wList.Body.String(), "notes/obs.txt") {
			t.Fatalf("uploaded files missing after switch: %d %s", wList.Code, wList.Body.String())
		}
		wRead := doJSON(r2, http.MethodGet, "/api/sdk/workspaces/"+sw.Data.Session.WorkspaceID+"/file?path=notes/obs.txt", nil)
		if wRead.Code != http.StatusOK || !strings.Contains(wRead.Body.String(), "tube-1 steady") {
			t.Fatalf("uploaded file content missing after switch: %d %s", wRead.Code, wRead.Body.String())
		}

		// Follow-up handoff switch on restarted handler also preserves upload workspace & files.
		wSw2 := doJSON(r2, http.MethodPost, "/api/sdk/sessions/"+sw.Data.Session.ID+"/switch-agent", map[string]any{
			"agent":        "claude",
			"strategy":     "handoff",
			"handoffBrief": "Review tube-1 notes",
		})
		if wSw2.Code != http.StatusOK {
			t.Fatalf("post-restart handoff switch: %d %s", wSw2.Code, wSw2.Body.String())
		}
		var sw2 struct {
			Data struct {
				Session SessionRecord `json:"session"`
			} `json:"data"`
		}
		_ = json.Unmarshal(wSw2.Body.Bytes(), &sw2)
		if sw2.Data.Session.WorkspaceID != uploadOrig.WorkspaceID || sw2.Data.Session.Workdir != uploadOrig.Workdir {
			t.Fatalf("post-restart handoff switch drifted upload workspace: got (%q, %q), want (%q, %q)",
				sw2.Data.Session.WorkspaceID, sw2.Data.Session.Workdir, uploadOrig.WorkspaceID, uploadOrig.Workdir)
		}
	}
}
