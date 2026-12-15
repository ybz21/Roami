package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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

func TestProfessionalAgentsDoesNotBlockOnSlowQuotaProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix shell stub")
	}
	home := t.TempDir()
	bin := t.TempDir()
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "1.5.29"
  exit 0
fi
if [ "$1" = "usage" ]; then
  sleep 0.6
  printf '{"command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.84}]}]}}}'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	router := gin.New()
	a := &Handler{}
	router.GET("/agent/professional", a.ProfessionalAgents)

	type agentRow struct {
		Kind      string `json:"kind"`
		Installed bool   `json:"installed"`
		Version   string `json:"version"`
		Quota     struct {
			State      string `json:"state"`
			Reason     string `json:"reason"`
			Refreshing bool   `json:"refreshing"`
			Windows    []struct {
				Remaining float64 `json:"remainingPercent"`
			} `json:"windows"`
		} `json:"quota"`
	}
	fetch := func() (agentRow, time.Duration) {
		t.Helper()
		start := time.Now()
		r := httptest.NewRecorder()
		router.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/agent/professional", nil))
		elapsed := time.Since(start)
		if r.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", r.Code, r.Body.String())
		}
		var body struct {
			Agents []agentRow `json:"agents"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for _, row := range body.Agents {
			if row.Kind == "antigravity" {
				return row, elapsed
			}
		}
		t.Fatalf("antigravity row missing")
		return agentRow{}, elapsed
	}

	first, elapsed := fetch()
	if elapsed > 450*time.Millisecond {
		t.Fatalf("GET /agent/professional blocked for %v on slow agy usage probe", elapsed)
	}
	if !first.Installed || first.Version != "1.5.29" || first.Quota.Reason != "loading" || !first.Quota.Refreshing {
		t.Fatalf("expected fast loading quota response, got %+v", first)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		next, _ := fetch()
		if next.Quota.State == "available" && !next.Quota.Refreshing && len(next.Quota.Windows) == 1 && next.Quota.Windows[0].Remaining == 84 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("background antigravity quota probe never populated cache")
}

func TestAntigravitySettingsAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	t.Setenv("HOME", home)
	router := gin.New()
	a := &Handler{}
	router.GET("/agent/professional/:kind/settings", a.AgentSettings)
	router.PUT("/agent/professional/:kind/settings", a.SaveAgentSettings)

	// Missing settings.json reports default "always" with explicit=false without mutating disk.
	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/agent/professional/antigravity/settings", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var got struct {
		AltScreenMode string `json:"altScreenMode"`
		Explicit      bool   `json:"explicit"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.AltScreenMode != "always" || got.Explicit {
		t.Fatalf("default GET = %+v, want always/false", got)
	}

	// PUT "never" writes settings.json and preserves other fields.
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(agyDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"theme":"dark"}`), 0600); err != nil {
		t.Fatal(err)
	}
	putRec := httptest.NewRecorder()
	putReq := httptest.NewRequest(http.MethodPut, "/agent/professional/antigravity/settings", strings.NewReader(`{"altScreenMode":"never"}`))
	putReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", putRec.Code, putRec.Body.String())
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var persisted map[string]any
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted["altScreenMode"] != "never" || persisted["theme"] != "dark" {
		t.Fatalf("persisted settings = %s", raw)
	}

	// Subsequent GET reflects explicit=true and "never".
	getRec2 := httptest.NewRecorder()
	router.ServeHTTP(getRec2, httptest.NewRequest(http.MethodGet, "/agent/professional/antigravity/settings", nil))
	if err := json.Unmarshal(getRec2.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.AltScreenMode != "never" || !got.Explicit {
		t.Fatalf("after PUT GET = %+v, want never/true", got)
	}

	// Reject unsupported agent kind and invalid mode.
	badKind := httptest.NewRecorder()
	router.ServeHTTP(badKind, httptest.NewRequest(http.MethodGet, "/agent/professional/codex/settings", nil))
	if badKind.Code != http.StatusBadRequest {
		t.Fatalf("unsupported kind status=%d, want 400", badKind.Code)
	}
	badMode := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPut, "/agent/professional/antigravity/settings", strings.NewReader(`{"altScreenMode":"bogus"}`))
	badReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(badMode, badReq)
	if badMode.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode status=%d, want 400", badMode.Code)
	}
}
