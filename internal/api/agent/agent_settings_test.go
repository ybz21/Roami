package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
)

func TestAgentSettingsHTTPReadValidateAndSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("MINIMAX_DATA_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	router := gin.New()
	h := &Handler{AgentProviders: agentproviders.NewStore(t.TempDir())}
	router.GET("/agent/professional", h.ProfessionalAgents)
	router.GET("/agent/professional/:kind/native-settings", h.AgentNativeSettings)
	router.PUT("/agent/professional/:kind/native-settings", h.SaveAgentNativeSettings)

	// Professional agents discovery marks native-settings capability.
	listResp := httptest.NewRecorder()
	router.ServeHTTP(listResp, httptest.NewRequest(http.MethodGet, "/agent/professional", nil))
	if listResp.Code != http.StatusOK {
		t.Fatalf("list: %d %s", listResp.Code, listResp.Body.String())
	}
	var listBody struct {
		Agents []struct {
			Kind     string `json:"kind"`
			Settings bool   `json:"settings"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(listResp.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	for _, row := range listBody.Agents {
		if !row.Settings {
			t.Fatalf("agent %q missing settings=true flag", row.Kind)
		}
	}

	// Read and update mcode YAML settings + antigravity JSON settings.
	for _, tc := range []struct {
		kind    string
		name    string
		path    string
		valid   string
		invalid string
	}{
		{"mcode", "config", "~/.minimax/config.yaml", "logLevel: debug\n", "defaultModel: [broken"},
		{"antigravity", "settings", "~/.gemini/antigravity-cli/settings.json", "{\n  \"theme\": \"dark\"\n}\n", "{bad"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			getResp := httptest.NewRecorder()
			router.ServeHTTP(getResp, httptest.NewRequest(http.MethodGet, "/agent/professional/"+tc.kind+"/native-settings", nil))
			if getResp.Code != http.StatusOK {
				t.Fatalf("GET native-settings: %d %s", getResp.Code, getResp.Body.String())
			}
			var view agentproviders.NativeSettingsView
			if err := json.Unmarshal(getResp.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
			if view.Kind != tc.kind || view.Revision == "" || len(view.Files) != 1 {
				t.Fatalf("unexpected GET view: %+v", view)
			}
			if view.Files[0].Path != tc.path {
				t.Fatalf("expected path %q, got %q", tc.path, view.Files[0].Path)
			}

			// Invalid syntax returns 409 AGENT_CONFIG_INVALID with message detail.
			badPayload, _ := json.Marshal(map[string]string{"name": tc.name, "content": tc.invalid, "revision": view.Revision})
			badResp := httptest.NewRecorder()
			router.ServeHTTP(badResp, httptest.NewRequest(http.MethodPut, "/agent/professional/"+tc.kind+"/native-settings", bytes.NewReader(badPayload)))
			if badResp.Code != http.StatusConflict || !strings.Contains(badResp.Body.String(), "AGENT_CONFIG_INVALID") || !strings.Contains(badResp.Body.String(), `"message"`) {
				t.Fatalf("expected 409 AGENT_CONFIG_INVALID with detail, got %d %s", badResp.Code, badResp.Body.String())
			}

			// Valid content saves cleanly.
			okPayload, _ := json.Marshal(map[string]string{"name": tc.name, "content": tc.valid, "revision": view.Revision})
			okResp := httptest.NewRecorder()
			router.ServeHTTP(okResp, httptest.NewRequest(http.MethodPut, "/agent/professional/"+tc.kind+"/native-settings", bytes.NewReader(okPayload)))
			if okResp.Code != http.StatusOK {
				t.Fatalf("PUT native-settings: %d %s", okResp.Code, okResp.Body.String())
			}
			var updated agentproviders.NativeSettingsView
			if err := json.Unmarshal(okResp.Body.Bytes(), &updated); err != nil {
				t.Fatal(err)
			}
			if updated.Files[0].Content != tc.valid || !updated.Files[0].Exists || updated.Revision == view.Revision {
				t.Fatalf("unexpected updated view: %+v", updated)
			}

			// Stale revision returns 409 AGENT_CONFIG_CHANGED.
			staleResp := httptest.NewRecorder()
			router.ServeHTTP(staleResp, httptest.NewRequest(http.MethodPut, "/agent/professional/"+tc.kind+"/native-settings", bytes.NewReader(okPayload)))
			if staleResp.Code != http.StatusConflict || !strings.Contains(staleResp.Body.String(), "AGENT_CONFIG_CHANGED") {
				t.Fatalf("expected 409 AGENT_CONFIG_CHANGED, got %d %s", staleResp.Code, staleResp.Body.String())
			}
		})
	}

	// Unknown agent kind returns 400.
	unknownResp := httptest.NewRecorder()
	router.ServeHTTP(unknownResp, httptest.NewRequest(http.MethodGet, "/agent/professional/unknown/native-settings", nil))
	if unknownResp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown kind, got %d %s", unknownResp.Code, unknownResp.Body.String())
	}
}
