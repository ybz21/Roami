package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/hostroute"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
	"github.com/ybz21/Roami/internal/modelgateway/monitor"
	"github.com/ybz21/Roami/internal/modelgateway/protocol"
)

const routePreflightPath = "/internal/route-preflight"

type preflightReceipt struct {
	Layer  string `json:"layer"`
	Status string `json:"status"`
	Code   string `json:"code,omitempty"`
	Model  string `json:"model,omitempty"`
	CallID string `json:"callId,omitempty"`
}

type preflightRequest struct {
	Role     string `json:"role"`
	Executor string `json:"executor"`
	Model    string `json:"model"`
	RouteID  string `json:"routeId"`
	FreeOnly bool   `json:"freeOnly"`
}

type preflightSink struct {
	probeSink
	capture *protocol.Capture
}

func (s *preflightSink) Write(data []byte) (int, error) {
	s.capture.Feed(data)
	return s.probeSink.Write(data)
}

func (h *Handler) routePreflight(w http.ResponseWriter, r *http.Request) {
	var input preflightRequest
	if r.Method != http.MethodPost || httpapi.DecodeJSON(w, r, &input) != nil ||
		(input.Role != "main" && input.Role != "worker") || len(input.Model) > 200 {
		httpapi.Reject(w, 400, "INVALID_MODEL_CONFIG")
		return
	}
	if h.state == nil {
		httpapi.Reject(w, 503, "MODEL_GATEWAY_UNAVAILABLE")
		return
	}
	receipts := h.checkRoute(r.Context(), input)
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"data": receipts})
}

func (h *Handler) checkRoute(ctx context.Context, input preflightRequest) []preflightReceipt {
	kind, wire, path := "roami_"+input.Role, "openai-completions", "/v1/chat/completions"
	body := map[string]any{"messages": []any{map[string]string{"role": "user", "content": "Reply OK."}}, "stream": false}
	var route hostroute.Route
	var catalog ModelCatalog
	var key string
	var direct bool
	var fingerprint [32]byte
	configure := func() error {
		var err error
		switch input.Executor {
		case "":
			route, err = hostroute.Read(h.state.paths, input.Role)
			if err != nil {
				return err
			}
			if input.Model != route.Model || input.RouteID != route.Identity() {
				return errors.New("MODEL_GATEWAY_ROUTE_CHANGED")
			}
			direct = h.Catalog == nil || route.Endpoint != h.Catalog.baseURL+"/v1"
		case "mcode":
			return errors.New("MODEL_ROUTE_PROVIDER_MANAGED")
		case "claude", "codex", "pi", "opencode":
			kind = input.Executor
			switch kind {
			case "claude":
				wire, path = "anthropic-messages", "/v1/messages"
			case "codex":
				wire, path = "openai-responses", "/v1/responses"
			default:
				wire, path = "openai-completions", "/v1/chat/completions"
			}
		default:
			return errors.New("INVALID_MODEL_CONFIG")
		}
		if !direct {
			if h.Catalog == nil {
				return errors.New("MODEL_NOT_CONFIGURED")
			}
			h.Catalog.mu.Lock()
			catalog = h.Catalog.snapshot()
			h.Catalog.mu.Unlock()
			resolved := catalog.catalogModelID(kind, input.Model)
			model := catalog.findGatewayModel(resolved)
			if resolved == gatewayDefaultModel && catalogProtocol(kind, wire) {
				model = h.Catalog.defaultModel(catalog)
			}
			if model == nil || model.HiddenAtGateway(modelcatalog.HiddenGatewayMembers(catalog.Models)) {
				return errors.New("MODEL_NOT_CONFIGURED")
			}
			if !model.IsEnabled() {
				return errors.New("MODEL_ROUTE_DISABLED")
			}
			account := catalog.AgentKeys[kind]
			if input.Executor == "" {
				account = catalog.AgentKeys["roami"]
			}
			if account.Disabled {
				return errors.New("MODEL_GATEWAY_KEY_DISABLED")
			}
			key = keyID(account.ID)
		}
		identity, _ := json.Marshal([]any{input, route, catalog.Revision, key})
		fingerprint = sha256.Sum256(identity)
		return nil
	}
	if err := configure(); err != nil {
		return []preflightReceipt{{Layer: "configuration", Status: "blocked", Code: err.Error()}}
	}

	result := []preflightReceipt{{Layer: "configuration", Status: "ok", Model: input.Model}}
	h.mu.Lock()
	hit := time.Since(h.routePreflightSuccess[fingerprint]) < 5*time.Minute
	h.mu.Unlock()
	cache := "miss"
	if hit {
		cache = "hit"
	}
	result = append(result, preflightReceipt{Layer: "cache", Status: cache})
	admission := preflightReceipt{Layer: "admission", Status: "blocked", Code: "MODEL_GATEWAY_PREFLIGHT_FAILED"}

	body["model"] = input.Model
	switch wire {
	case "anthropic-messages":
		body["max_tokens"] = 16
	case "openai-responses":
		delete(body, "messages")
		body["input"], body["max_output_tokens"], body["store"] = "Reply OK.", 16, false
	default:
		for name, value := range route.Parameters {
			body[name] = value
		}
	}
	if input.FreeOnly && !direct {
		body["roami_free_only"] = true
	}
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://gateway"+path, bytes.NewReader(raw))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Roami-Model-Role", input.Role)
	request.Header.Set("X-Roami-Model-Route", input.RouteID)
	sink := &preflightSink{probeSink: probeSink{header: http.Header{}}, capture: protocol.NewCapture(wire, false)}
	if !h.beginModelRequest(sink) {
		admission.Code = monitor.ErrorCode(sink.header.Get("X-Roami-Model-Error"))
		return append(result, admission)
	}
	defer h.finishModelRequest()
	probe := &qualityProbe{}
	if input.Executor == "" {
		h.forward(sink, request)
	} else {
		ctx = context.WithValue(ctx, qualityProbeContext{}, probe)
		ctx = context.WithValue(ctx, gatewayKeyContext{}, key)
		h.forwardCatalog(sink, request.WithContext(ctx), catalog, kind, wire)
	}
	admission.CallID = sink.header.Get("X-Roami-Model-Call")
	success := false
	if probe.Trace != nil && probe.Record != nil {
		success, admission.CallID = probe.Trace.succeeded, probe.Record.CallID
	} else {
		success = sink.capture.Finish(true) != nil
	}
	original := fingerprint
	if code := monitor.ErrorCode(sink.header.Get("X-Roami-Model-Error")); code != "" {
		admission.Code = code
	}
	if err := configure(); err != nil || fingerprint != original {
		admission.Code = "MODEL_GATEWAY_ROUTE_CHANGED"
	} else if sink.status >= 200 && sink.status < 300 && success && ctx.Err() == nil {
		admission.Status, admission.Code = "ok", ""
	}
	h.mu.Lock()
	if admission.Status == "ok" {
		if len(h.routePreflightSuccess) >= 256 {
			clear(h.routePreflightSuccess)
		}
		if h.routePreflightSuccess == nil {
			h.routePreflightSuccess = make(map[[32]byte]time.Time)
		}
		h.routePreflightSuccess[original] = time.Now()
	} else {
		delete(h.routePreflightSuccess, original)
	}
	h.mu.Unlock()
	return append(result, admission)
}
