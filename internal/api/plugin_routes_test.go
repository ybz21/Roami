package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/command"
)

type pluginRouteRunner struct {
	command.Runner
	args []string
}

func (r *pluginRouteRunner) Run(args ...string) (string, error) {
	r.args = args
	return "ok", nil
}

func TestPluginSetEnabledReadsRunnerAtRequestTime(t *testing.T) {
	a := &API{}
	router := gin.New()
	router.POST("/plugins/:id/enable", a.PluginSetEnabled(true))
	router.POST("/plugins/:id/disable", a.PluginSetEnabled(false))

	runner := &pluginRouteRunner{}
	a.CLI = runner
	for _, verb := range []string{"enable", "disable"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/plugins/roam.fixture/"+verb, nil))
		if w.Code != http.StatusOK || w.Body.String() != `{"data":"ok"}` {
			t.Fatalf("%s: got %d %s", verb, w.Code, w.Body)
		}
		if want := []string{"plugin", verb, "roam.fixture"}; !slices.Equal(runner.args, want) {
			t.Fatalf("command = %q, want %q", runner.args, want)
		}
	}
}
