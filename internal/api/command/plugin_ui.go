package command

import (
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

const pluginUICSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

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
	installedRoot := filepath.Clean(env.InstalledRoot()) + string(os.PathSeparator)
	installPath := filepath.Clean(p.InstallPath)
	if !strings.HasPrefix(installPath, installedRoot) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "INVALID_INSTALL_PATH"}})
		return
	}

	uiRoot := filepath.Join(installPath, "ui")
	evalRoot, err := filepath.EvalSymlinks(uiRoot)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}

	target := filepath.Join(uiRoot, filepath.FromSlash(rel))
	if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
		target = filepath.Join(target, "index.html")
	}
	evalTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	relCheck, err := filepath.Rel(evalRoot, evalTarget)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) || filepath.IsAbs(relCheck) {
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

func writePluginUIAsset(c *gin.Context, name string, data []byte) {
	c.Header("Content-Security-Policy", pluginUICSP)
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
