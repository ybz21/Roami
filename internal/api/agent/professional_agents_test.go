package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestProfessionalAgentsWithoutPluginDaemon(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	router := gin.New()
	a := &Handler{}
	router.GET("/agent/professional", a.ProfessionalAgents)
	router.POST("/agent/professional/:kind/install", a.InstallProfessionalAgent)
	router.POST("/agent/professional/:kind/check", a.CheckProfessionalAgent)
	r := httptest.NewRecorder()
	router.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/agent/professional", nil))
	var body struct {
		Agents []struct {
			Kind string `json:"kind"`
		} `json:"agents"`
	}
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &body) != nil || len(body.Agents) < 4 {
		t.Fatalf("discovery failed: %d %s", r.Code, r.Body)
	}
	r = httptest.NewRecorder()
	router.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/agent/professional/unsupported/check", nil))
	if r.Code != http.StatusBadRequest {
		t.Fatalf("invalid check: %d %s", r.Code, r.Body)
	}
	r = httptest.NewRecorder()
	router.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/agent/professional/unsupported/install", nil))
	if r.Code != http.StatusBadRequest {
		t.Fatalf("invalid install: %d %s", r.Code, r.Body)
	}
}

func TestInstallFailureResponseCarriesReason(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "npm"), []byte("#!/bin/sh\nprintf 'npm error code E404\\n' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin)
	router := gin.New()
	a := &Handler{}
	router.POST("/agent/professional/:kind/install", a.InstallProfessionalAgent)
	r := httptest.NewRecorder()
	router.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/agent/professional/claude/install", nil))
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if r.Code != http.StatusInternalServerError || json.Unmarshal(r.Body.Bytes(), &body) != nil {
		t.Fatalf("install failure: %d %s", r.Code, r.Body)
	}
	if body.Error.Code != "AGENT_INSTALL_FAILED" || !strings.Contains(body.Error.Message, "E404") {
		t.Fatalf("reason lost: %+v", body.Error)
	}
}
