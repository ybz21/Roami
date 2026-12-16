package catalog

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestMatchesGatewayNameAdditionalNamesAndFindModel(t *testing.T) {
	withAlias := CatalogModel{
		ID:           "current",
		GatewayAlias: "legacy-gateway",
		Aliases:      []string{"old-1", "old-2"},
	}
	for _, id := range []string{"current", "legacy-gateway", "old-1", "old-2"} {
		if !withAlias.MatchesGatewayName(id) {
			t.Errorf("MatchesGatewayName(%q) = false, want true", id)
		}
	}
	for _, id := range []string{"", "unknown"} {
		if withAlias.MatchesGatewayName(id) {
			t.Errorf("MatchesGatewayName(%q) = true, want false", id)
		}
	}

	withoutGatewayAlias := CatalogModel{ID: "plain", Aliases: []string{"prev"}}
	if withoutGatewayAlias.MatchesGatewayName("") {
		t.Error("empty string must not match empty GatewayAlias")
	}
	if got := withoutGatewayAlias.AdditionalGatewayNames(); !slices.Equal(got, []string{"prev"}) {
		t.Fatalf("AdditionalGatewayNames without GatewayAlias = %v, want [prev]", got)
	}

	got := withAlias.AdditionalGatewayNames()
	want := []string{"legacy-gateway", "old-1", "old-2"}
	if !slices.Equal(got, want) {
		t.Fatalf("AdditionalGatewayNames = %v, want %v", got, want)
	}
	if !slices.Equal(withAlias.Aliases, []string{"old-1", "old-2"}) {
		t.Fatalf("AdditionalGatewayNames mutated Aliases: %v", withAlias.Aliases)
	}

	models := []CatalogModel{withAlias, withoutGatewayAlias}
	if found := FindModel(models, "legacy-gateway"); found != &models[0] {
		t.Fatalf("FindModel by gateway alias = %p, want %p", found, &models[0])
	}
	if found := FindModel(models, "prev"); found != &models[1] {
		t.Fatalf("FindModel by alias = %p, want %p", found, &models[1])
	}
	if found := FindModel(models, "missing"); found != nil {
		t.Fatalf("FindModel missing = %+v, want nil", found)
	}
}

func TestValidateAliasesRenameHistoryAndOwnership(t *testing.T) {
	previous := []CatalogModel{
		{
			ID:           "old-id",
			Aggregate:    true,
			Protocol:     "openai-completions",
			GatewayAlias: "gw-old",
			Aliases:      []string{"older-id"},
		},
		{
			ID:           "other-id",
			Aggregate:    false,
			Protocol:     "anthropic-messages",
			GatewayAlias: "gw-other",
		},
	}

	t.Run("valid rename preserving history and gateway alias", func(t *testing.T) {
		next := []CatalogModel{
			{
				ID:           "new-id",
				Aggregate:    true,
				Protocol:     "openai-completions",
				GatewayAlias: "gw-old",
				Aliases:      []string{"old-id", "older-id"},
			},
			{
				ID:           "other-id",
				Aggregate:    false,
				Protocol:     "anthropic-messages",
				GatewayAlias: "gw-other",
			},
		}
		if err := ValidateAliases(previous, next); err != nil {
			t.Fatalf("ValidateAliases valid rename: %v", err)
		}
	})

	t.Run("valid rename back to an older alias", func(t *testing.T) {
		next := []CatalogModel{
			{
				ID:        "older-id",
				Aggregate: true,
				Protocol:  "openai-completions",
				Aliases:   []string{"old-id"},
			},
		}
		if err := ValidateAliases(previous, next); err != nil {
			t.Fatalf("ValidateAliases revert rename: %v", err)
		}
	})

	t.Run("rejects more than 32 aliases", func(t *testing.T) {
		prevAliases := make([]string, 32)
		for i := range prevAliases {
			prevAliases[i] = fmt.Sprintf("a-%d", i)
		}
		prev := []CatalogModel{{ID: "base", Protocol: "openai-completions", Aliases: prevAliases}}
		next := []CatalogModel{{ID: "renamed", Protocol: "openai-completions", Aliases: append([]string{"base"}, prevAliases...)}}
		if err := ValidateAliases(prev, next); !errors.Is(err, ErrInvalid) {
			t.Fatalf("33 aliases err = %v, want ErrInvalid", err)
		}
	})

	t.Run("allows exact 32 aliases from single owner", func(t *testing.T) {
		prevAliases := make([]string, 31)
		for i := range prevAliases {
			prevAliases[i] = fmt.Sprintf("a-%d", i)
		}
		prev := []CatalogModel{{ID: "base", Protocol: "openai-completions", Aliases: prevAliases}}
		next := []CatalogModel{{ID: "renamed", Protocol: "openai-completions", Aliases: append([]string{"base"}, prevAliases...)}}
		if err := ValidateAliases(prev, next); err != nil {
			t.Fatalf("32 aliases err = %v, want nil", err)
		}
	})

	invalidCases := []struct {
		name string
		next []CatalogModel
		want error
	}{
		{
			name: "invalid model ID",
			next: []CatalogModel{{ID: "-bad"}},
			want: ErrInvalid,
		},
		{
			name: "default model ID reserved",
			next: []CatalogModel{{ID: DefaultModelID}},
			want: ErrInvalid,
		},
		{
			name: "duplicate model ID",
			next: []CatalogModel{{ID: "dup"}, {ID: "dup"}},
			want: ErrInvalid,
		},
		{
			name: "duplicate alias within model",
			next: []CatalogModel{{ID: "new-id", Aggregate: true, Protocol: "openai-completions", Aliases: []string{"old-id", "old-id"}}},
			want: ErrInvalid,
		},
		{
			name: "invented alias not in previous",
			next: []CatalogModel{{ID: "brand-new", Aliases: []string{"never-existed"}}},
			want: ErrInvalid,
		},
		{
			name: "dropped older alias from history",
			next: []CatalogModel{{ID: "new-id", Aggregate: true, Protocol: "openai-completions", Aliases: []string{"old-id"}}},
			want: ErrInvalid,
		},
		{
			name: "dropped previous ID when keeping alias",
			next: []CatalogModel{{ID: "new-id", Aggregate: true, Protocol: "openai-completions", Aliases: []string{"older-id"}}},
			want: ErrInvalid,
		},
		{
			name: "merged aliases from two previous owners",
			next: []CatalogModel{{ID: "new-id", Aggregate: true, Protocol: "openai-completions", Aliases: []string{"old-id", "older-id", "other-id"}}},
			want: ErrInvalid,
		},
		{
			name: "changed aggregate flag on model with history",
			next: []CatalogModel{{ID: "new-id", Aggregate: false, Protocol: "openai-completions", Aliases: []string{"old-id", "older-id"}}},
			want: ErrInvalid,
		},
		{
			name: "changed protocol on model with history",
			next: []CatalogModel{{ID: "new-id", Aggregate: true, Protocol: "openai-responses", Aliases: []string{"old-id", "older-id"}}},
			want: ErrInvalid,
		},
		{
			name: "hijacked another model gateway alias as ID",
			next: []CatalogModel{{ID: "gw-other", Protocol: "anthropic-messages"}},
			want: ErrInvalidAlias,
		},
		{
			name: "invalid gateway alias format",
			next: []CatalogModel{{ID: "fresh", GatewayAlias: "bad alias"}},
			want: ErrInvalidAlias,
		},
		{
			name: "default model ID as gateway alias",
			next: []CatalogModel{{ID: "fresh", GatewayAlias: DefaultModelID}},
			want: ErrInvalidAlias,
		},
		{
			name: "gateway alias collides with own ID",
			next: []CatalogModel{{ID: "fresh", GatewayAlias: "fresh"}},
			want: ErrInvalidAlias,
		},
		{
			name: "gateway alias collides with another model gateway alias",
			next: []CatalogModel{
				{ID: "first", GatewayAlias: "shared-gw"},
				{ID: "second", GatewayAlias: "shared-gw"},
			},
			want: ErrInvalidAlias,
		},
		{
			name: "gateway alias steals another previous model ID",
			next: []CatalogModel{{ID: "fresh", GatewayAlias: "other-id"}},
			want: ErrInvalidAlias,
		},
		{
			name: "gateway alias steals another previous model gateway alias",
			next: []CatalogModel{{ID: "fresh", GatewayAlias: "gw-other"}},
			want: ErrInvalidAlias,
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateAliases(previous, tc.next); !errors.Is(err, tc.want) {
				t.Fatalf("ValidateAliases = %v, want %v", err, tc.want)
			}
		})
	}
}
