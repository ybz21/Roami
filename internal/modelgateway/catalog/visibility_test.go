package catalog

import "testing"

func TestHiddenGatewayMembersAndHiddenAtGateway(t *testing.T) {
	direct := ModelCandidate{SourceID: "s", Model: "x"}
	nested := ModelCandidate{SourceID: "s", Model: "y"}
	visible := ModelCandidate{SourceID: "s", Model: "z"}

	models := []CatalogModel{
		{
			ID:          "root",
			Aggregate:   true,
			HideMembers: true,
			Candidates: []ModelCandidate{
				direct,
				{SourceID: GroupSource, Model: "child"},
				{SourceID: GroupSource, Model: "missing"},
			},
		},
		{
			ID:        "child",
			Aggregate: true,
			Candidates: []ModelCandidate{
				nested,
				{SourceID: GroupSource, Model: "root"}, // cycle must terminate cleanly
			},
		},
		{
			ID:          "visible-group",
			Aggregate:   true,
			HideMembers: false,
			Candidates:  []ModelCandidate{visible},
		},
		{
			ID:         "non-agg",
			Aggregate:  false,
			Candidates: []ModelCandidate{visible},
		},
	}

	hidden := HiddenGatewayMembers(models)
	if len(hidden) != 2 || !hidden[direct] || !hidden[nested] || hidden[visible] {
		t.Fatalf("HiddenGatewayMembers = %v", hidden)
	}

	if !(CatalogModel{Candidates: []ModelCandidate{visible, nested}}).HiddenAtGateway(hidden) {
		t.Error("non-aggregate containing hidden candidate should be hidden")
	}
	if (CatalogModel{Candidates: []ModelCandidate{visible}}).HiddenAtGateway(hidden) {
		t.Error("non-aggregate without hidden candidates should stay visible")
	}
	if (CatalogModel{Aggregate: true, Candidates: []ModelCandidate{direct}}).HiddenAtGateway(hidden) {
		t.Error("aggregate model must never be hidden by HiddenAtGateway")
	}
}
