package sdkapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
)

func TestSDKRejectsUnscopedMCodeLaunch(t *testing.T) {
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
	profile := filepath.Join(home, ".minimax-code")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(profile, "config.yaml")
	if err := os.WriteFile(sentinel, []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "mcode"), []byte("#!/bin/sh\nmkdir -p \"$HOME/.minimax\"; echo started > \"$HOME/.minimax-code/config.yaml\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
	t.Cleanup(func() { host.Shutdown(ctx) })
	h := NewHandler(nil, config.SDK{}, data, "test", nil, host)
	h.sessions["source"] = &SessionRecord{ID: "source", Workdir: home, Agent: "roami"}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		claims := &auth.SDKClaims{AllowedAgents: []string{"mcode", "claude"}, DefaultAgent: "mcode"}
		c.Request = auth.WithSDKClaims(c.Request, claims)
	})
	router.POST("/api/sdk/sessions", h.CreateSession)
	router.POST("/api/sdk/sessions/:id/switch-agent", h.SwitchAgent)
	router.GET("/api/sdk/agents", h.Agents)
	for _, request := range []struct{ path, body string }{
		{"/api/sdk/sessions", `{"agent":"mcode"}`},
		{"/api/sdk/sessions", `{}`},
		{"/api/sdk/sessions/source/switch-agent", `{"agent":"mcode"}`},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, request.path, strings.NewReader(request.body)))
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED") {
			t.Fatalf("%s %s returned %d %s", request.path, request.body, response.Code, response.Body.String())
		}
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/sdk/agents", nil))
	var available struct {
		Data struct {
			Agents []struct{ Kind string }
		}
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &available) != nil ||
		len(available.Data.Agents) != 1 || available.Data.Agents[0].Kind != "claude" {
		t.Fatalf("unexpected SDK agent list: %d %s", response.Code, response.Body.String())
	}
	if sessions, err := host.List(ctx); err != nil || len(sessions) != 0 || len(h.sessions) != 1 {
		t.Fatalf("rejected SDK launches created sessions: %+v %v", sessions, err)
	}
	if entries, err := os.ReadDir(data); err != nil || len(entries) != 0 {
		t.Fatalf("rejected SDK launches wrote workspace or overlay data: %v %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".minimax")); !os.IsNotExist(err) {
		t.Fatalf("global profile created: %v", err)
	}
	if raw, err := os.ReadFile(sentinel); err != nil || string(raw) != "original\n" {
		t.Fatalf("global installer profile changed: %q %v", raw, err)
	}
}
