package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
)

func TestAgentRegistryIncludesUninstalledHarnessesWithoutProbes(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	router := gin.New()
	router.GET("/agent/registry", (&Handler{}).AgentRegistry)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/agent/registry", nil))
	var body struct {
		Agents []agent.Descriptor `json:"agents"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil || len(body.Agents) != len(agent.Kinds()) {
		t.Fatalf("registry mismatch: %s", response.Body)
	}
	found := map[string]agent.Descriptor{}
	for _, row := range body.Agents {
		found[row.Kind] = row
		if row.Kind == "deepseek" || row.Kind == "gemini" {
			t.Fatal("removed Harness still advertised")
		}
		if row.Capabilities.DriverMode != row.DriverMode || row.Capabilities.Models != row.Models || row.Capabilities.CanInstall != row.CanInstall || !row.Capabilities.Managed {
			t.Fatalf("capabilities out of sync with descriptor for %s: %+v", row.Kind, row)
		}
		if row.Kind == "mcode" && (!row.Models || !row.Capabilities.Models) {
			t.Fatalf("MiniMax Code model management missing: %+v", row)
		}
		if row.Kind == "antigravity" && (row.Command != "agy" || row.DisplayName != "Antigravity CLI" || !row.Interactive || !row.CanInstall || row.Capabilities.AllowImages) {
			t.Fatalf("invalid Antigravity descriptor: %+v", row)
		}
		if row.Kind == "claude" && (!row.Capabilities.PinsConvID || !row.Capabilities.PromptPanel || !row.Capabilities.Transcript) {
			t.Fatalf("invalid Claude capabilities: %+v", row.Capabilities)
		}
		if row.Kind == "codex" && (row.Capabilities.PinsConvID || !row.Capabilities.ReasoningEffort || !row.Capabilities.Transcript) {
			t.Fatalf("invalid Codex capabilities: %+v", row.Capabilities)
		}
	}
	for _, kind := range []string{"claude", "codex", "antigravity", "opencode", "pi", "mcode", "native"} {
		if _, ok := found[kind]; !ok {
			t.Fatalf("registered agent %s omitted", kind)
		}
	}
}
