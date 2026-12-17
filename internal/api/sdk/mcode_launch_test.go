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
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
)

// TestSDKRejectsUnscopedMCodeLaunch verifies that when mcode cannot be prepared
// with a scoped lifecycle environment (e.g. unsupported binary), SDK fails closed
// without creating sessions, writing workspace/overlay state, or touching global profiles.
func TestSDKRejectsUnscopedMCodeLaunch(t *testing.T) {
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")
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
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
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

	// Incompatible mcode binary fails closed before creating workspace, overlay, or pane.
	for _, request := range []struct{ path, body string }{
		{"/api/sdk/sessions", `{"agent":"mcode"}`},
		{"/api/sdk/sessions", `{}`},
		{"/api/sdk/sessions/source/switch-agent", `{"agent":"mcode"}`},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, request.path, strings.NewReader(request.body)))
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "LIFECYCLE_SCOPED_LAUNCH_REQUIRED") {
			t.Fatalf("%s %s returned %d %s", request.path, request.body, response.Code, response.Body.String())
		}
	}

	// /api/sdk/agents dynamically includes mcode from the host registry with requiresScopedLaunch=true.
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/sdk/agents", nil))
	var available struct {
		Data struct {
			Agents []struct {
				Kind                 string `json:"kind"`
				RequiresScopedLaunch bool   `json:"requiresScopedLaunch"`
				OverlayMode          string `json:"overlayMode"`
			} `json:"agents"`
		} `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &available) != nil {
		t.Fatalf("unexpected SDK agent list: %d %s", response.Code, response.Body.String())
	}
	foundMCode := false
	for _, a := range available.Data.Agents {
		if a.Kind == "mcode" {
			foundMCode = true
			if !a.RequiresScopedLaunch || a.OverlayMode == "" {
				t.Fatalf("expected mcode metadata with requiresScopedLaunch and overlayMode, got %+v", a)
			}
		}
	}
	if !foundMCode {
		t.Fatalf("expected mcode to be dynamically discovered in /api/sdk/agents, got %+v", available.Data.Agents)
	}

	if sessions, err := host.List(ctx); err != nil || len(sessions) != 0 || len(h.sessions) != 1 {
		t.Fatalf("rejected SDK launches created sessions: %+v %v", sessions, err)
	}
	for _, dirName := range []string{"sdk-workspaces", "sdk-overlays", "sdk-tenants"} {
		if _, err := os.Stat(filepath.Join(data, dirName)); !os.IsNotExist(err) {
			t.Fatalf("rejected SDK launches wrote %s data: %v", dirName, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".minimax")); !os.IsNotExist(err) {
		t.Fatalf("global profile created: %v", err)
	}
	if raw, err := os.ReadFile(sentinel); err != nil || string(raw) != "original\n" {
		t.Fatalf("global installer profile changed: %q %v", raw, err)
	}
}

// TestSDKScopedMCodeLaunchSucceedsWithoutTouchingGlobalProfile verifies that a
// compatible mcode binary launches through the universal scoped lifecycle preparer.
func TestSDKScopedMCodeLaunchSucceedsWithoutTouchingGlobalProfile(t *testing.T) {
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")
	t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
	profile := filepath.Join(home, ".minimax-code")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(profile, "config.yaml")
	if err := os.WriteFile(sentinel, []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(data, "mcode-launch-env.txt")
	script := `#!/bin/sh
case "$1" in
  --version) echo "0.8.7"; exit 0 ;;
  --help) echo "Usage: mcode --session [id] --tui-mode <mode>"; exit 0 ;;
esac
printf "DATA_DIR=%s\nPROFILE=%s\nARGS=%s\n" "$MINIMAX_DATA_DIR" "$MINIMAX_PROFILE" "$*" > ` + shellSingleQuote(receipt) + `
`
	if err := os.WriteFile(filepath.Join(home, "mcode"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(ctx) })
	h := NewHandler(nil, config.SDK{}, data, "test", nil, host)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		claims := &auth.SDKClaims{
			AllowedAgents:        []string{"mcode"},
			DefaultAgent:         "mcode",
			AllowCreateEphemeral: true,
		}
		c.Request = auth.WithSDKClaims(c.Request, claims)
	})
	router.POST("/api/sdk/sessions", h.CreateSession)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sdk/sessions", strings.NewReader(`{"agent":"mcode"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("expected scoped mcode launch 200, got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data SessionRecord `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	expectedDataDir := filepath.Join(home, ".minimax")
	if resp.Data.Overlay == nil || resp.Data.Overlay.EnvPreview["MINIMAX_DATA_DIR"] != expectedDataDir {
		t.Fatalf("expected global MINIMAX_DATA_DIR=%q in envPreview, got %+v", expectedDataDir, resp.Data.Overlay)
	}

	// Wait briefly for the native shell pane to execute the submitted scoped mcode command.
	deadline := time.Now().Add(3 * time.Second)
	var recorded string
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(receipt); err == nil && len(raw) > 0 {
			recorded = string(raw)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(recorded, "DATA_DIR="+expectedDataDir) || !strings.Contains(recorded, "--tui-mode fullscreen") {
		t.Fatalf("expected global mcode launch receipt with MINIMAX_DATA_DIR and --tui-mode fullscreen, got %q", recorded)
	}
	if raw, err := os.ReadFile(sentinel); err != nil || string(raw) != "original\n" {
		t.Fatalf("global installer profile changed: %q %v", raw, err)
	}

	// Security guardrail: once the directly-exec'd mcode process finishes, the pane must exit
	// cleanly rather than dropping back to an interactive host shell prompt.
	exitDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(exitDeadline) {
		st, obsErr := host.Observe(ctx, resp.Data.ID)
		if obsErr == nil && st.Status == "exited" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	st, obsErr := host.Observe(ctx, resp.Data.ID)
	if obsErr != nil || st.Status != "exited" {
		t.Fatalf("expected agent pane to exit without falling back to host shell, got status=%q err=%v", st.Status, obsErr)
	}

	// Refuse empty or interactive shell binaries in startAgentNativePane.
	for _, badBin := range []string{"", "/bin/sh", "/bin/bash", "/usr/bin/zsh", "fish"} {
		if _, err := h.startAgentNativePane(ctx, nativePaneLaunchOpts{
			SessionID: "sdk-bad-shell",
			Label:     "bad",
			Workdir:   data,
			Plan:      &preparedNativeLaunch{binary: badBin},
		}); err == nil {
			t.Fatalf("expected startAgentNativePane to reject shell/empty binary %q", badBin)
		}
	}
}
