package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	_ "github.com/ybz21/Roami/internal/plugin/builtin"
)

func TestPluginUIAssetsLoadWithoutCookieWhileAPIsStayProtected(t *testing.T) {
	dir := t.TempDir()
	r := New(Config{
		Password: "test-password",
		DataDir:  dir,
		LogsDir:  dir,
	})

	// Sandboxed iframe (opaque origin) fetches ./style.css and ./app.js without SameSite=Strict cookies.
	for _, asset := range []struct {
		path string
		mime string
	}{
		{"/api/plugins/roam.im-bridge/ui/index.html", "text/html"},
		{"/api/plugins/roam.im-bridge/ui/style.css", "text/css"},
		{"/api/plugins/roam.im-bridge/ui/app.js", "application/javascript"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:13579"+asset.path, nil)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s without cookie = %d, want 200 (body=%s)", asset.path, w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, asset.mime) {
			t.Fatalf("GET %s Content-Type = %q, want %q", asset.path, ct, asset.mime)
		}
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'none'") {
			t.Fatalf("GET %s missing strict CSP: %q", asset.path, csp)
		}
	}

	// Plugin data & command endpoints MUST remain 401 Unauthorized without auth cookie.
	for _, protected := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/plugins"},
		{http.MethodGet, "/api/plugins/roam.im-bridge/config"},
		{http.MethodPost, "/api/plugins/roam.im-bridge/run"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(protected.method, "http://127.0.0.1:13579"+protected.path, nil)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without cookie = %d, want 401", protected.method, protected.path, w.Code)
		}
	}
}
