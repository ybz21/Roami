package command

import (
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/internal/runtime"
)

// PluginUI serves read-only static UI assets for a plugin at GET /api/plugins/:id/ui/*filepath.
// Builtin plugins serve from registered embed.FS; external plugins serve from
// <installedRoot>/<id>/<version>/ui with strict path-traversal and symlink containment checks.
func (a *Handler) PluginUI(c *gin.Context) {
	id := c.Param("id")
	if !validPluginUIID(id) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PLUGIN_ID"}})
		return
	}
	rel, ok := cleanPluginUIPath(c.Param("filepath"), c.Request.URL.RawPath)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PATH"}})
		return
	}

	if fsys, exists := plugin.BuiltinUIFS(id); exists {
		servePluginUIFS(c, fsys, rel)
		return
	}

	env := plugin.NewEnv(runtime.New())
	store, err := plugin.Open(env)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "STORE_OPEN_FAILED", "message": err.Error()}})
		return
	}
	defer store.Close()

	p, err := store.Get(id)
	if err != nil || p.InstallPath == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	installedRoot := filepath.Clean(env.InstalledRoot())
	installPath := filepath.Clean(p.InstallPath)
	if !isWithinDir(installedRoot, installPath) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "INVALID_INSTALL_PATH"}})
		return
	}
	evalInstalledRoot, err := filepath.EvalSymlinks(installedRoot)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	evalInstallPath, err := filepath.EvalSymlinks(installPath)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	if !isWithinDir(evalInstalledRoot, evalInstallPath) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "PATH_TRAVERSAL"}})
		return
	}

	uiRoot := filepath.Join(evalInstallPath, "ui")
	evalRoot, err := filepath.EvalSymlinks(uiRoot)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	// Reject if ui/ itself is a symlink escaping the plugin's install directory.
	if !isWithinDir(evalInstallPath, evalRoot) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "PATH_TRAVERSAL"}})
		return
	}

	target := filepath.Join(evalRoot, filepath.FromSlash(rel))
	if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
		target = filepath.Join(target, "index.html")
	}
	evalTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	if !isWithinDir(evalRoot, evalTarget) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "PATH_TRAVERSAL"}})
		return
	}
	info, err := os.Stat(evalTarget)
	if err != nil || !info.Mode().IsRegular() {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	data, err := os.ReadFile(evalTarget)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "READ_FAILED"}})
		return
	}
	writePluginUIAsset(c, evalTarget, data)
}

func isWithinDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func servePluginUIFS(c *gin.Context, fsys fs.FS, rel string) {
	if info, err := fs.Stat(fsys, "ui"); err == nil && info.IsDir() {
		if sub, subErr := fs.Sub(fsys, "ui"); subErr == nil {
			fsys = sub
		}
	}
	target := rel
	if info, err := fs.Stat(fsys, target); err == nil && info.IsDir() {
		target = path.Join(target, "index.html")
	}
	f, err := fsys.Open(target)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "READ_FAILED"}})
		return
	}
	writePluginUIAsset(c, target, data)
}

// buildPluginUICSP builds a strict CSP that works inside a sandboxed iframe without
// allow-same-origin: because the iframe document has an opaque origin, CSP3 'self' does not
// match subresources, so we allow the explicit serving origin for static assets while keeping
// script-src free of 'unsafe-inline' and locking connect-src/object-src/base-uri/form-action to 'none'.
// style-src retains 'unsafe-inline' for runtime CSS-in-JS and Bridge CSS-variable injection on :root.
func buildPluginUICSP(r *http.Request) string {
	origin := pluginUIRequestOrigin(r)
	return fmt.Sprintf(
		"default-src %s; script-src %s; style-src %s 'unsafe-inline'; img-src %s data: blob:; font-src %s data:; connect-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors %s",
		origin, origin, origin, origin, origin, origin,
	)
}

func pluginUIRequestOrigin(r *http.Request) string {
	if r == nil {
		return "'self'"
	}
	host := ""
	if fwdHost := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); fwdHost != "" && validCSPHost(fwdHost) {
		host = fwdHost
	} else if reqHost := strings.TrimSpace(r.Host); reqHost != "" && validCSPHost(reqHost) {
		host = reqHost
	}
	if host == "" {
		return "'self'"
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if fwd := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); fwd == "https" || fwd == "http" {
		scheme = fwd
	}
	return scheme + "://" + host
}

func validCSPHost(host string) bool {
	if strings.ContainsAny(host, " \t\r\n;,'\"\\/@*") {
		return false
	}
	u, err := url.Parse("http://" + host)
	return err == nil && u.Host == host && u.Hostname() != ""
}

func writePluginUIAsset(c *gin.Context, name string, data []byte) {
	c.Header("Content-Security-Policy", buildPluginUICSP(c.Request))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, detectPluginUIMIME(name, data), data)
}

func detectPluginUIMIME(name string, data []byte) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	}
	if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
		return ct
	}
	return http.DetectContentType(data)
}

func validPluginUIID(id string) bool {
	if id == "" || !strings.Contains(id, ".") {
		return false
	}
	if strings.ContainsAny(id, "/\\:\x00") || strings.Contains(id, "..") {
		return false
	}
	return true
}

func cleanPluginUIPath(paramPath, rawURLPath string) (string, bool) {
	// Reject raw encoded traversal attempts even if Gin normalized the param.
	if rawURLPath != "" {
		lowerRaw := strings.ToLower(rawURLPath)
		if strings.Contains(lowerRaw, "%2e%2e") || strings.Contains(lowerRaw, "%5c") || strings.Contains(lowerRaw, "%00") {
			return "", false
		}
	}
	unescaped, err := url.PathUnescape(paramPath)
	if err != nil {
		return "", false
	}
	for _, candidate := range []string{paramPath, unescaped} {
		if strings.ContainsAny(candidate, "\\\x00") {
			return "", false
		}
		for _, seg := range strings.Split(candidate, "/") {
			if seg == ".." {
				return "", false
			}
		}
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+unescaped), "/")
	if cleaned == "" || cleaned == "." {
		cleaned = "index.html"
	}
	if !fs.ValidPath(cleaned) {
		return "", false
	}
	native := filepath.Clean(filepath.FromSlash(cleaned))
	if native == ".." || strings.HasPrefix(native, ".."+string(os.PathSeparator)) || filepath.IsAbs(native) {
		return "", false
	}
	return cleaned, true
}
