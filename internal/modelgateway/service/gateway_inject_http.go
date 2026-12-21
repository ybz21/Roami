package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
)

const injectScriptsPrefix = "/v1/model-gateway/inject-scripts/"

type gatewayInjectAPIView struct {
	agentproviders.GatewayInjectView
	GatewayReady              bool   `json:"gatewayReady"`
	GatewayConnected          bool   `json:"gatewayConnected"`
	GatewayProviderConfigured bool   `json:"gatewayProviderConfigured"`
	GatewayBaseURL            string `json:"gatewayBaseUrl"`
	GatewayModelsURL          string `json:"gatewayModelsUrl"`
	DefaultModel              string `json:"defaultModel"`
	ProviderID                string `json:"providerId"`
	KeyDisabled               bool   `json:"keyDisabled"`
}

func (s *CatalogStore) resolveInjectContext(ctx context.Context, kind string) (agentproviders.GatewayInjectEnv, bool, bool, bool) {
	s.mu.Lock()
	baseOrigin := strings.TrimRight(s.baseURL, "/")
	key := s.credential(kind)
	keyDisabled := s.value.AgentKeys[kind].Disabled
	s.mu.Unlock()

	protocol := nativeProtocol(kind)
	baseURL := baseOrigin
	if baseOrigin != "" && protocol != "anthropic-messages" {
		baseURL = baseOrigin + "/v1"
	}
	modelsURL := ""
	if baseOrigin != "" {
		modelsURL = baseOrigin + "/v1/models"
	}

	authMode := "api-key"
	if kind == "claude" {
		authMode = "bearer"
	}
	env := agentproviders.GatewayInjectEnv{
		Origin:       baseOrigin,
		BaseURL:      baseURL,
		ModelsURL:    modelsURL,
		APIKey:       key,
		ProviderID:   "roami_gateway",
		DefaultModel: modelcatalog.DefaultModelID,
		Protocol:     protocol,
		AuthMode:     authMode,
	}
	if kind == "opencode" {
		env.OpenCodeMajor = 2
	}

	connected := false
	hasProvider := false
	if s.agents != nil {
		if view, err := s.agents.View(ctx, kind); err == nil {
			if view.OpenCodeMajor > 0 {
				env.OpenCodeMajor = view.OpenCodeMajor
			}
			connected = baseOrigin != "" && gatewayEndpoint(baseOrigin, view.Current.BaseURL)
			var matched *agentproviders.ProfileSummary
			for i := range view.Profiles {
				p := &view.Profiles[i]
				if p.Name == "Roami Gateway" && (baseOrigin == "" || gatewayEndpoint(baseOrigin, p.BaseURL)) {
					if p.ID == view.ActiveID || matched == nil {
						matched = p
					}
				}
			}
			if matched != nil {
				env.ProviderID = "roami_" + matched.ID
				if matched.Model != "" {
					env.DefaultModel = matched.Model
				}
				if matched.Protocol != "" {
					env.Protocol = matched.Protocol
					if baseOrigin != "" {
						if matched.Protocol == "anthropic-messages" {
							env.BaseURL = baseOrigin
						} else {
							env.BaseURL = baseOrigin + "/v1"
						}
					}
				}
				if matched.AuthMode != "" {
					env.AuthMode = matched.AuthMode
				}
				env.ReasoningEffort = matched.ReasoningEffort
			}
			if connected && view.Current.Provider != "" {
				env.ProviderID = view.Current.Provider
				if view.Current.Model != "" {
					env.DefaultModel = view.Current.Model
				}
			}
		}
		hasProvider = connected || (baseOrigin != "" && s.agents.HasGatewayProvider(ctx, kind, baseOrigin))
	}
	return env, connected, hasProvider, keyDisabled
}

func (s *CatalogStore) buildInjectAPIView(ctx context.Context, kind string) (gatewayInjectAPIView, error) {
	view, err := s.agents.GatewayInject(ctx, kind)
	if err != nil {
		return gatewayInjectAPIView{}, err
	}
	env, connected, hasProvider, keyDisabled := s.resolveInjectContext(ctx, kind)
	return gatewayInjectAPIView{
		GatewayInjectView:         view,
		GatewayReady:              env.Origin != "",
		GatewayConnected:          connected,
		GatewayProviderConfigured: hasProvider,
		GatewayBaseURL:            env.BaseURL,
		GatewayModelsURL:          env.ModelsURL,
		DefaultModel:              env.DefaultModel,
		ProviderID:                env.ProviderID,
		KeyDisabled:               keyDisabled,
	}, nil
}

func (s *CatalogStore) startInjectSyncWorker() {
	s.mu.Lock()
	if s.injectSyncCh != nil {
		s.mu.Unlock()
		return
	}
	ch := make(chan struct{}, 1)
	workerCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.injectSyncCh = ch
	s.injectSyncCancel = cancel
	s.injectSyncDone = done
	s.publicReady = true
	s.mu.Unlock()

	go func() {
		defer close(done)
		for {
			select {
			case <-workerCtx.Done():
				return
			case <-ch:
				ctx, runCancel := context.WithTimeout(workerCtx, 25*time.Second)
				s.runAutoInjectSync(ctx)
				runCancel()
			}
		}
	}()
}

func (s *CatalogStore) stopInjectSyncWorker() {
	s.mu.Lock()
	cancel := s.injectSyncCancel
	done := s.injectSyncDone
	s.publicReady = false
	s.injectSyncCancel = nil
	s.injectSyncDone = nil
	s.injectSyncCh = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *CatalogStore) scheduleInjectSync() {
	if !s.publicReady || s.injectSyncCh == nil || s.applying {
		return
	}
	select {
	case s.injectSyncCh <- struct{}{}:
	default:
	}
}

func (s *CatalogStore) runAutoInjectSync(ctx context.Context) {
	if s.agents == nil {
		return
	}
	for _, kind := range agentproviders.GatewayInjectKinds() {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		busy := s.applying || s.value.AgentKeys[kind].Pending || s.value.AgentKeys[kind].Disabled || !s.publicReady
		s.mu.Unlock()
		if busy {
			continue
		}
		view, err := s.agents.GatewayInject(ctx, kind)
		if err != nil || !view.Enabled || !view.AutoSync {
			continue
		}
		env, connected, hasProvider, keyDisabled := s.resolveInjectContext(ctx, kind)
		if env.Origin == "" || keyDisabled {
			continue
		}
		// Never hijack an agent on Official mode unless the user explicitly installed a custom script.
		// When a gateway provider is configured while defaultModel is elsewhere, refresh only its models.
		if !connected && !hasProvider && view.IsDefault {
			continue
		}
		if !connected && hasProvider && view.IsDefault {
			env.SyncMode = "models_only"
		}
		res, runErr := s.agents.RunGatewayInject(ctx, kind, env, agentproviders.GatewayInjectRunRequest{
			DryRun:  false,
			Trigger: "gateway_refresh",
		})
		if runErr != nil {
			log.Printf("model gateway: auto inject script (%s) error: %v", kind, runErr)
		} else if res.ErrorCode != "" {
			log.Printf("model gateway: auto inject script (%s) failed (%s): %s", kind, res.ErrorCode, res.ErrorDetail)
		}
	}
}

func (h *Handler) injectScriptsManagement(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, injectScriptsPrefix) {
		return false
	}
	if h.Catalog == nil || h.Catalog.agents == nil {
		httpapi.Reject(w, 503, "MODEL_GATEWAY_UNAVAILABLE")
		return true
	}
	rest := strings.TrimPrefix(r.URL.Path, injectScriptsPrefix)
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 1 || len(parts) > 2 || parts[0] == "" {
		httpapi.Reject(w, 404, "MODEL_GATEWAY_ROUTE_NOT_FOUND")
		return true
	}
	kind := parts[0]
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	if !agentproviders.HasNativeSettings(kind) {
		httpapi.Reject(w, 400, "INVALID_AGENT_KIND")
		return true
	}

	switch {
	case action == "" && r.Method == http.MethodGet:
		view, err := h.Catalog.buildInjectAPIView(r.Context(), kind)
		if err != nil {
			rejectInjectError(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, view)
		return true

	case action == "" && r.Method == http.MethodPut:
		var update agentproviders.GatewayInjectUpdate
		if !readInjectJSON(w, r, &update) {
			return true
		}
		if _, err := h.Catalog.agents.SaveGatewayInject(r.Context(), kind, update); err != nil {
			rejectInjectError(w, err)
			return true
		}
		view, err := h.Catalog.buildInjectAPIView(r.Context(), kind)
		if err != nil {
			rejectInjectError(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, view)
		return true

	case (action == "preview" || action == "run") && r.Method == http.MethodPost:
		var payload struct {
			Script string `json:"script"`
		}
		if r.Body != nil {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 512<<10))
			if err != nil {
				httpapi.Reject(w, 400, "BAD_REQUEST")
				return true
			}
			if len(strings.TrimSpace(string(raw))) > 0 {
				if err := json.Unmarshal(raw, &payload); err != nil {
					httpapi.Reject(w, 400, "BAD_REQUEST")
					return true
				}
			}
		}
		env, _, _, keyDisabled := h.Catalog.resolveInjectContext(r.Context(), kind)
		if env.Origin == "" {
			httpapi.Reject(w, 503, "MODEL_GATEWAY_UNAVAILABLE")
			return true
		}
		if keyDisabled {
			httpapi.Reject(w, 403, "MODEL_GATEWAY_KEY_DISABLED")
			return true
		}
		dryRun := action == "preview"
		trigger := "manual"
		if dryRun {
			trigger = "preview"
		}
		res, err := h.Catalog.agents.RunGatewayInject(r.Context(), kind, env, agentproviders.GatewayInjectRunRequest{
			ScriptOverride: payload.Script,
			DryRun:         dryRun,
			Trigger:        trigger,
		})
		if err != nil {
			rejectInjectError(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, res)
		return true

	case action == "pre-launch" && r.Method == http.MethodPost:
		view, err := h.Catalog.agents.GatewayInject(r.Context(), kind)
		if err != nil {
			rejectInjectError(w, err)
			return true
		}
		if !view.Enabled || !view.AutoOnLaunch {
			httpapi.WriteJSON(w, 200, map[string]any{"ran": false, "skippedReason": "disabled"})
			return true
		}
		env, connected, hasProvider, keyDisabled := h.Catalog.resolveInjectContext(r.Context(), kind)
		if env.Origin == "" || keyDisabled {
			httpapi.WriteJSON(w, 200, map[string]any{"ran": false, "skippedReason": "gateway_unavailable"})
			return true
		}
		if !connected && !hasProvider && view.IsDefault {
			httpapi.WriteJSON(w, 200, map[string]any{"ran": false, "skippedReason": "not_connected"})
			return true
		}
		if !connected && hasProvider && view.IsDefault {
			env.SyncMode = "models_only"
		}
		res, runErr := h.Catalog.agents.RunGatewayInject(r.Context(), kind, env, agentproviders.GatewayInjectRunRequest{
			DryRun:  false,
			Trigger: "pre_launch",
		})
		if runErr != nil {
			httpapi.WriteJSON(w, 200, map[string]any{"ran": true, "applied": false, "error": runErr.Error()})
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{
			"ran":         true,
			"applied":     res.Applied,
			"changed":     res.Changed,
			"errorCode":   res.ErrorCode,
			"errorDetail": res.ErrorDetail,
		})
		return true

	default:
		httpapi.Reject(w, 405, "METHOD_NOT_ALLOWED")
		return true
	}
}

func readInjectJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, (512<<10)+1))
	if err != nil {
		httpapi.Reject(w, 400, "BAD_REQUEST")
		return false
	}
	if len(raw) > 512<<10 {
		httpapi.Reject(w, 413, "AGENT_CONFIG_TOO_LARGE")
		return false
	}
	if err := json.Unmarshal(raw, out); err != nil {
		httpapi.Reject(w, 400, "BAD_REQUEST")
		return false
	}
	return true
}

func rejectInjectError(w http.ResponseWriter, err error) {
	var valErr *agentproviders.ConfigValidationError
	if errors.As(err, &valErr) {
		httpapi.WriteJSON(w, 409, map[string]any{"error": map[string]string{"code": "AGENT_CONFIG_INVALID", "message": valErr.Detail}})
		return
	}
	switch err.Error() {
	case "INVALID_AGENT_KIND":
		httpapi.Reject(w, 400, "INVALID_AGENT_KIND")
	case "AGENT_CONFIG_TOO_LARGE":
		httpapi.Reject(w, 413, "AGENT_CONFIG_TOO_LARGE")
	case "AGENT_CONFIG_PATH_INVALID":
		httpapi.Reject(w, 409, "AGENT_CONFIG_PATH_INVALID")
	default:
		httpapi.Reject(w, 500, "GATEWAY_INJECT_FAILED")
	}
}
