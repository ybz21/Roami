package service

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/ybz21/Roami/internal/agent/providers"
	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
)

func (h *Handler) catalogManagement(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/v1/model-gateway/catalog") {
		return false
	}
	if h.Catalog == nil {
		httpapi.Reject(w, 503, "MODEL_GATEWAY_UNAVAILABLE")
		return true
	}
	if r.URL.Path == "/v1/model-gateway/catalog/local-sources" {
		h.localSourcesManagement(w, r)
		return true
	}
	if r.URL.Path == "/v1/model-gateway/catalog/roles" && r.Method == "POST" {
		h.applyRoamiModels(w, r)
		return true
	}
	if r.URL.Path == "/v1/model-gateway/catalog/discover" && r.Method == "POST" {
		h.discoverModels(w, r)
		return true
	}
	if r.URL.Path == "/v1/model-gateway/catalog/source-models" && r.Method == "POST" {
		h.sourceModels(w, r)
		return true
	}
	if r.URL.Path == "/v1/model-gateway/catalog/routing" {
		h.routingView(w, r)
		return true
	}
	s := h.Catalog
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	switch {
	case r.URL.Path == "/v1/model-gateway/catalog" && r.Method == "GET":
		httpapi.WriteJSON(w, 200, map[string]any{"data": s.view(r.Context())})
		return true
	case r.URL.Path == "/v1/model-gateway/catalog" && r.Method == "PUT":
		var value ModelCatalog
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF {
			httpapi.Reject(w, 400, "INVALID_MODEL_CATALOG")
			return true
		}
		if value.Revision == s.value.Revision && !s.applying && !modelcatalog.NewSourcesHaveKeys(value.Sources, s.value.Sources) {
			httpapi.Reject(w, 400, "MODEL_SOURCE_KEY_REQUIRED")
			return true
		}
		err = s.update(r.Context(), value)
		if err == nil {
			httpapi.WriteJSON(w, 200, map[string]any{"data": s.view(r.Context())})
			return true
		}
	case r.URL.Path == "/v1/model-gateway/catalog/apply" && r.Method == "POST":
		var input struct {
			Kind            string `json:"kind"`
			SourceID        string `json:"sourceId"`
			UpstreamModel   string `json:"upstreamModel"`
			Model           string `json:"model"`
			Revision        string `json:"revision"`
			CatalogRevision string `json:"catalogRevision"`
		}
		if httpapi.DecodeJSON(w, r, &input) != nil {
			httpapi.Reject(w, 400, "INVALID_MODEL_CATALOG")
			return true
		}
		if s.applying || input.CatalogRevision != s.value.Revision {
			err = errors.New("MODEL_CATALOG_CHANGED")
			break
		}
		requested := s.value.catalogModelID(input.Kind, input.Model)
		model := s.value.findGatewayModel(requested)
		if requested == gatewayDefaultModel && catalogProtocol(input.Kind, "openai-completions") && input.SourceID == "" && input.UpstreamModel == "" {
			model = s.defaultModel(s.value)
		}
		created := false
		if input.UpstreamModel != "" {
			upstream := strings.TrimSpace(input.UpstreamModel)
			var source *ModelSource
			for _, row := range s.value.Sources {
				if row.ID == input.SourceID {
					copy := row
					source = &copy
				}
			}
			if input.Model != "" || source == nil || upstream == "" || upstream == source.APIKey || len(upstream) > 200 || strings.ContainsAny(upstream, "\r\n\x00") || !catalogProtocol(input.Kind, source.Protocol) {
				err = catalogError()
				break
			}
			for _, row := range s.value.Models {
				if !row.Aggregate && row.Protocol == source.Protocol && row.Candidates[0].SourceID == source.ID && row.Candidates[0].Model == upstream {
					copy := row
					model = &copy
					break
				}
			}
			if model == nil {
				if len(s.value.Models) >= 1000 {
					err = catalogError()
					break
				}
				id, e := randomCatalogID()
				if e != nil {
					err = e
					break
				}
				model = &CatalogModel{ID: id, Name: upstream, Protocol: source.Protocol, Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: source.ID, Model: upstream}}}
				created = true
			}
		}
		if model == nil || !model.IsEnabled() || model.HiddenAtGateway(modelcatalog.HiddenGatewayMembers(s.value.Models)) || input.SourceID != "" && !(model.Aggregate && input.SourceID == groupSource || !model.Aggregate && model.Candidates[0].SourceID == input.SourceID) {
			err = catalogError()
			break
		}
		if !catalogProtocol(input.Kind, model.Protocol) {
			err = errors.New("INVALID_MODEL_PROTOCOL")
			break
		}
		if s.value.AgentKeys[input.Kind].Disabled {
			err = errors.New("MODEL_GATEWAY_KEY_DISABLED")
			break
		}
		claudeWindow := 0
		if input.Kind == "claude" && requested != gatewayDefaultModel && !model.Aggregate && len(model.Candidates) == 1 {
			candidate, revision := model.Candidates[0], s.value.Revision
			for _, source := range s.value.Sources {
				if source.ID != candidate.SourceID {
					continue
				}
				s.mu.Unlock()
				claudeWindow = h.claudeRouteWindow(r.Context(), source, revision, candidate.Model)
				s.mu.Lock()
				break
			}
			if s.applying || revision != s.value.Revision {
				err = errors.New("MODEL_CATALOG_CHANGED")
				break
			}
		}
		view, e := s.agents.View(r.Context(), input.Kind)
		if e != nil {
			err = e
			break
		}
		if view.Revision != input.Revision {
			err = errors.New("AGENT_CONFIG_CHANGED")
			break
		}
		if created {
			next := s.snapshot()
			next.Models = append(next.Models, *model)
			if err = s.persist(next); err != nil {
				break
			}
		}
		key := s.credential(input.Kind)
		base := s.baseURL + "/v1"
		protocol := nativeProtocol(input.Kind)
		if protocol == "anthropic-messages" {
			base = s.baseURL
		}
		profileID := ""
		for _, p := range view.Profiles {
			if p.Name == "Roami Gateway" && (p.BaseURL == s.baseURL || strings.HasPrefix(p.BaseURL, s.baseURL+"/")) {
				profileID = p.ID
			}
		}
		authMode := "api_key"
		if input.Kind == "claude" {
			authMode = "bearer"
		}
		names := s.value.gatewayNames()
		published := names.published[model.ID]
		label := names.modelLabels(s.value, modelcatalog.HiddenGatewayMembers(s.value.Models))[model.ID]
		selectedModel := published.ID
		if input.Kind == "claude" {
			selectedModel = claudeModelPrefix + selectedModel
		}
		if requested == gatewayDefaultModel {
			selectedModel = gatewayDefaultModel
		}
		var options []agentproviders.ModelOption
		var claudeAutoCompactWindow *int
		if input.Kind == "claude" {
			claudeAutoCompactWindow = &claudeWindow
		}
		if input.Kind == "pi" || input.Kind == "opencode" || input.Kind == "mcode" {
			options = s.modelOptions(s.value)
		}
		profile, e := s.agents.Save(r.Context(), input.Kind, profileID, agentproviders.ProfileInput{
			Name: "Roami Gateway", BaseURL: base, Model: selectedModel, ModelName: label, Protocol: protocol,
			AuthMode: authMode, APIKey: &key, Models: options, ClaudeAutoCompactWindow: claudeAutoCompactWindow,
		})
		if e != nil {
			err = e
			break
		}
		// Non-Claude adapters accept API-key credentials, with bearer transport handled by the CLI.
		_, err = s.agents.Apply(r.Context(), input.Kind, profile.ID, input.Revision)
		if err == nil {
			httpapi.WriteJSON(w, 200, map[string]any{"data": s.view(r.Context())})
			return true
		}
	default:
		httpapi.Reject(w, 404, "MODEL_GATEWAY_ROUTE_NOT_FOUND")
		return true
	}
	status := 400
	if err != nil && slices.Contains([]string{"MODEL_CATALOG_CHANGED", "MODEL_CATALOG_IN_USE", "AGENT_CONFIG_CHANGED", "AGENT_CONFIG_INLINE_OVERRIDE", "AGENT_CONFIG_RECOVERY_REQUIRED", "OPENCODE_CONFIG_VERSION_UNKNOWN"}, err.Error()) {
		status = 409
	}
	if err == nil {
		err = catalogError()
	}
	httpapi.Reject(w, status, err.Error())
	return true
}
