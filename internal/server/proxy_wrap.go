package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ybz21/Roami/internal/server/auth"
)

// ProxyTokenHeader is the shared secret header passed by a trusted reverse proxy
// (such as BSS webpanel) when forwarding already-authenticated requests over a
// private Unix domain socket or isolated pod network.
const ProxyTokenHeader = "X-Roami-Proxy-Token"

// NormalizeBasePath normalizes a URL path prefix such as "/roami" or "roami/".
// Empty or "/" returns "".
func NormalizeBasePath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "/" {
		return ""
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	s = strings.TrimRight(s, "/")
	if s == "" || s == "/" {
		return ""
	}
	return s
}

// InjectBasePathHTML injects <base href="<basePath>/"> and window.__ROAMI_BASE__
// into index.html when Roami is served behind a subpath prefix.
func InjectBasePathHTML(html []byte, basePath string) []byte {
	bp := NormalizeBasePath(basePath)
	if bp == "" {
		return html
	}
	quoted, _ := json.Marshal(bp)
	snippet := fmt.Sprintf(`<base href="%s/"><script>window.__ROAMI_BASE__=%s;</script>`, bp, string(quoted))
	text := string(html)
	lower := strings.ToLower(text)
	if idx := strings.Index(lower, "<head>"); idx >= 0 {
		pos := idx + len("<head>")
		return []byte(text[:pos] + snippet + text[pos:])
	}
	return []byte(snippet + text)
}

// WrapHandler wraps a Gin engine with optional base-path stripping and trusted
// reverse-proxy token authentication (marking valid requests with auth.WithInternal).
func WrapHandler(next http.Handler, basePath, trustProxyTokenFile string) (http.Handler, error) {
	bp := NormalizeBasePath(basePath)
	var proxyToken []byte
	if path := strings.TrimSpace(trustProxyTokenFile); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read trust proxy token file: %w", err)
		}
		tok := strings.TrimSpace(string(raw))
		if tok == "" {
			return nil, errors.New("trust proxy token file is empty")
		}
		proxyToken = []byte(tok)
	}
	if bp == "" && len(proxyToken) == 0 {
		return next, nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(proxyToken) > 0 {
			supplied := strings.TrimSpace(r.Header.Get(ProxyTokenHeader))
			if subtle.ConstantTimeCompare([]byte(supplied), proxyToken) != 1 {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"UNAUTHORIZED","message":"invalid proxy token"}}`))
				return
			}
			r = r.Clone(r.Context())
			r.Header.Del(ProxyTokenHeader)
			r = auth.WithInternal(r)
		}
		if bp != "" {
			p := r.URL.Path
			if p == bp {
				target := bp + "/"
				if r.URL.RawQuery != "" {
					target += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, target, http.StatusTemporaryRedirect)
				return
			}
			if strings.HasPrefix(p, bp+"/") {
				r = r.Clone(r.Context())
				r.URL.Path = strings.TrimPrefix(p, bp)
				if r.URL.RawPath != "" && strings.HasPrefix(r.URL.RawPath, bp+"/") {
					r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, bp)
				}
			}
		}
		next.ServeHTTP(w, r)
	}), nil
}
