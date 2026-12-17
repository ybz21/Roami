package server

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
)

// sdkRouteGuard restricts requests authenticated with an SDK EmbedToken or WS ticket
// strictly to /api/sdk/* (admin config is separately guarded) and /api/term/native/*
// (ownership-checked before WebSocket upgrade), blocking all host admin endpoints.
func sdkRouteGuard(c *gin.Context) {
	if _, isSDK := auth.SDKClaimsFromContext(c.Request.Context()); !isSDK {
		c.Next()
		return
	}
	path := c.Request.URL.Path
	if strings.HasPrefix(path, "/api/sdk/") || strings.HasPrefix(path, "/api/term/native/") {
		c.Next()
		return
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error": gin.H{
			"code":    "FORBIDDEN_BY_POLICY",
			"message": "SDK tokens are restricted to /api/sdk/* and owned /api/term/native/* views",
		},
	})
}

func isSDKCORSPath(path string) bool {
	return strings.HasPrefix(path, "/api/sdk/") || strings.HasPrefix(path, "/api/term/native/")
}

// sdkCORSMiddleware allows configured remote origins to call Roami SDK APIs using Bearer EmbedTokens.
// Reads live SDK config on each request so changes saved via /api/sdk/config hot-reload immediately.
func sdkCORSMiddleware(getCfg func() config.SDK) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isSDKCORSPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		origin := strings.TrimRight(strings.TrimSpace(c.GetHeader("Origin")), "/")
		if origin == "" {
			c.Next()
			return
		}
		cfg := getCfg()
		allowed := make([]string, 0, len(cfg.AllowedOrigins))
		for _, o := range cfg.AllowedOrigins {
			o = strings.TrimRight(strings.TrimSpace(o), "/")
			if o != "" {
				allowed = append(allowed, o)
			}
		}
		if len(allowed) == 0 {
			c.Next()
			return
		}
		matched := false
		for _, entry := range allowed {
			if entry == "*" || strings.EqualFold(entry, origin) {
				matched = true
				break
			}
		}
		if !matched {
			if c.Request.Method == http.MethodOptions {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			c.Next()
			return
		}

		c.Header("Vary", "Origin")
		c.Header("Access-Control-Allow-Origin", origin)
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Roami-SDK-Key, X-Roami-Node")
		c.Header("Access-Control-Max-Age", "600")

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func sdkEmbedFrameCSP(ancestors []string) string {
	cleaned := make([]string, 0, len(ancestors))
	for _, a := range ancestors {
		a = strings.TrimSpace(a)
		if a != "" {
			cleaned = append(cleaned, a)
		}
	}
	if len(cleaned) == 0 {
		return "frame-ancestors 'self'"
	}
	return "frame-ancestors 'self' " + strings.Join(cleaned, " ")
}

// sdkEmbedPage serves a lightweight hosted iframe shell that communicates with @roami/agent-sdk/embed via postMessage.
func sdkEmbedPage(getCfg func() config.SDK) gin.HandlerFunc {
	const html = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Roami Agent Embed</title>
  <style>
    html, body, #root { height: 100%; margin: 0; overflow: hidden; background: #0d1117; color: #e6edf3; font: 14px/1.5 system-ui, sans-serif; }
    .embed-shell { height: 100%; display: flex; flex-direction: column; }
    .embed-bar { height: 40px; padding: 0 12px; border-bottom: 1px solid #21262d; display: flex; align-items: center; justify-content: space-between; font-size: 13px; }
    .embed-body { flex: 1; padding: 16px; overflow: auto; }
    .embed-meta { color: #8b949e; font-size: 12px; }
  </style>
</head>
<body>
  <div id="root" class="embed-shell">
    <div class="embed-bar">
      <strong id="agent-title">Roami Agent Embed</strong>
      <span id="status" class="embed-meta">waiting for host handshake...</span>
    </div>
    <div class="embed-body" id="body">
      <p class="embed-meta">Hosted iframe bridge ready. Send <code>roami:init</code> via postMessage to bind remote token, agent, workdir, skills, and MCPs.</p>
    </div>
  </div>
  <script>
    (function () {
      let hostOrigin = '*';
      function post(type, payload) {
        window.parent.postMessage({ source: 'roami-agent-embed', type: type, payload: payload }, hostOrigin);
      }
      window.addEventListener('message', function (ev) {
        const msg = ev.data;
        if (!msg || msg.source !== 'roami-agent-host') return;
        hostOrigin = ev.origin || '*';
        if (msg.type === 'roami:init' || msg.type === 'roami:update') {
          const p = msg.payload || {};
          document.getElementById('agent-title').textContent = 'Roami · ' + (p.defaultAgent || p.agent || 'claude');
          document.getElementById('status').textContent = (p.workspace && p.workspace.path) ? p.workspace.path : 'connected';
          post('roami:ready', { ok: true, agent: p.defaultAgent || p.agent || 'claude' });
        }
      });
      post('roami:loaded', { version: '1.0.0' });
    })();
  </script>
</body>
</html>`
	return func(c *gin.Context) {
		c.Header("Content-Security-Policy", sdkEmbedFrameCSP(getCfg().FrameAncestors))
		c.Header("Cache-Control", "no-store")
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(html))
	}
}
