package sessions

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"

	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

// Sessions created before the readable id format keep their original names; the
// close endpoint must accept those names instead of validating them as new ids.
func TestCloseAcceptsLegacySessionName(t *testing.T) {
	if apitest.RunInLifecycleInstance(t) {
		return
	}
	rt := runtime.New()
	h := newSessionFixture(rt.DataDir)
	router := gin.New()
	router.POST("/operations", h.LifecycleAccept)

	name := "swarm-multi-agent-1329-web"
	payload, err := json.Marshal(map[string]any{
		"kind":       "close",
		"resourceId": name,
		"requestKey": "legacy-close-" + name,
		"intent": map[string]any{
			"mode":            "keep",
			"sessionIdentity": "dormant:" + name + ":2026-06-26T10:51:10.546225+08:00",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest("POST", "/operations", bytes.NewReader(payload)))
	if response.Code != http.StatusAccepted {
		t.Fatalf("legacy close: HTTP %d %s", response.Code, response.Body.String())
	}
}
