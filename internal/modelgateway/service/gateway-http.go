package service

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
)

type claudeFreeOnlyContext struct{}

func (h *Handler) publicModels(w http.ResponseWriter, r *http.Request) {
	h.servePublicModels(w, r, false)
}

// The TCP listener serves inference and model discovery; management uses the Unix socket.
func (h *Handler) servePublicModels(w http.ResponseWriter, r *http.Request, externalOnly bool) {
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		httpapi.Reject(w, 503, "MODEL_GATEWAY_UNAVAILABLE")
		return
	}
	h.wait.Add(1)
	h.mu.Unlock()
	defer h.wait.Done()
	s := h.Catalog
	s.mu.Lock()
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if key == "" {
		key = r.Header.Get("X-Api-Key")
	}
	kind, keyID := s.authenticate(key)
	if externalOnly && (!s.value.LANEnabled || kind != "external") {
		kind = ""
	}
	if kind == "" {
		s.mu.Unlock()
		httpapi.Reject(w, 401, "MODEL_GATEWAY_UNAUTHORIZED")
		return
	}
	snapshot := s.snapshot()
	s.mu.Unlock()
	if path, scoped := strings.CutPrefix(r.URL.Path, httpapi.ClaudeFreeOnlyPath+"/"); scoped {
		if kind != "claude" {
			httpapi.Reject(w, 404, "MODEL_GATEWAY_ROUTE_NOT_FOUND")
			return
		}
		r = r.Clone(context.WithValue(r.Context(), claudeFreeOnlyContext{}, true))
		r.URL.Path, r.URL.RawPath = "/"+path, ""
	}
	if r.Method == "GET" && r.URL.Path == "/v1/models" {
		if kind != "external" && kind != "claude" {
			if kind == "codex" && r.URL.Query().Get("client_version") != "" {
				s.writeGatewayDiscovery(w, snapshot, kind, true, "")
			} else {
				s.writeNativeModelList(w, snapshot, kind)
			}
			return
		}
		s.writeGatewayDiscovery(w, snapshot, kind, false, "")
		return
	}
	if id, found := strings.CutPrefix(r.URL.Path, "/v1/model/"); found && id != "" && kind != "claude" && r.Method == "GET" {
		s.writeGatewayDiscovery(w, snapshot, kind, false, id)
		return
	}
	protocol := ""
	switch r.URL.Path {
	case "/v1/responses", "/v1/responses/compact":
		protocol = "openai-responses"
	case "/v1/messages":
		protocol = "anthropic-messages"
	case "/v1/chat/completions":
		protocol = "openai-completions"
	}
	if protocol == "" || r.Method != "POST" {
		httpapi.Reject(w, 404, "MODEL_GATEWAY_ROUTE_NOT_FOUND")
		return
	}
	if !slices.Contains(gatewayClientProtocols(kind), protocol) {
		httpapi.Reject(w, 400, "INVALID_MODEL_PROTOCOL")
		return
	}
	if !h.beginModelRequest(w) {
		return
	}
	defer h.finishModelRequest()
	r = r.WithContext(context.WithValue(r.Context(), gatewayKeyContext{}, keyID))
	h.forwardCatalog(w, r, snapshot, kind, protocol)
}
