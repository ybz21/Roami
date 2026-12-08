package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/command"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/cli"
)

type pluginRouteRunner struct {
	command.Runner
	args []string
}

func TestBuiltinPluginLifecycleRoutesForbidden(t *testing.T) {
	apitest.IsolateStorage(t, t.TempDir())
	a := &API{CLI: app.SessionClient{}}
	router := gin.New()
	router.POST("/api/plugins/:id/disable", a.PluginSetEnabled(false))
	router.DELETE("/api/plugins/:id", a.PluginUninstall)
	for _, tc := range []struct {
		method, path, message string
	}{
		{http.MethodPost, "/api/plugins/roam.cron/disable", "cannot disable roam.cron"},
		{http.MethodDelete, "/api/plugins/roam.host-monitor", "cannot uninstall roam.host-monitor"},
		{http.MethodDelete, "/api/plugins/roam.im-bridge?purge=1", "cannot uninstall roam.im-bridge"},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		var body struct {
			Error struct{ Code, Message string }
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusForbidden ||
			body.Error.Code != "BUILTIN_PLUGIN_PROTECTED" || !strings.Contains(body.Error.Message, tc.message) {
			t.Errorf("%s %s: got %d %s (%v)", tc.method, tc.path, w.Code, w.Body, err)
		}
	}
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
