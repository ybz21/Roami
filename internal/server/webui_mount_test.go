package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/server/auth"
)

func TestMountWebReturns503WithoutLegacyFallbackWhenMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	mountWeb(r, "", "", nil)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET / status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	body := rec.Body.String()
	if strings.Contains(body, "ttmux 控制台") {
		t.Fatalf("missing WebUI must never serve retired ttmux console")
	}
	if !strings.Contains(body, "build-roami.sh") {
		t.Fatalf("503 diagnostic page should guide builder to scripts/build/build-roami.sh, got: %s", body)
	}

	apiRec := httptest.NewRecorder()
	r.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/unknown", nil))
	if apiRec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/unknown status = %d, want %d", apiRec.Code, http.StatusNotFound)
	}
}

func TestMountWebAndVersionReportReactWebUI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	const html = "<!doctype html><title>Roami</title><div id=\"root\"></div>"
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}

	checkVersion := func(frontendDir string, wantWebUI bool) {
		t.Helper()
		r := gin.New()
		mountPublic(r, auth.New("secret", "", "", 5, 60, nil), Config{
			FrontendDir: frontendDir,
			Version:     "test-v1",
		})
		mountWeb(r, frontendDir, "", nil)

		vRec := httptest.NewRecorder()
		r.ServeHTTP(vRec, httptest.NewRequest(http.MethodGet, "/api/version", nil))
		if vRec.Code != http.StatusOK {
			t.Fatalf("GET /api/version status = %d", vRec.Code)
		}
		var payload struct {
			Data struct {
				Version string `json:"version"`
				WebUI   bool   `json:"webui"`
			} `json:"data"`
		}
		if err := json.Unmarshal(vRec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode /api/version: %v", err)
		}
		if payload.Data.WebUI != wantWebUI {
			t.Fatalf("frontendDir=%q webui=%v, want %v", frontendDir, payload.Data.WebUI, wantWebUI)
		}

		rootRec := httptest.NewRecorder()
		r.ServeHTTP(rootRec, httptest.NewRequest(http.MethodGet, "/", nil))
		if wantWebUI {
			if rootRec.Code != http.StatusOK || !strings.Contains(rootRec.Body.String(), "<div id=\"root\">") {
				t.Fatalf("GET / with WebUI got %d %q", rootRec.Code, rootRec.Body.String())
			}
		} else if rootRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET / without WebUI got %d, want 503", rootRec.Code)
		}
	}

	checkVersion(dir, true)
	checkVersion("", false)
}
