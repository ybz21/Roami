package catalog

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestValidIDAndModelDefaults(t *testing.T) {
	for _, tc := range []struct {
		id    string
		valid bool
	}{
		{id: "a", valid: true},
		{id: "0", valid: true},
		{id: "A-b_2.x", valid: true},
		{id: strings.Repeat("a", 160), valid: true},
		{id: "", valid: false},
		{id: "-bad", valid: false},
		{id: ".bad", valid: false},
		{id: "_bad", valid: false},
		{id: "bad id", valid: false},
		{id: "bad/id", valid: false},
		{id: strings.Repeat("a", 161), valid: false},
	} {
		if got := ValidID(tc.id); got != tc.valid {
			t.Errorf("ValidID(%q) = %v, want %v", tc.id, got, tc.valid)
		}
	}

	cand := ModelCandidate{SourceID: "src", Model: "vendor/model"}
	if got := cand.Identity(); got != "src/vendor/model" {
		t.Fatalf("Identity = %q, want src/vendor/model", got)
	}

	zero := CatalogModel{}
	if !zero.IsEnabled() || !zero.SwitchOnLimit() || !zero.SwitchOnExhausted() || zero.Cooldown() != 60 {
		t.Fatalf("unexpected zero-value defaults: %+v", zero)
	}

	custom := CatalogModel{
		Enabled:         boolPtr(false),
		OnLimit:         boolPtr(false),
		OnExhausted:     boolPtr(false),
		CooldownSeconds: 15,
	}
	if custom.IsEnabled() || custom.SwitchOnLimit() || custom.SwitchOnExhausted() || custom.Cooldown() != 15 {
		t.Fatalf("unexpected explicit overrides: %+v", custom)
	}
}

func TestValidateModelsDirectFailoverAndAggregateContracts(t *testing.T) {
	sources := map[string]ModelSource{
		"s1": {ID: "s1", Protocol: "openai-completions"},
		"s2": {ID: "s2", Protocol: "anthropic-messages"},
	}

	t.Run("valid fixed failover and aggregate clear GatewayHidden", func(t *testing.T) {
		rows := []CatalogModel{
			{
				ID:            "fixed-1",
				Name:          "Fixed",
				Protocol:      "openai-completions",
				Strategy:      "fixed",
				GatewayHidden: true,
				Candidates:    []ModelCandidate{{SourceID: "s1", Model: "m1"}},
			},
			{
				ID:            "failover-1",
				Name:          "Failover",
				Protocol:      "openai-completions",
				Strategy:      "failover",
				GatewayHidden: true,
				Candidates: []ModelCandidate{
					{SourceID: "s1", Model: "m1"},
					{SourceID: "s2", Model: "m2"},
				},
			},
			{
				ID:              "agg-1",
				Aggregate:       true,
				HideMembers:     true,
				Name:            "Agg",
				Protocol:        "openai-responses",
				Strategy:        "weight",
				CooldownSeconds: 3600,
				MinContext:      10000000,
				Candidates: []ModelCandidate{
					{SourceID: "s1", Model: "m1"},
					{SourceID: GroupSource, Model: "other-group"},
				},
				Weights: map[string]int{
					"s1/m1":              1000,
					"@group/other-group": 1,
				},
			},
		}
		if err := ValidateModels(rows, sources); err != nil {
			t.Fatalf("ValidateModels valid rows: %v", err)
		}
		for _, row := range rows {
			if row.GatewayHidden {
				t.Errorf("ValidateModels did not clear GatewayHidden on %q", row.ID)
			}
		}
	})

	t.Run("all aggregate strategies accepted", func(t *testing.T) {
		for _, strategy := range []string{"smart", "order", "drain", "rotate", "usage", "pace", "weight", "fast", "cheap"} {
			row := CatalogModel{
				ID:         "agg-" + strategy,
				Aggregate:  true,
				Name:       "Agg",
				Protocol:   "anthropic-messages",
				Strategy:   strategy,
				Candidates: []ModelCandidate{{SourceID: "s2", Model: "m"}},
			}
			if err := ValidateModels([]CatalogModel{row}, sources); err != nil {
				t.Errorf("strategy %q rejected: %v", strategy, err)
			}
		}
	})

	tooManyFailover := make([]ModelCandidate, 9)
	for i := range tooManyFailover {
		tooManyFailover[i] = ModelCandidate{SourceID: "s1", Model: fmt.Sprintf("m-%d", i)}
	}
	tooManyAgg := make([]ModelCandidate, MaxAggregateMembers+1)
	for i := range tooManyAgg {
		tooManyAgg[i] = ModelCandidate{SourceID: "s1", Model: fmt.Sprintf("m-%d", i)}
	}
	tooManyWeights := make(map[string]int, MaxAggregateMembers+1)
	for i := range MaxAggregateMembers + 1 {
		tooManyWeights[fmt.Sprintf("s1/m-%d", i)] = 1
	}

	invalidCases := []struct {
		name string
		rows []CatalogModel
	}{
		{
			name: "hideMembers on non-aggregate",
			rows: []CatalogModel{{ID: "m", Name: "M", HideMembers: true, Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "default model ID",
			rows: []CatalogModel{{ID: DefaultModelID, Name: "M", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "blank name",
			rows: []CatalogModel{{ID: "m", Name: "   ", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "name over 200 chars",
			rows: []CatalogModel{{ID: "m", Name: strings.Repeat("n", 201), Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "duplicate IDs",
			rows: []CatalogModel{
				{ID: "dup", Name: "A", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}},
				{ID: "dup", Name: "B", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "y"}}},
			},
		},
		{
			name: "empty candidates",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "fixed"}},
		},
		{
			name: "fixed with two candidates",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}, {SourceID: "s1", Model: "y"}}}},
		},
		{
			name: "failover with one candidate",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "failover", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "failover exceeding 8 candidates",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "failover", Candidates: tooManyFailover}},
		},
		{
			name: "non-aggregate with aggregate strategy",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "smart", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "non-aggregate with group candidate",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "g"}}}},
		},
		{
			name: "missing source",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "missing", Model: "x"}}}},
		},
		{
			name: "primary source protocol mismatch",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "anthropic-messages", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "empty candidate model",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: ""}}}},
		},
		{
			name: "candidate model too long",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: strings.Repeat("x", 201)}}}},
		},
		{
			name: "candidate model control char",
			rows: []CatalogModel{{ID: "m", Name: "M", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "bad\nmodel"}}}},
		},
		{
			name: "aggregate invalid protocol",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "grpc", Strategy: "smart", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "aggregate invalid strategy",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "aggregate negative cooldown",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "smart", CooldownSeconds: -1, Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "aggregate cooldown above max",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "smart", CooldownSeconds: 3601, Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "aggregate negative minContext",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "smart", MinContext: -1, Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "aggregate minContext above max",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "smart", MinContext: 10000001, Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "aggregate exceeding max candidates",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "smart", Candidates: tooManyAgg}},
		},
		{
			name: "aggregate duplicate candidate",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "smart", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}, {SourceID: "s1", Model: "x"}}}},
		},
		{
			name: "aggregate weight below 1",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "weight", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}, Weights: map[string]int{"s1/x": 0}}},
		},
		{
			name: "aggregate weight above 1000",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "weight", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}, Weights: map[string]int{"s1/x": 1001}}},
		},
		{
			name: "aggregate orphan weight key",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "weight", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}, Weights: map[string]int{"s1/other": 10}}},
		},
		{
			name: "aggregate weights exceeding max",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "weight", Candidates: []ModelCandidate{{SourceID: "s1", Model: "x"}}, Weights: tooManyWeights}},
		},
		{
			name: "aggregate group candidate invalid ID",
			rows: []CatalogModel{{ID: "a", Aggregate: true, Name: "A", Protocol: "openai-completions", Strategy: "smart", Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "-bad"}}}},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateModels(tc.rows, sources); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ValidateModels = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestValidateRoutingGraphDepthCyclesDiamondAndLeafCap(t *testing.T) {
	t.Run("valid diamond DAG", func(t *testing.T) {
		models := []CatalogModel{
			{ID: "root", Aggregate: true, Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "left"}, {SourceID: GroupSource, Model: "right"}}},
			{ID: "left", Aggregate: true, Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "leaf"}}},
			{ID: "right", Aggregate: true, Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "leaf"}}},
			{ID: "leaf", Aggregate: true, Candidates: []ModelCandidate{{SourceID: "s1", Model: "m1"}}},
		}
		if err := ValidateRoutingGraph(models); err != nil {
			t.Fatalf("diamond DAG rejected: %v", err)
		}
	})

	t.Run("depth boundary 8 allowed and 9 rejected", func(t *testing.T) {
		buildChain := func(maxDepth int) []CatalogModel {
			models := make([]CatalogModel, maxDepth+1)
			for i := 0; i < maxDepth; i++ {
				models[i] = CatalogModel{
					ID:         fmt.Sprintf("g-%d", i),
					Aggregate:  true,
					Candidates: []ModelCandidate{{SourceID: GroupSource, Model: fmt.Sprintf("g-%d", i+1)}},
				}
			}
			models[maxDepth] = CatalogModel{
				ID:         fmt.Sprintf("g-%d", maxDepth),
				Aggregate:  true,
				Candidates: []ModelCandidate{{SourceID: "s1", Model: "leaf"}},
			}
			return models
		}
		if err := ValidateRoutingGraph(buildChain(8)); err != nil {
			t.Fatalf("depth 8 rejected: %v", err)
		}
		if err := ValidateRoutingGraph(buildChain(9)); err == nil || err.Error() != "MODEL_ROUTE_CYCLE" {
			t.Fatalf("depth 9 err = %v, want MODEL_ROUTE_CYCLE", err)
		}
	})

	t.Run("self cycle and indirect cycle rejected", func(t *testing.T) {
		if err := ValidateRoutingGraph([]CatalogModel{
			{ID: "a", Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "a"}}},
		}); err == nil || err.Error() != "MODEL_ROUTE_CYCLE" {
			t.Fatalf("self cycle err = %v", err)
		}
		if err := ValidateRoutingGraph([]CatalogModel{
			{ID: "a", Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "b"}}},
			{ID: "b", Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "a"}}},
		}); err == nil || err.Error() != "MODEL_ROUTE_CYCLE" {
			t.Fatalf("indirect cycle err = %v", err)
		}
	})

	t.Run("missing group target rejected", func(t *testing.T) {
		err := ValidateRoutingGraph([]CatalogModel{
			{ID: "a", Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "absent"}}},
		})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("missing group err = %v, want ErrInvalid", err)
		}
	})

	t.Run("expanded leaf limit 64 allowed and 65 rejected", func(t *testing.T) {
		makeLeaf := func(id string, n int) CatalogModel {
			cands := make([]ModelCandidate, n)
			for i := range n {
				cands[i] = ModelCandidate{SourceID: "s1", Model: fmt.Sprintf("%s-%d", id, i)}
			}
			return CatalogModel{ID: id, Aggregate: true, Candidates: cands}
		}
		exact := []CatalogModel{
			{ID: "root", Aggregate: true, Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "a"}, {SourceID: GroupSource, Model: "b"}}},
			makeLeaf("a", 32),
			makeLeaf("b", 32),
		}
		if err := ValidateRoutingGraph(exact); err != nil {
			t.Fatalf("64 leaves rejected: %v", err)
		}
		over := []CatalogModel{
			{ID: "root", Aggregate: true, Candidates: []ModelCandidate{{SourceID: GroupSource, Model: "a"}, {SourceID: GroupSource, Model: "b"}}},
			makeLeaf("a", 32),
			makeLeaf("b", 33),
		}
		if err := ValidateRoutingGraph(over); !errors.Is(err, ErrInvalid) {
			t.Fatalf("65 leaves err = %v, want ErrInvalid", err)
		}
	})
}

func TestCanonicalizeGroupsRewritesAliasesInModelsAndDrafts(t *testing.T) {
	models := []CatalogModel{
		{
			ID:           "canon-group",
			Aggregate:    true,
			GatewayAlias: "gw-group",
			Aliases:      []string{"old-group"},
			Candidates:   []ModelCandidate{{SourceID: "s1", Model: "m1"}},
		},
		{
			ID:        "parent",
			Aggregate: true,
			Candidates: []ModelCandidate{
				{SourceID: GroupSource, Model: "old-group"},
				{SourceID: GroupSource, Model: "unknown-group"},
				{SourceID: "s1", Model: "old-group"},
			},
		},
	}
	drafts := []CatalogModel{
		{
			ID:        "draft-1",
			Aggregate: true,
			Candidates: []ModelCandidate{
				{SourceID: GroupSource, Model: "gw-group"},
				{SourceID: GroupSource, Model: "old-group"},
			},
		},
	}

	CanonicalizeGroups(models, drafts)

	if got := models[1].Candidates[0].Model; got != "canon-group" {
		t.Fatalf("model group alias not canonicalized: %q", got)
	}
	if got := models[1].Candidates[1].Model; got != "unknown-group" {
		t.Fatalf("unknown group ref mutated: %q", got)
	}
	if got := models[1].Candidates[2].Model; got != "old-group" {
		t.Fatalf("non-group candidate mutated: %q", got)
	}
	if got := drafts[0].Candidates[0].Model; got != "canon-group" {
		t.Fatalf("draft gateway alias not canonicalized: %q", got)
	}
	if got := drafts[0].Candidates[1].Model; got != "canon-group" {
		t.Fatalf("draft alias not canonicalized: %q", got)
	}
}
