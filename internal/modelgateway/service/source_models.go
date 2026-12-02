package service

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/providers"
	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
	"github.com/ybz21/Roami/internal/modelplugins"
)

const (
	openRouterFreeConnector = modelcatalog.OpenRouterFreeConnector
	openRouterBaseURL       = modelcatalog.OpenRouterBaseURL
)

func openRouterFreeModel(row agentproviders.SourceModelDetail) bool {
	return (strings.HasSuffix(row.ID, ":free") || row.ID == "openrouter/free") &&
		row.InputPrice != nil && *row.InputPrice == 0 && row.OutputPrice != nil && *row.OutputPrice == 0
}

func catalogProtocol(kind, protocol string) bool {
	runner := agent.Get(kind)
	return runner != nil && agent.Describe(runner).Models && slices.Contains([]string{"anthropic-messages", "openai-responses", "openai-completions"}, protocol)
}

func (h *Handler) sourceModels(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Kind     string `json:"kind"`
		SourceID string `json:"sourceId"`
		Revision string `json:"revision"`
	}
	if httpapi.DecodeJSON(w, r, &input) != nil {
		httpapi.Reject(w, 400, "INVALID_MODEL_CATALOG")
		return
	}
	s := h.Catalog
	s.mu.Lock()
	if input.Revision != s.value.Revision {
		s.mu.Unlock()
		httpapi.Reject(w, 409, "MODEL_CATALOG_CHANGED")
		return
	}
	var source *ModelSource
	for _, row := range s.value.Sources {
		if row.ID == input.SourceID {
			copy := row
			source = &copy
		}
	}
	s.mu.Unlock()
	if source == nil || !catalogProtocol(input.Kind, source.Protocol) {
		httpapi.Reject(w, 400, "INVALID_MODEL_PROTOCOL")
		return
	}
	h.readSourceModels(w, r, *source, input.Revision)
}

func (h *Handler) discoverModels(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Source   ModelSource `json:"source"`
		Revision string      `json:"revision"`
	}
	if httpapi.DecodeJSON(w, r, &input) != nil {
		httpapi.Reject(w, 400, "INVALID_MODEL_CATALOG")
		return
	}
	s := h.Catalog
	s.mu.Lock()
	if input.Revision != s.value.Revision {
		s.mu.Unlock()
		httpapi.Reject(w, 409, "MODEL_CATALOG_CHANGED")
		return
	}
	var previous ModelSource
	for _, row := range s.value.Sources {
		if row.ID == input.Source.ID {
			previous = row
			break
		}
	}
	// Discovery does not require the source's display name to be finished.
	input.Source.Name = "Model list"
	source, err := s.validatedSource(input.Source, previous)
	s.mu.Unlock()
	if err != nil {
		httpapi.Reject(w, 400, err.Error())
		return
	}
	h.readSourceModels(w, r, source, input.Revision)
}

func (h *Handler) readSourceModels(w http.ResponseWriter, r *http.Request, source ModelSource, revision string) {
	models, details, err := h.fetchSourceModels(r.Context(), source)
	s := h.Catalog
	s.mu.Lock()
	changed := revision != s.value.Revision
	s.mu.Unlock()
	if changed {
		httpapi.Reject(w, 409, "MODEL_CATALOG_CHANGED")
		return
	}
	if err != nil {
		code := err.Error()
		if !slices.Contains([]string{"MODEL_LIST_UNAUTHORIZED", "MODEL_LIST_UNSUPPORTED", "MODEL_LIST_REDIRECT", "MODEL_LIST_TLS_CERTIFICATE"}, code) {
			code = "MODEL_LIST_FAILED"
		}
		httpapi.Reject(w, 502, code)
		return
	}
	valid := []string{}
	for _, model := range models {
		if len(model) <= 200 {
			valid = append(valid, model)
		}
	}
	validDetails := []agentproviders.SourceModelDetail{}
	for _, row := range details {
		if len(row.ID) <= 200 {
			validDetails = append(validDetails, row)
		}
	}
	s.rememberSourceDetails(source, revision, validDetails)
	httpapi.WriteJSON(w, 200, map[string]any{"data": map[string]any{"models": valid, "details": validDetails}})
}

func nativeProtocol(kind string) string {
	switch kind {
	case "claude":
		return "anthropic-messages"
	case "codex":
		return "openai-responses"
	default:
		return "openai-completions"
	}
}

func (h *Handler) fetchSourceModels(ctx context.Context, source ModelSource) ([]string, []agentproviders.SourceModelDetail, error) {
	var models []string
	details := []agentproviders.SourceModelDetail{}
	var err error
	if source.PluginSourceID != "" && h.Plugins != nil {
		var saved modelplugins.Source
		saved, err = h.Plugins.ReadSource(source.PluginSourceID)
		if err == nil {
			var provider modelplugins.Provider
			provider, err = h.Plugins.Provider(ctx, saved)
			if provider.FellBack {
				err = errors.New("MODEL_LIST_FAILED")
			}
			for _, model := range provider.Models {
				models = append(models, model.ID)
				tools, reasoning := model.Tools, model.Reasoning
				row := agentproviders.SourceModelDetail{ID: model.ID, Name: model.Name, Context: model.Context, Output: model.Output, Tools: &tools, Reasoning: &reasoning, InputModalities: []string{"text"}}
				if model.Image {
					row.InputModalities = []string{"text", "image"}
				}
				if model.Free {
					zero := float64(0)
					row.InputPrice = &zero
					row.OutputPrice = &zero
				} else if model.Cost != nil {
					input, output := model.Cost.Input, model.Cost.Output
					row.InputPrice = &input
					row.OutputPrice = &output
				}
				details = append(details, row)
			}
		}
	} else {
		details, err = agentproviders.ReadSourceModelDetails(ctx, agentproviders.Profile{BaseURL: source.BaseURL, Protocol: source.Protocol, AuthMode: source.AuthMode, APIKey: source.APIKey}, h.sourceClient(source))
		if source.Connector == openRouterFreeConnector {
			details = slices.DeleteFunc(details, func(row agentproviders.SourceModelDetail) bool { return !openRouterFreeModel(row) })
		}
		for _, row := range details {
			models = append(models, row.ID)
		}
	}
	return models, details, err
}
