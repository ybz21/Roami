package sdkapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/sdk"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
)

type futureRegisteredAgent struct{ kind string }

func (a futureRegisteredAgent) Kind() string           { return a.kind }
func (futureRegisteredAgent) DisplayName() string      { return "Future Harness" }
func (futureRegisteredAgent) Bin() string              { return "future-cli" }
func (futureRegisteredAgent) PinsConversationID() bool { return false }
func (futureRegisteredAgent) InteractiveArgs(agent.StartOpts) []string {
	return []string{"--interactive"}
}
func (futureRegisteredAgent) OneShotArgs(agent.StartOpts) []string { return []string{"--once"} }
func (futureRegisteredAgent) ResumeCommand(string) string          { return "" }
func (futureRegisteredAgent) DetectConversationID(string) string   { return "" }
func (futureRegisteredAgent) ConversationDir(string) string        { return "" }

// TestSDKSupportsDynamicallyRegisteredAgent proves that registering a new agent
// in internal/agent automatically enables discovery, session creation, generic overlay
// materialization, and agent switching in the SDK with zero SDK code edits.
func TestSDKSupportsDynamicallyRegisteredAgent(t *testing.T) {
	const customKind = "future-harness"
	agent.Register(futureRegisteredAgent{kind: customKind})

	dataDir := t.TempDir()
	h := NewHandler(nil, config.SDK{Enabled: true}, dataDir, "test", nil, nil)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		claims := &auth.SDKClaims{
			AllowCreateEphemeral: true,
			AllowInlineSkills:    true,
		}
		c.Request = auth.WithSDKClaims(c.Request, claims)
	})
	router.GET("/api/sdk/health", h.Health)
	router.GET("/api/sdk/agents", h.Agents)
	router.POST("/api/sdk/sessions", h.CreateSession)
	router.POST("/api/sdk/sessions/:id/switch-agent", h.SwitchAgent)

	// 1. Dynamic discovery via /api/sdk/agents returns the newly registered agent with generic overlay mode.
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sdk/agents", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/sdk/agents failed: %d %s", w.Code, w.Body.String())
	}
	var agentsResp struct {
		Data struct {
			Agents []struct {
				Kind        string `json:"kind"`
				DisplayName string `json:"displayName"`
				Command     string `json:"command"`
				OverlayMode string `json:"overlayMode"`
			} `json:"agents"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &agentsResp); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range agentsResp.Data.Agents {
		if item.Kind == customKind {
			found = true
			if item.DisplayName != "Future Harness" || item.Command != "future-cli" || item.OverlayMode != sdk.OverlayModeFor(customKind) {
				t.Fatalf("unexpected metadata for dynamically registered agent: %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("expected %q in /api/sdk/agents, got %+v", customKind, agentsResp.Data.Agents)
	}

	// 2. Creating a session with the newly registered agent succeeds and materializes generic overlay.
	createBody := `{"agent":"future-harness","skills":[{"source":"inline","name":"demo-skill","skillMd":"# Demo\n"}]}`
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sdk/sessions", strings.NewReader(createBody)))
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/sdk/sessions failed: %d %s", w.Code, w.Body.String())
	}
	var sessResp struct {
		Data SessionRecord `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sessResp); err != nil {
		t.Fatal(err)
	}
	if sessResp.Data.Agent != customKind || sessResp.Data.Overlay == nil || sessResp.Data.Overlay.EnvPreview["ROAMI_SDK_OVERLAY_DIR"] == "" {
		t.Fatalf("unexpected session record for custom agent: %+v", sessResp.Data)
	}

	// 3. Switching back and forth to the newly registered agent works seamlessly.
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sdk/sessions/"+sessResp.Data.ID+"/switch-agent", strings.NewReader(`{"agent":"roami"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("switch to roami failed: %d %s", w.Code, w.Body.String())
	}
	var switchResp struct {
		Data struct {
			Session SessionRecord `json:"session"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &switchResp); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sdk/sessions/"+switchResp.Data.Session.ID+"/switch-agent", strings.NewReader(`{"agent":"future-harness"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("switch back to future-harness failed: %d %s", w.Code, w.Body.String())
	}

	// 4. Unregistered agent kind is rejected with 400 UNKNOWN_AGENT_KIND.
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sdk/sessions", strings.NewReader(`{"agent":"unregistered-bot"}`)))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "UNKNOWN_AGENT_KIND") {
		t.Fatalf("expected 400 UNKNOWN_AGENT_KIND, got %d %s", w.Code, w.Body.String())
	}
}

func TestWritePolicyErrorMapsStoragePersistenceTo500(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	writePolicyError(c, fmt.Errorf("%w: sqlite database is closed", sdk.ErrStoragePersistence))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected HTTP 500, got %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"STORAGE_ERROR"`) || strings.Contains(w.Body.String(), "sqlite database is closed") {
		t.Fatalf("unexpected response body: %s", w.Body.String())
	}
}
