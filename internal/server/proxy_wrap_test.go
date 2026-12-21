package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/server/auth"
)

func TestNormalizeBasePath(t *testing.T) {
	cases := map[string]string{
		"":          "",
		"/":         "",
		"roami":     "/roami",
		"/roami/":   "/roami",
		"/a/b/":     "/a/b",
		"  /roami ": "/roami",
	}
	for in, want := range cases {
		if got := NormalizeBasePath(in); got != want {
			t.Fatalf("NormalizeBasePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInjectBasePathHTML(t *testing.T) {
	in := []byte(`<!doctype html><html><head><meta charset="utf-8"></head><body>ok</body></html>`)
	got := string(InjectBasePathHTML(in, "/roami"))
	if !strings.Contains(got, `<head><base href="/roami/"><script>window.__ROAMI_BASE__="/roami";</script>`) {
		t.Fatalf("unexpected injected html: %s", got)
	}
	if unchanged := string(InjectBasePathHTML(in, "")); unchanged != string(in) {
		t.Fatalf("empty basePath should not modify html")
	}
}

func TestWrapHandlerProxyTokenAndBasePath(t *testing.T) {
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "roami.token")
	if err := os.WriteFile(tokPath, []byte("secret-token-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotPath string
	var gotInternal bool
	var gotHeader string
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotInternal = auth.IsInternal(r)
		gotHeader = r.Header.Get(ProxyTokenHeader)
		w.WriteHeader(http.StatusOK)
	})
	h, err := WrapHandler(inner, "/roami", tokPath)
	if err != nil {
		t.Fatal(err)
	}

	// Missing token -> 401
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/roami/api/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", rec.Code)
	}

	// Bare basePath with valid token -> 307 to /roami/
	req := httptest.NewRequest(http.MethodGet, "/roami?x=1", nil)
	req.Header.Set(ProxyTokenHeader, "secret-token-123")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/roami/?x=1" {
		t.Fatalf("bare basePath redirect = %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Valid token + prefixed path -> stripped path, internal=true, header removed
	req = httptest.NewRequest(http.MethodGet, "/roami/api/me", nil)
	req.Header.Set(ProxyTokenHeader, "secret-token-123")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotPath != "/api/me" || !gotInternal || gotHeader != "" {
		t.Fatalf("unexpected wrapped result: code=%d path=%q internal=%v hdr=%q", rec.Code, gotPath, gotInternal, gotHeader)
	}

	// Valid token + already-stripped path (when upstream proxy strips /roami) -> still works
	req = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set(ProxyTokenHeader, "secret-token-123")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotPath != "/api/health" || !gotInternal {
		t.Fatalf("already-stripped path failed: code=%d path=%q internal=%v", rec.Code, gotPath, gotInternal)
	}
}
