package sdkapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent/mcode"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
)

func TestSDKMCodeBYOKModelDiscoveryAndSafePatchValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	mcodeDir := t.TempDir()
	if err := os.Chmod(mcodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(mcode.DataDirEnv, mcodeDir)

	cfgYAML := `defaultModel: "custom_provider:Roami Gateway/roami.gateway/local/node1/gateway/source/guiji/deepseek-ai/DeepSeek-V4.1-Flash"
custom_provider:
  "Roami Gateway":
    name: "Roami Gateway"
    options:
      apiKey: "sk-super-secret-must-not-leak"
      baseURL: "http://127.0.0.1:9999/v1"
    models:
      "roami.gateway/local/node1/gateway/source/guiji/deepseek-ai/DeepSeek-V4.1-Flash": {}
      "roami.gateway/local/node1/gateway/source/qwen-plan/qwen4-max": {}
provider:
  minimax:
    name: MiniMax
    model_order:
      - MiniMax-M4
      - DeepSeek-Flash
    models:
      MiniMax-M4:
        name: M4
      DeepSeek-Flash:
        name: DeepSeek-Flash-1214
`
	if err := os.WriteFile(filepath.Join(mcodeDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(nil, config.SDK{Enabled: true, AllowedRoots: []string{dataDir}}, dataDir, "test", nil, nil)
	t.Cleanup(func() {
		if h.Store != nil {
			_ = h.Store.Close()
		}
	})

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = auth.WithSDKClaims(c.Request, &auth.SDKClaims{
			Subject:              "alice",
			AppID:                "chemmind",
			AllowedAgents:        []string{"mcode", "claude"},
			AllowCreateEphemeral: true,
		})
		c.Next()
	})
	r.GET("/api/sdk/agents", h.Agents)
	r.POST("/api/sdk/sessions", h.CreateSession)
	r.PATCH("/api/sdk/sessions/:id", h.PatchSession)

	// 1. /api/sdk/agents exposes configured BYOK models without leaking apiKey.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sdk/agents", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/sdk/agents: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sk-super-secret-must-not-leak") {
		t.Fatalf("GET /api/sdk/agents leaked apiKey: %s", w.Body.String())
	}
	var agentsResp struct {
		Data struct {
			Agents []struct {
				Kind            string             `json:"kind"`
				DefaultModel    string             `json:"defaultModel"`
				ModelSwitchMode string             `json:"modelSwitchMode"`
				AvailableModels []AgentModelOption `json:"availableModels"`
			} `json:"agents"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &agentsResp); err != nil {
		t.Fatal(err)
	}
	var mcodeInfo *struct {
		Kind            string             `json:"kind"`
		DefaultModel    string             `json:"defaultModel"`
		ModelSwitchMode string             `json:"modelSwitchMode"`
		AvailableModels []AgentModelOption `json:"availableModels"`
	}
	for i := range agentsResp.Data.Agents {
		if agentsResp.Data.Agents[i].Kind == "mcode" {
			mcodeInfo = &agentsResp.Data.Agents[i]
		}
	}
	if mcodeInfo == nil {
		t.Fatalf("mcode agent missing from /api/sdk/agents")
	}
	if mcodeInfo.ModelSwitchMode != "restart" {
		t.Fatalf("expected mcode modelSwitchMode=restart, got %q", mcodeInfo.ModelSwitchMode)
	}
	if len(mcodeInfo.AvailableModels) < 4 || mcodeInfo.AvailableModels[0].Label != "DeepSeek-V4.1-Flash" {
		t.Fatalf("expected DeepSeek-V4.1-Flash first in availableModels, got %+v", mcodeInfo.AvailableModels)
	}

	// 2. Create session and test PATCH model resolution + rejection of unconfigured models.
	wCreate := httptest.NewRecorder()
	r.ServeHTTP(wCreate, httptest.NewRequest(http.MethodPost, "/api/sdk/sessions", strings.NewReader(`{"agent":"mcode"}`)))
	if wCreate.Code != http.StatusOK {
		t.Fatalf("create mcode session: %d %s", wCreate.Code, wCreate.Body.String())
	}
	var created struct {
		Data SessionRecord `json:"data"`
	}
	_ = json.Unmarshal(wCreate.Body.Bytes(), &created)

	// Valid short label resolves to canonical custom_provider ref.
	wPatchOK := httptest.NewRecorder()
	r.ServeHTTP(wPatchOK, httptest.NewRequest(http.MethodPatch, "/api/sdk/sessions/"+created.Data.ID, bytes.NewBufferString(`{"model":"qwen4-max"}`)))
	if wPatchOK.Code != http.StatusOK {
		t.Fatalf("expected 200 patching configured model, got %d %s", wPatchOK.Code, wPatchOK.Body.String())
	}
	var patched struct {
		Data SessionRecord `json:"data"`
	}
	_ = json.Unmarshal(wPatchOK.Body.Bytes(), &patched)
	if !strings.HasPrefix(patched.Data.Model, "custom_provider:Roami Gateway/") || !strings.HasSuffix(patched.Data.Model, "/qwen4-max") {
		t.Fatalf("expected canonical custom_provider model, got %q", patched.Data.Model)
	}

	// Unconfigured model fails cleanly with 400 MODEL_NOT_CONFIGURED instead of trapping MCode TUI.
	wPatchBad := httptest.NewRecorder()
	r.ServeHTTP(wPatchBad, httptest.NewRequest(http.MethodPatch, "/api/sdk/sessions/"+created.Data.ID, bytes.NewBufferString(`{"model":"nonexistent-provider-model"}`)))
	if wPatchBad.Code != http.StatusBadRequest || !strings.Contains(wPatchBad.Body.String(), "MODEL_NOT_CONFIGURED") {
		t.Fatalf("expected 400 MODEL_NOT_CONFIGURED, got %d %s", wPatchBad.Code, wPatchBad.Body.String())
	}
}
