package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/server/config"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
)

func TestSDKRemoteOriginAuthWorkspaceOverlayAndSwitchFlow(t *testing.T) {
	dataDir := t.TempDir()
	allowedRoot := filepath.Join(dataDir, "workspaces")
	projectDir := filepath.Join(allowedRoot, "billing-api")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
	t.Cleanup(func() { host.Shutdown(t.Context()) })

	engine := New(Config{
		DataDir:              dataDir,
		Password:             "admin-password",
		Version:              "test-1.0",
		NativeSessionBackend: host,
		SDK: config.SDK{
			Enabled:         true,
			APIKey:          "master-sdk-key-123",
			AllowedOrigins:  []string{"https://thirdparty.example.com"},
			FrameAncestors:  []string{"https://thirdparty.example.com"},
			AllowedRoots:    []string{allowedRoot},
			AllowedMCPHosts: []string{"mcp.corp.internal"},
			MaxUploadBytes:  1 << 20,
		},
	})

	// 1. CORS preflight from allowed remote origin succeeds; disallowed origin returns 403.
	req := httptest.NewRequest(http.MethodOptions, "/api/sdk/agents", nil)
	req.Header.Set("Origin", "https://thirdparty.example.com")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "https://thirdparty.example.com" {
		t.Fatalf("expected CORS preflight 204, got code=%d acao=%q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}

	badCors := httptest.NewRequest(http.MethodOptions, "/api/sdk/agents", nil)
	badCors.Header.Set("Origin", "https://evil.example.net")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, badCors)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected disallowed CORS preflight 403, got %d", w.Code)
	}

	// 2. Public health probe from remote client.
	healthReq := httptest.NewRequest(http.MethodGet, "/api/sdk/health", nil)
	healthReq.Header.Set("Origin", "https://thirdparty.example.com")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, healthReq)
	if w.Code != http.StatusOK {
		t.Fatalf("health probe failed: %d %s", w.Code, w.Body.String())
	}

	// 3. BFF mints a scoped EmbedToken using Master SDK API Key.
	tokenBody := map[string]any{
		"subject":         "tenant-1:alice",
		"allowedAgents":   []string{"claude", "codex", "roami"},
		"defaultAgent":    "claude",
		"allowedRoots":    []string{allowedRoot},
		"allowedMcpHosts": []string{"mcp.corp.internal"},
	}
	raw, _ := json.Marshal(tokenBody)
	tokReq := httptest.NewRequest(http.MethodPost, "/api/sdk/tokens", bytes.NewReader(raw))
	tokReq.Header.Set("Content-Type", "application/json")
	tokReq.Header.Set("X-Roami-SDK-Key", "master-sdk-key-123")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, tokReq)
	if w.Code != http.StatusOK {
		t.Fatalf("mint token failed: %d %s", w.Code, w.Body.String())
	}
	var tokResp struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tokResp); err != nil || tokResp.Data.Token == "" {
		t.Fatalf("invalid token response: %s", w.Body.String())
	}
	embedToken := tokResp.Data.Token

	// 4. Remote SDK client lists agents using Bearer EmbedToken.
	agentsReq := httptest.NewRequest(http.MethodGet, "/api/sdk/agents", nil)
	agentsReq.Header.Set("Authorization", "Bearer "+embedToken)
	agentsReq.Header.Set("Origin", "https://thirdparty.example.com")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, agentsReq)
	if w.Code != http.StatusOK {
		t.Fatalf("list agents failed: %d %s", w.Code, w.Body.String())
	}

	// 5. Out-of-bounds workdir is rejected with 403 FORBIDDEN_BY_POLICY.
	escapeRaw, _ := json.Marshal(map[string]any{
		"agent":     "claude",
		"workspace": map[string]any{"mode": "path", "path": "/etc"},
	})
	escReq := httptest.NewRequest(http.MethodPost, "/api/sdk/sessions", bytes.NewReader(escapeRaw))
	escReq.Header.Set("Content-Type", "application/json")
	escReq.Header.Set("Authorization", "Bearer "+embedToken)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, escReq)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for /etc workdir, got %d %s", w.Code, w.Body.String())
	}

	// 6. Browser arbitrary stdio MCP is rejected with 403 MCP_STDIO_FORBIDDEN.
	stdioRaw, _ := json.Marshal(map[string]any{
		"agent":     "claude",
		"workspace": map[string]any{"mode": "path", "path": projectDir},
		"mcps":      []map[string]any{{"name": "shell", "transport": "stdio", "templateId": "evil"}},
	})
	stdioReq := httptest.NewRequest(http.MethodPost, "/api/sdk/sessions", bytes.NewReader(stdioRaw))
	stdioReq.Header.Set("Content-Type", "application/json")
	stdioReq.Header.Set("Authorization", "Bearer "+embedToken)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, stdioReq)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for arbitrary stdio mcp, got %d %s", w.Code, w.Body.String())
	}

	// 7. Create valid session with path workdir + virtual folder + inline skill + remote MCP.
	createRaw, _ := json.Marshal(map[string]any{
		"agent":     "claude",
		"workspace": map[string]any{"mode": "path", "path": projectDir},
		"folders": []map[string]any{{
			"alias":  "ticket-ctx",
			"type":   "virtual",
			"access": "ro",
			"files":  []map[string]any{{"path": "ticket.md", "content": "# Fix timeout"}},
		}},
		"skills": []map[string]any{{
			"source":  "inline",
			"name":    "billing-rules",
			"skillMd": "---\nname: billing-rules\n---\nCheck retries.\n",
		}},
		"mcps": []map[string]any{{
			"name":      "jira",
			"transport": "streamable_http",
			"url":       "https://mcp.corp.internal/jira",
		}},
	})
	createReq := httptest.NewRequest(http.MethodPost, "/api/sdk/sessions", bytes.NewReader(createRaw))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("Authorization", "Bearer "+embedToken)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, createReq)
	if w.Code != http.StatusOK {
		t.Fatalf("create session failed: %d %s", w.Code, w.Body.String())
	}
	var sessResp struct {
		Data struct {
			SessionID string `json:"sessionId"`
			Agent     string `json:"agent"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &sessResp)
	if sessResp.Data.SessionID == "" || sessResp.Data.Agent != "claude" {
		t.Fatalf("unexpected session response: %s", w.Body.String())
	}

	// 8. Switch agent from claude -> codex while preserving workspace & overlay.
	switchRaw, _ := json.Marshal(map[string]any{
		"agent":        "codex",
		"strategy":     "handoff",
		"handoffBrief": "Continue fixing retry policy",
	})
	swReq := httptest.NewRequest(http.MethodPost, "/api/sdk/sessions/"+sessResp.Data.SessionID+"/switch-agent", bytes.NewReader(switchRaw))
	swReq.Header.Set("Content-Type", "application/json")
	swReq.Header.Set("Authorization", "Bearer "+embedToken)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, swReq)
	if w.Code != http.StatusOK {
		t.Fatalf("switch agent failed: %d %s", w.Code, w.Body.String())
	}

	// 9. Mint single-use WS ticket and verify it authenticates once and fails on replay.
	wsTicketReq := httptest.NewRequest(http.MethodPost, "/api/sdk/ws-ticket", nil)
	wsTicketReq.Header.Set("Authorization", "Bearer "+embedToken)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, wsTicketReq)
	if w.Code != http.StatusOK {
		t.Fatalf("mint ws-ticket failed: %d %s", w.Code, w.Body.String())
	}
	var wsResp struct {
		Data struct {
			Ticket string `json:"ticket"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &wsResp)
	if wsResp.Data.Ticket == "" {
		t.Fatalf("empty ws ticket")
	}

	// First use of ticket passes auth middleware.
	t1 := httptest.NewRequest(http.MethodGet, "/api/sdk/agents?ws_ticket="+wsResp.Data.Ticket, nil)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, t1)
	if w.Code != http.StatusOK {
		t.Fatalf("expected ws ticket first use 200, got %d", w.Code)
	}
	// Replay of single-use ticket fails with 401.
	t2 := httptest.NewRequest(http.MethodGet, "/api/sdk/agents?ws_ticket="+wsResp.Data.Ticket, nil)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, t2)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected ws ticket replay 401, got %d", w.Code)
	}

	// 10. Security guardrail: SDK tokens are restricted strictly to /api/sdk/* and owned /api/term/native/*
	// and cannot access host shell sessions or non-SDK admin routes.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/native-sessions", `{"loginShell":true}`},
		{http.MethodGet, "/api/native-sessions", ""},
		{http.MethodGet, "/api/term/host-shell", ""},
		{http.MethodGet, "/api/term/native/host-shell", ""},
		{http.MethodGet, "/api/env", ""},
		{http.MethodGet, "/api/projects", ""},
		{http.MethodGet, "/api/sessions", ""},
		{http.MethodGet, "/api/info", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+embedToken)
		w = httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for SDK token on %s %s, got %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// Verify CORS never sets Allow-Credentials: true and does not emit CORS headers on admin endpoints.
	corsCheck := httptest.NewRequest(http.MethodGet, "/api/sdk/agents", nil)
	corsCheck.Header.Set("Origin", "https://thirdparty.example.com")
	corsCheck.Header.Set("Authorization", "Bearer "+embedToken)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, corsCheck)
	if w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("SDK CORS must not set Access-Control-Allow-Credentials, got %q", w.Header().Get("Access-Control-Allow-Credentials"))
	}
	adminCors := httptest.NewRequest(http.MethodOptions, "/api/env", nil)
	adminCors.Header.Set("Origin", "https://thirdparty.example.com")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, adminCors)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("non-SDK admin route must not emit SDK CORS headers, got %q", w.Header().Get("Access-Control-Allow-Origin"))
	}

	// 11. Hosted iframe embed page returns configured frame-ancestors CSP.
	embReq := httptest.NewRequest(http.MethodGet, "/embed/agent", nil)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, embReq)
	if w.Code != http.StatusOK || w.Header().Get("Content-Security-Policy") != "frame-ancestors 'self' https://thirdparty.example.com" {
		t.Fatalf("unexpected embed response: code=%d csp=%q", w.Code, w.Header().Get("Content-Security-Policy"))
	}
}
