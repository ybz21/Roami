package command

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/pkg/plugin/manifest"
)

func setupPluginUIRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.UseRawPath = true
	h := &Handler{}
	r.GET("/api/plugins/:id/ui/*filepath", h.PluginUI)
	return r
}

func TestPluginUIServesBuiltinEmbedFSWithStrictOriginCSP(t *testing.T) {
	id := "test.builtin-ui"
	plugin.RegisterBuiltinUI(id, fstest.MapFS{
		"ui/dist/index.html": &fstest.MapFile{Data: []byte("<!doctype html><h1>Hello</h1>")},
		"ui/dist/app.js":     &fstest.MapFile{Data: []byte("console.log('ok')")},
	})
	r := setupPluginUIRouter()

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/plugins/"+id+"/ui/dist/index.html", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "<h1>Hello</h1>") {
		t.Fatalf("unexpected body: %s", w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, directive := range []string{
		"default-src http://127.0.0.1:8080",
		"script-src http://127.0.0.1:8080;",
		"connect-src 'none'",
		"object-src 'none'",
		"base-uri 'none'",
		"form-action 'none'",
		"frame-ancestors 'self'",
	} {
		if !strings.Contains(csp, directive) {
			t.Fatalf("CSP %q missing %q", csp, directive)
		}
	}
	if strings.Contains(csp, "script-src http://127.0.0.1:8080 'unsafe-inline'") {
		t.Fatalf("script-src must not allow unsafe-inline: %q", csp)
	}
	if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}

	// Reverse-proxied HTTPS request uses https origin
	reqTLS := httptest.NewRequest(http.MethodGet, "http://roami.local/api/plugins/"+id+"/ui/dist/app.js", nil)
	reqTLS.Header.Set("X-Forwarded-Proto", "https")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, reqTLS)
	if w2.Code != http.StatusOK || !strings.HasPrefix(w2.Header().Get("Content-Type"), "application/javascript") {
		t.Fatalf("js response = %d %q", w2.Code, w2.Header().Get("Content-Type"))
	}
	if !strings.Contains(w2.Header().Get("Content-Security-Policy"), "script-src https://roami.local;") {
		t.Fatalf("reverse-proxy CSP = %q", w2.Header().Get("Content-Security-Policy"))
	}

	// Malicious Host header must never inject CSP directives
	reqBadHost := httptest.NewRequest(http.MethodGet, "http://example.com/api/plugins/"+id+"/ui/dist/app.js", nil)
	reqBadHost.Host = "evil.com; script-src *"
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, reqBadHost)
	if strings.Contains(w3.Header().Get("Content-Security-Policy"), "evil.com") {
		t.Fatalf("host header injected into CSP: %q", w3.Header().Get("Content-Security-Policy"))
	}
}

func TestPluginUIServesExternalInstalledDirAndBlocksTraversalAndSymlinkEscapes(t *testing.T) {
	root := t.TempDir()
	homeDir := filepath.Join(root, "home")
	dataDir := filepath.Join(root, "data")
	t.Setenv("ROAMI_HOME", homeDir)
	t.Setenv("TTMUX_HOME", homeDir)
	t.Setenv("ROAMI_DATA", dataDir)
	t.Setenv("TTMUX_DATA", dataDir)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))

	env := plugin.NewEnv(runtime.Runtime{HomeDir: homeDir, DataDir: dataDir, Now: time.Now})
	store, err := plugin.Open(env)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	id := "acme.ext-ui"
	ver := "1.0.0"
	installDir := filepath.Join(env.InstalledRoot(), id, ver)
	uiDir := filepath.Join(installDir, "ui")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<div>external</div>"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Secret file outside ui/
	secretFile := filepath.Join(installDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink inside ui/ pointing outside ui/
	if err := os.Symlink(secretFile, filepath.Join(uiDir, "escape.txt")); err != nil {
		t.Fatal(err)
	}

	m := manifest.Manifest{
		ManifestVersion: 1,
		ID:              id,
		Publisher:       "acme",
		Name:            "ext-ui",
		Version:         ver,
		Main:            "main.sh",
		Runtime:         manifest.Runtime{Kind: "exec"},
		Contributes: manifest.Contribs{
			Views: []manifest.ViewContrib{{ID: "main", Entry: "ui/index.html", Slot: "subpage"}},
		},
	}
	if err := store.InstallExternal(m, installDir); err != nil {
		t.Fatal(err)
	}

	// Second plugin whose ui/ directory itself is a symlink to an outside directory
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "passwd"), []byte("root:x:0:0"), 0o644); err != nil {
		t.Fatal(err)
	}
	symID := "acme.sym-ui"
	symInstall := filepath.Join(env.InstalledRoot(), symID, "1.0.0")
	if err := os.MkdirAll(symInstall, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(symInstall, "ui")); err != nil {
		t.Fatal(err)
	}
	mSym := m
	mSym.ID = symID
	mSym.Name = "sym-ui"
	if err := store.InstallExternal(mSym, symInstall); err != nil {
		t.Fatal(err)
	}

	r := setupPluginUIRouter()

	// Valid file
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/plugins/"+id+"/ui/index.html", nil))
	if w.Code != http.StatusOK || w.Body.String() != "<div>external</div>" {
		t.Fatalf("external ui = %d %q", w.Code, w.Body.String())
	}

	// Encoded traversal must be rejected
	for _, bad := range []string{
		"/api/plugins/" + id + "/ui/%2e%2e/secret.txt",
		"/api/plugins/" + id + "/ui/a/%2e%2e/%2e%2e/secret.txt",
		"/api/plugins/" + id + "/ui/%5csecret.txt",
	} {
		wb := httptest.NewRecorder()
		r.ServeHTTP(wb, httptest.NewRequest(http.MethodGet, bad, nil))
		if wb.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400 (body=%s)", bad, wb.Code, wb.Body.String())
		}
	}

	// Symlink file escape inside ui/ must be forbidden
	ws := httptest.NewRecorder()
	r.ServeHTTP(ws, httptest.NewRequest(http.MethodGet, "/api/plugins/"+id+"/ui/escape.txt", nil))
	if ws.Code != http.StatusForbidden {
		t.Fatalf("symlink escape status = %d, want 403 (body=%s)", ws.Code, ws.Body.String())
	}

	// Symlink ui/ directory pointing outside installDir must be forbidden
	wsDir := httptest.NewRecorder()
	r.ServeHTTP(wsDir, httptest.NewRequest(http.MethodGet, "/api/plugins/"+symID+"/ui/passwd", nil))
	if wsDir.Code != http.StatusForbidden {
		t.Fatalf("symlink ui dir escape status = %d, want 403 (body=%s)", wsDir.Code, wsDir.Body.String())
	}

	// Unknown plugin returns 404
	wn := httptest.NewRecorder()
	r.ServeHTTP(wn, httptest.NewRequest(http.MethodGet, "/api/plugins/acme.missing/ui/index.html", nil))
	if wn.Code != http.StatusNotFound {
		t.Fatalf("missing plugin status = %d, want 404", wn.Code)
	}
}
