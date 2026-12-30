package worldrelay

import (
	"bytes"
	"embed"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strings"
)

//go:embed web/*
var webAssetsFS embed.FS

const relayConfigPlaceholder = "__ROAMI_RELAY_CONFIG_JSON__"

type embeddedWeb struct {
	indexHTML []byte
	assets    fs.FS
}

type embeddedRelayConfig struct {
	PublicURL string `json:"publicUrl"`
}

func newEmbeddedWeb(publicURL string) *embeddedWeb {
	sub, _ := fs.Sub(webAssetsFS, "web")
	rawIndex, _ := fs.ReadFile(sub, "index.html")
	cfgJSON, _ := json.Marshal(embeddedRelayConfig{PublicURL: publicURL})
	// Escape "<" so embedded JSON can never close the enclosing <script> tag.
	safeJSON := bytes.ReplaceAll(cfgJSON, []byte("<"), []byte(`\u003c`))
	rendered := bytes.Replace(rawIndex, []byte(relayConfigPlaceholder), safeJSON, 1)
	return &embeddedWeb{
		indexHTML: rendered,
		assets:    sub,
	}
}

func (ew *embeddedWeb) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(ew.indexHTML)
	}
}

func (ew *embeddedWeb) handleAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimPrefix(path.Clean(r.URL.Path), "/assets/")
	if rel == "" || strings.HasPrefix(rel, "..") || strings.Contains(rel, "/") {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(ew.assets, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if ctype := assetContentType(filepath.Ext(rel)); ctype != "" {
		w.Header().Set("Content-Type", ctype)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func assetContentType(ext string) string {
	switch strings.ToLower(ext) {
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json; charset=utf-8"
	default:
		return mime.TypeByExtension(ext)
	}
}
