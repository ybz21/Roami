package service

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/agentproviders"
	"github.com/ybz21/Roami/internal/modelgateway/accounting"
	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/directory"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
)

type openRouterModelList struct {
	Data       []openRouterModel   `json:"data"`
	TotalCount int                 `json:"total_count"`
	Links      openRouterListLinks `json:"links"`
}

// Native clients keep the lightweight list shape used before LAN discovery adopted OpenRouter.
func (s *CatalogStore) writeNativeModelList(w http.ResponseWriter, catalog ModelCatalog, kind string) {
	type model struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		Object      string `json:"object"`
		DisplayName string `json:"display_name"`
		OwnedBy     string `json:"owned_by"`
	}
	data := []model{}
	if catalogProtocol(kind, "openai-completions") && s.defaultModel(catalog) != nil {
		data = append(data, model{catalog.identity.defaultName(), "model", "model", "Roami Default", "roami"})
	}
	hidden := modelcatalog.HiddenGatewayMembers(catalog.Models)
	names := catalog.gatewayNames()
	for _, entry := range catalog.Models {
		if !entry.IsEnabled() || entry.HiddenAtGateway(hidden) {
			continue
		}
		published := names.published[entry.ID]
		data = append(data, model{published.ID, "model", "model", published.displayName(entry), "roami"})
	}
	httpapi.WriteJSON(w, 200, map[string]any{"object": "list", "data": data, "has_more": false})
}

type openRouterListLinks struct {
	Next *string `json:"next"`
}

type openRouterModel struct {
	ID                  string                 `json:"id"`
	CanonicalSlug       string                 `json:"canonical_slug"`
	HuggingFaceID       *string                `json:"hugging_face_id"`
	Name                string                 `json:"name"`
	Created             int64                  `json:"created"`
	Description         string                 `json:"description"`
	ContextLength       *int                   `json:"context_length"`
	Architecture        openRouterArchitecture `json:"architecture"`
	Pricing             openRouterPricing      `json:"pricing"`
	TopProvider         openRouterTopProvider  `json:"top_provider"`
	PerRequestLimits    map[string]int         `json:"per_request_limits"`
	SupportedParameters []string               `json:"supported_parameters"`
	DefaultParameters   map[string]*float64    `json:"default_parameters"`
	SupportedVoices     []string               `json:"supported_voices"`
	KnowledgeCutoff     *string                `json:"knowledge_cutoff"`
	ExpirationDate      *string                `json:"expiration_date"`
	Links               openRouterModelLinks   `json:"links"`
	Endpoints           []string               `json:"endpoints"`
}

type openRouterModelLinks struct {
	Details string `json:"details"`
}

type openRouterArchitecture struct {
	Modality         *string  `json:"modality"`
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
	Tokenizer        string   `json:"tokenizer"`
	InstructType     *string  `json:"instruct_type"`
}

type openRouterTopProvider struct {
	ContextLength       *int `json:"context_length"`
	MaxCompletionTokens *int `json:"max_completion_tokens"`
	IsModerated         bool `json:"is_moderated"`
}

type openRouterPricing struct {
	Prompt         string `json:"prompt"`
	Completion     string `json:"completion"`
	InputCacheRead string `json:"input_cache_read,omitempty"`
}

func gatewayClientProtocols(kind string) []string {
	switch kind {
	case "codex":
		return []string{"openai-responses"}
	case "claude":
		return []string{"anthropic-messages"}
	case "roami":
		return []string{"openai-completions"}
	default:
		return []string{"openai-completions", "openai-responses", "anthropic-messages"}
	}
}

func gatewayModelEndpoints(kind string) []string {
	paths := map[string]string{
		"openai-completions": "/v1/chat/completions",
		"openai-responses":   "/v1/responses",
		"anthropic-messages": "/v1/messages",
	}
	var result []string
	for _, protocol := range gatewayClientProtocols(kind) {
		result = append(result, paths[protocol])
	}
	return result
}

func openRouterModelRecord(id, name string, detail agentproviders.SourceModelDetail, price openRouterPricing, endpoints []string) openRouterModel {
	intOrNull := func(value int) *int {
		if value <= 0 {
			return nil
		}
		return &value
	}
	architecture := openRouterArchitecture{
		InputModalities: append([]string{}, detail.InputModalities...), OutputModalities: append([]string{}, detail.OutputModalities...),
		Tokenizer: "Other", InstructType: detail.InstructType,
	}
	if len(architecture.InputModalities) > 0 && len(architecture.OutputModalities) > 0 {
		modality := strings.Join(architecture.InputModalities, "+") + "->" + strings.Join(architecture.OutputModalities, "+")
		architecture.Modality = &modality
	}
	if detail.Tokenizer != nil && *detail.Tokenizer != "" {
		architecture.Tokenizer = *detail.Tokenizer
	}
	parameters := append([]string{}, detail.Parameters...)
	if detail.Parameters == nil {
		for _, parameter := range []struct {
			name      string
			supported *bool
		}{{"tools", detail.Tools}, {"reasoning", detail.Reasoning}, {"structured_outputs", detail.StructuredOutput}} {
			if parameter.supported != nil && *parameter.supported {
				parameters = append(parameters, parameter.name)
			}
		}
	}
	slices.Sort(parameters)
	return openRouterModel{
		ID: id, CanonicalSlug: id, Name: name, Created: detail.Created, Description: detail.Description,
		HuggingFaceID: detail.HuggingFaceID, ContextLength: intOrNull(detail.Context), Architecture: architecture, Pricing: price,
		TopProvider:         openRouterTopProvider{intOrNull(detail.ProviderContext), intOrNull(detail.Output), detail.IsModerated},
		SupportedParameters: slices.Compact(parameters), DefaultParameters: map[string]*float64{}, Endpoints: endpoints,
		Links: openRouterModelLinks{Details: "/v1/model/" + url.PathEscape(id)},
	}
}

var dynamicOpenRouterPrice = openRouterPricing{Prompt: "-1", Completion: "-1"}

func (s *CatalogStore) listedModelPrice(config accounting.Configuration, model CatalogModel, row directory.Row, sources map[string]ModelSource) openRouterPricing {
	if row.Pricing == "confirmed-free" {
		return openRouterPricing{Prompt: "0", Completion: "0"}
	}
	if !strings.EqualFold(config.Currency, "USD") {
		return dynamicOpenRouterPrice
	}
	price, known := config.Pricing.MatchingPrice(model.ID)
	if !known && !model.Aggregate && len(model.Candidates) == 1 {
		candidate := model.Candidates[0]
		rule, _ := config.Pricing.SourceRule(candidate.SourceID, candidate.Model)
		if sources[candidate.SourceID].PluginSourceID == "" && rule.Mode != "quota" {
			price, known = config.Pricing.RoutePriceAt(candidate.SourceID, candidate.Model, s.state.now())
		}
	}
	if !known {
		return dynamicOpenRouterPrice
	}
	perToken := func(perMillion float64) string {
		return strconv.FormatFloat(perMillion/1_000_000, 'f', -1, 64)
	}
	return openRouterPricing{Prompt: perToken(price.InputPerMillion), Completion: perToken(price.OutputPerMillion), InputCacheRead: perToken(price.CacheReadPerMillion)}
}

func (s *CatalogStore) writeGatewayDiscovery(w http.ResponseWriter, catalog ModelCatalog, kind string, codex bool, requested string) {
	if codex {
		options := s.modelOptions(catalog)
		if len(options) > 0 && options[0].ID == gatewayDefaultModel {
			options[0].ID = catalog.identity.defaultName()
		}
		httpapi.WriteJSON(w, 200, codexModelCatalog(options))
		return
	}
	hidden := modelcatalog.HiddenGatewayMembers(catalog.Models)
	names := catalog.gatewayNames()
	if kind == "claude" {
		data := []map[string]string{}
		for _, model := range catalog.Models {
			if model.IsEnabled() && !model.HiddenAtGateway(hidden) {
				entry := names.published[model.ID]
				data = append(data, map[string]string{"id": claudeModelPrefix + entry.ID, "type": "model", "display_name": entry.displayName(model)})
			}
		}
		httpapi.WriteJSON(w, 200, map[string]any{"data": data, "has_more": false})
		return
	}

	endpoints := gatewayModelEndpoints(kind)
	config, _ := s.state.accounting.Configuration()
	details, pluginFree := s.cachedModelDetails(catalog)
	facts := make(map[string]directory.Row, len(catalog.Models))
	for _, row := range directory.Build(catalog.Models, catalog.Sources, details, pluginFree, config.Pricing, false) {
		facts[row.ID] = row
	}
	sources := make(map[string]ModelSource, len(catalog.Sources))
	for _, source := range catalog.Sources {
		sources[source.ID] = source
	}
	data := make([]openRouterModel, 0, len(catalog.Models)+1)
	if (requested == "" || requested == catalog.identity.defaultName()) && catalogProtocol(kind, "openai-completions") && s.defaultModel(catalog) != nil {
		data = append(data, openRouterModelRecord(catalog.identity.defaultName(), "Roami Default", agentproviders.SourceModelDetail{}, dynamicOpenRouterPrice, endpoints))
	}
	for _, model := range catalog.Models {
		if !model.IsEnabled() || model.HiddenAtGateway(hidden) {
			continue
		}
		entry := names.published[model.ID]
		if requested != "" && entry.ID != requested {
			continue
		}
		var detail agentproviders.SourceModelDetail
		if !model.Aggregate && len(model.Candidates) == 1 {
			detail = details[model.Candidates[0]]
		}
		price := s.listedModelPrice(config, model, facts[model.ID], sources)
		data = append(data, openRouterModelRecord(entry.ID, entry.displayName(model), detail, price, endpoints))
	}
	if requested != "" {
		if len(data) != 1 {
			httpapi.Reject(w, http.StatusNotFound, "MODEL_NOT_CONFIGURED")
			return
		}
		httpapi.WriteJSON(w, 200, map[string]openRouterModel{"data": data[0]})
		return
	}
	httpapi.WriteJSON(w, 200, openRouterModelList{Data: data, TotalCount: len(data)})
}
