package command

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/pkg/plugin/manifest"
	"github.com/ybz21/Roami/pkg/plugin/rpc"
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
		"frame-ancestors http://127.0.0.1:8080",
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

	// Malicious Host header and wildcard Host must never inject CSP directives
	for _, badHost := range []string{"evil.com; script-src *", "*"} {
		reqBadHost := httptest.NewRequest(http.MethodGet, "http://example.com/api/plugins/"+id+"/ui/dist/app.js", nil)
		reqBadHost.Host = badHost
		w3 := httptest.NewRecorder()
		r.ServeHTTP(w3, reqBadHost)
		gotCSP := w3.Header().Get("Content-Security-Policy")
		if strings.Contains(gotCSP, "evil.com") || strings.Contains(gotCSP, "http://*") {
			t.Fatalf("bad host %q leaked into CSP: %q", badHost, gotCSP)
		}
	}

	// Cluster Hub ProxyNode forwards X-Forwarded-Host and X-Forwarded-Proto over plaintext yamux
	reqProxy := httptest.NewRequest(http.MethodGet, "http://node/api/plugins/"+id+"/ui/dist/app.js", nil)
	reqProxy.Host = "node"
	reqProxy.Header.Set("X-Forwarded-Host", "hub.example.com:8443")
	reqProxy.Header.Set("X-Forwarded-Proto", "HTTPS")
	wProxy := httptest.NewRecorder()
	r.ServeHTTP(wProxy, reqProxy)
	if !strings.Contains(wProxy.Header().Get("Content-Security-Policy"), "script-src https://hub.example.com:8443;") {
		t.Fatalf("proxied CSP = %q", wProxy.Header().Get("Content-Security-Policy"))
	}
}

func TestHelloUIExamplePluginRPCAndManifest(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	exampleDir := filepath.Join(repoRoot, "plugins", "examples", "hello-ui")
	rawManifest, err := os.ReadFile(filepath.Join(exampleDir, "roam-plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest.Manifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("hello-ui manifest invalid: %v", err)
	}

	cmd := exec.Command("python3", filepath.Join(exampleDir, "main.py"))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	conn := rpc.NewConn(stdout, stdin, nil)
	defer conn.Close()

	rawInit, err := conn.Call("initialize", map[string]any{"workspace": repoRoot}, 5*time.Second)
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	var initRes struct {
		Commands []string `json:"commands"`
	}
	if err := json.Unmarshal(rawInit, &initRes); err != nil {
		t.Fatalf("unmarshal initialize: %v", err)
	}
	if len(initRes.Commands) != 1 || initRes.Commands[0] != "ping" {
		t.Fatalf("initialize commands = %v, want [ping]", initRes.Commands)
	}

	rawPing, err := conn.Call("plugin/invokeCommand", map[string]any{"command": "ping", "args": map[string]string{}}, 5*time.Second)
	if err != nil {
		t.Fatalf("plugin/invokeCommand ping failed: %v", err)
	}
	var pingRes struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
		TS      int64  `json:"ts"`
	}
	if err := json.Unmarshal(rawPing, &pingRes); err != nil {
		t.Fatalf("unmarshal ping: %v", err)
	}
	if !pingRes.OK || pingRes.Message != "pong" || pingRes.TS == 0 {
		t.Fatalf("unexpected ping result: %+v", pingRes)
	}

	if _, err := conn.Call("plugin/deactivate", map[string]any{}, 5*time.Second); err != nil {
		t.Fatalf("plugin/deactivate failed: %v", err)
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
