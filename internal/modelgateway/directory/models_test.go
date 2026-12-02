package directory

import (
	"testing"

	"github.com/ybz21/Roami/internal/agent/providers"
	"github.com/ybz21/Roami/internal/modelgateway/accounting"
	"github.com/ybz21/Roami/internal/modelgateway/catalog"
)

func TestAggregateSeparatesKnownContextFloorFromSingleModelCapacity(t *testing.T) {
	small := catalog.ModelCandidate{SourceID: "source", Model: "small"}
	large := catalog.ModelCandidate{SourceID: "source", Model: "large"}
	audio := catalog.ModelCandidate{SourceID: "source", Model: "audio"}
	unknown := catalog.ModelCandidate{SourceID: "source", Model: "unknown"}
	enabled, supportsTools := false, true
	models := []catalog.CatalogModel{
		{ID: "pool", Aggregate: true, Candidates: []catalog.ModelCandidate{
			large, {SourceID: catalog.GroupSource, Model: "text"}, {SourceID: catalog.GroupSource, Model: "disabled"}, unknown,
		}},
		{ID: "text", Aggregate: true, RequireTools: true, Candidates: []catalog.ModelCandidate{small, audio}},
		{ID: "disabled", Enabled: &enabled, Candidates: []catalog.ModelCandidate{audio}},
		{ID: "large", Candidates: []catalog.ModelCandidate{large}},
		{ID: "unknown", Aggregate: true, Candidates: []catalog.ModelCandidate{unknown}},
	}
	details := map[catalog.ModelCandidate]agentproviders.SourceModelDetail{
		small: {Context: 262144, Tools: &supportsTools},
		large: {Context: 960000},
		audio: {Context: 32000, Tools: &supportsTools, OutputModalities: []string{"audio"}},
	}
	result := map[string]Row{}
	for _, row := range Build(models, nil, details, nil, accounting.PricingConfig{}, false) {
		result[row.ID] = row
	}
	if result["pool"].MinKnownContext != 262144 || result["pool"].ContextWindow != 0 ||
		result["large"].ContextWindow != 960000 || result["unknown"].MinKnownContext != 0 {
		t.Fatalf("context facts = %+v", result)
	}
}
