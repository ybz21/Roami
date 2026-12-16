package agentproxy

import (
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/modelgateway"
)

type capabilityTransport struct {
	standard, marketplace, models, recovery *agentruntime.LocalTransport
}

func (t capabilityTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasPrefix(r.URL.Path, "/v1/model-gateway/") {
		return t.models.RoundTrip(r)
	}
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/swarms/") &&
		strings.HasSuffix(r.URL.Path, "/recovery/run") && strings.Count(r.URL.Path, "/") == 5 {
		return t.recovery.RoundTrip(r)
	}
	// Bundle downloads and MCP initialization exceed the ordinary API header budget.
	if r.URL.Path == "/v1/model-settings/verify" || strings.HasPrefix(r.URL.Path, "/v1/capability-markets") ||
		(strings.HasPrefix(r.URL.Path, "/v1/capability-imports/mcp/") && strings.HasSuffix(r.URL.Path, "/connect")) {
		return t.marketplace.RoundTrip(r)
	}
	return t.standard.RoundTrip(r)
}

// Proxy is mounted only under the existing authenticated API group.
func Proxy(socket string) http.Handler {
	target := &url.URL{Scheme: "http", Host: "roami-agent"}
	marketplace := agentruntime.Transport(socket)
	marketplace.ResponseHeaderTimeout = 100 * time.Second
	models := agentruntime.Transport(modelgateway.Socket(socket))
	models.ResponseHeaderTimeout = 100 * time.Second
	// The recovery sequence waits for individually timed host and gateway operations.
	recovery := agentruntime.Transport(socket)
	recovery.ResponseHeaderTimeout = 0
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.URL.Path = "/v1" + strings.TrimPrefix(r.In.URL.Path, "/api/agent")
			r.Out.URL.RawPath = ""
			for _, name := range []string{"X-Roami-Owner", "X-Roami-Member-Credential", "Authorization", "Cookie", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				r.Out.Header.Del(name)
			}
			// Roami's current login is single-user; never accept identity from browser headers.
			r.Out.Header.Set("X-Roami-Owner", "local")
		},
		Transport: capabilityTransport{agentruntime.Transport(socket), marketplace, models, recovery}, FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "AGENT_RUNTIME_UNAVAILABLE"}})
		},
	}
	return proxy
}
