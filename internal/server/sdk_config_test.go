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

	"github.com/ybz21/Roami/internal/server/auth"
)

func TestSDKConfigHotReloadAndAdminIsolation(t *testing.T) {
	dataDir := t.TempDir()
	cfgPath := filepath.Join(dataDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("web:\n  bind: 127.0.0.1:13579\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	adminPass := "adm-pass"
	engine := New(Config{
		DataDir:    dataDir,
		ConfigPath: cfgPath,
		Password:   adminPass,
		Version:    "test-1.0",
	})

	// 1. Before configuration, POST /api/sdk/tokens with admin password returns 401 with actionable hint.
	tokReq := httptest.NewRequest(http.MethodPost, "/api/sdk/tokens", strings.NewReader(`{"subject":"chem"}`))
	tokReq.Header.Set("Content-Type", "application/json")
	tokReq.Header.Set("X-Roami-SDK-Key", adminPass)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, tokReq)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "not configured") {
		t.Fatalf("expected 401 with unconfigured hint, got %d %s", w.Code, w.Body.String())
	}

	// 2. Log in as Roami admin to obtain session cookie.
	loginBody, _ := json.Marshal(map[string]string{"password": adminPass})
	loginReq := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, loginReq)
	if w.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d %s", w.Code, w.Body.String())
	}
	var adminCookie *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == auth.CookieName {
			adminCookie = ck
			break
		}
	}
	if adminCookie == nil {
		t.Fatal("missing admin session cookie")
	}

	// 3. Admin calls PUT /api/sdk/config to generate key + configure origins/roots/mcp hosts (hot reload).
	putBody, _ := json.Marshal(map[string]any{
		"enabled":         true,
		"generateApiKey":  true,
		"allowedOrigins":  []string{"https://chem.example.com", "http://127.0.0.1:5666"},
		"frameAncestors":  []string{"https://chem.example.com"},
		"allowedRoots":    []string{dataDir},
		"allowedMcpHosts": []string{"chem.example.com"},
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/sdk/config", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.AddCookie(adminCookie)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, putReq)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/sdk/config failed: %d %s", w.Code, w.Body.String())
	}
	var putResp struct {
		Data struct {
			Saved           bool   `json:"saved"`
			HotReloaded     bool   `json:"hotReloaded"`
			GeneratedAPIKey string `json:"generatedApiKey"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &putResp); err != nil || !putResp.Data.HotReloaded || !strings.HasPrefix(putResp.Data.GeneratedAPIKey, "rsk_") {
		t.Fatalf("unexpected PUT /api/sdk/config response: %s", w.Body.String())
	}
	sdkKey := putResp.Data.GeneratedAPIKey

	// 4. Persisted to config.yaml.
	savedYAML, err := os.ReadFile(cfgPath)
	if err != nil || !strings.Contains(string(savedYAML), sdkKey) || !strings.Contains(string(savedYAML), "https://chem.example.com") {
		t.Fatalf("expected sdk config persisted to %s, got:\n%s", cfgPath, string(savedYAML))
	}

	// 5. Hot-reloaded immediately: CORS preflight from new origin succeeds WITHOUT restart.
	corsReq := httptest.NewRequest(http.MethodOptions, "/api/sdk/agents", nil)
	corsReq.Header.Set("Origin", "https://chem.example.com")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, corsReq)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "https://chem.example.com" {
		t.Fatalf("expected hot-reloaded CORS 204, got %d acao=%q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}

	// 6. Hot-reloaded immediately: POST /api/sdk/tokens with generated SDK key returns 200; admin password still returns 401.
	badTok := httptest.NewRequest(http.MethodPost, "/api/sdk/tokens", strings.NewReader(`{"subject":"chem"}`))
	badTok.Header.Set("Content-Type", "application/json")
	badTok.Header.Set("X-Roami-SDK-Key", adminPass)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, badTok)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("admin password must NOT be accepted as X-Roami-SDK-Key, got %d", w.Code)
	}

	goodTok := httptest.NewRequest(http.MethodPost, "/api/sdk/tokens", strings.NewReader(`{"subject":"chem:user"}`))
	goodTok.Header.Set("Content-Type", "application/json")
	goodTok.Header.Set("X-Roami-SDK-Key", sdkKey)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, goodTok)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 minting EmbedToken with hot-reloaded SDK key, got %d %s", w.Code, w.Body.String())
	}
	var mintResp struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &mintResp); err != nil || mintResp.Data.Token == "" {
		t.Fatalf("invalid mint response: %s", w.Body.String())
	}

	// 7. EmbedToken CANNOT access /api/sdk/config (403 ADMIN_SESSION_REQUIRED).
	cfgReq := httptest.NewRequest(http.MethodGet, "/api/sdk/config", nil)
	cfgReq.Header.Set("Authorization", "Bearer "+mintResp.Data.Token)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, cfgReq)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for EmbedToken reading /api/sdk/config, got %d %s", w.Code, w.Body.String())
	}
}
