package service

import (
	"net/http"

	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/directory"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
)

type gatewayModelEntry struct {
	ID          string               `json:"id"`
	Object      string               `json:"object"`
	Type        string               `json:"type"`
	OwnedBy     string               `json:"owned_by"`
	DisplayName string               `json:"display_name"`
	Roami       gatewayModelMetadata `json:"roami"`
}

type gatewayModelMetadata struct {
	Kind             string                              `json:"kind"`
	Alias            string                              `json:"alias,omitempty"`
	Source           string                              `json:"source,omitempty"`
	UpstreamModel    string                              `json:"upstream_model,omitempty"`
	UpstreamProtocol string                              `json:"upstream_protocol,omitempty"`
	Protocols        []string                            `json:"protocols"`
	Strategy         string                              `json:"strategy,omitempty"`
	RequiresTools    bool                                `json:"requires_tools,omitempty"`
	MinimumContext   int                                 `json:"minimum_context_tokens,omitempty"`
	Pricing          string                              `json:"pricing"`
	Capabilities     map[string]directory.CapabilityFact `json:"capabilities,omitempty"`
	ContextWindow    int                                 `json:"context_window,omitempty"`
	MinKnownContext  int                                 `json:"min_known_context_tokens,omitempty"`
	MaxOutputTokens  int                                 `json:"max_output_tokens,omitempty"`
	InputModalities  []string                            `json:"input_modalities,omitempty"`
	OutputModalities []string                            `json:"output_modalities,omitempty"`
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

func (s *CatalogStore) writeGatewayDiscovery(w http.ResponseWriter, catalog ModelCatalog, kind string, codex bool) {
	if codex {
		options := s.modelOptions(catalog)
		if len(options) > 0 && options[0].ID == gatewayDefaultModel {
			options[0].ID = catalog.identity.defaultName()
		}
		httpapi.WriteJSON(w, 200, codexModelCatalog(options))
		return
	}

	data := []gatewayModelEntry{}
	protocols := gatewayClientProtocols(kind)
	add := func(id, name string, meta gatewayModelMetadata) {
		if kind == "claude" {
			id = claudeModelPrefix + id
		}
		meta.Protocols = protocols
		data = append(data, gatewayModelEntry{id, "model", "model", "roami", name, meta})
	}
	if kind != "claude" && catalogProtocol(kind, "openai-completions") && s.defaultModel(catalog) != nil {
		add(catalog.identity.defaultName(), "Roami Default", gatewayModelMetadata{Kind: "default", Pricing: "unknown"})
	}
	facts := make(map[string]directory.Row, len(catalog.Models))
	for _, row := range s.directoryRows(catalog, false) {
		facts[row.ID] = row
	}
	hidden := modelcatalog.HiddenGatewayMembers(catalog.Models)
	names := catalog.gatewayNames()
	for _, model := range catalog.Models {
		if !model.IsEnabled() || model.HiddenAtGateway(hidden) {
			continue
		}
		entry, row := names.published[model.ID], facts[model.ID]
		meta := gatewayModelMetadata{
			Kind: row.Kind, Source: entry.Source, UpstreamModel: entry.Upstream,
			Strategy: row.Strategy, Pricing: row.Pricing, Capabilities: row.Capabilities,
			RequiresTools: row.RequiresTools, MinimumContext: row.MinimumContext,
			ContextWindow: row.ContextWindow, MinKnownContext: row.MinKnownContext, MaxOutputTokens: row.MaxOutputTokens,
			InputModalities: row.InputModalities, OutputModalities: row.OutputModalities,
		}
		if !opaqueGatewayKey.MatchString(model.GatewayAlias) {
			meta.Alias = model.GatewayAlias
		}
		if !model.Aggregate && len(model.Candidates) > 1 {
			meta.Kind = "failover"
		}
		if entry.Source != "" {
			meta.UpstreamProtocol = row.Protocol
		}
		add(entry.ID, entry.displayName(model), meta)
	}
	httpapi.WriteJSON(w, 200, map[string]any{"object": "list", "data": data, "has_more": false, "roami": catalog.identity})
}
