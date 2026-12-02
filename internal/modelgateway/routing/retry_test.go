package routing

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/providers"
	"github.com/ybz21/Roami/internal/modelgateway/accounting"
	"github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelplugins"
)

func TestFreeModelRetryNeedsEveryApplicableDepletedWindowReset(t *testing.T) {
	now := time.Date(2026, time.November, 21, 12, 0, 0, 0, time.UTC)
	soon, late := now.Add(time.Hour), now.Add(2*time.Hour)
	zero := float64(0)
	quota := modelplugins.Quota{ObservedAt: now.UnixMilli(), Windows: []modelplugins.QuotaWindow{
		{Name: "Weekly", Balance: &zero, ResetsAt: soon.Format(time.RFC3339)},
		{Name: "5h", Balance: &zero, ResetsAt: late.Format(time.RFC3339)},
		{Model: "other", Balance: &zero},
	}}
	if result := quotaForModel(quota, "fixture", now); !result.RetryAt.Equal(late) || !result.Reset.Equal(soon) {
		t.Fatalf("retry time must honor both windows without changing the existing primary reset: %+v", result)
	}
	quota.Windows[1].ResetsAt = ""
	if result := quotaForModel(quota, "fixture", now); !result.RetryAt.IsZero() {
		t.Fatalf("depleted window with unknown reset must not advertise retry: %+v", result)
	}
}

func TestNestedFreeChoiceChecksToolsAndDeduplicatesWithoutMovingRotation(t *testing.T) {
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	a := catalog.ModelCandidate{SourceID: "source", Model: "a"}
	b := catalog.ModelCandidate{SourceID: "source", Model: "b"}
	noTools := catalog.ModelCandidate{SourceID: "source", Model: "no-tools"}
	unknown := catalog.ModelCandidate{SourceID: "source", Model: "unknown"}
	first := catalog.CatalogModel{ID: "first", Strategy: "order", Candidates: []catalog.ModelCandidate{noTools, a}}
	second := catalog.CatalogModel{ID: "second", Strategy: "order", Candidates: []catalog.ModelCandidate{unknown, b, a}}
	pool := catalog.CatalogModel{ID: "pool", Strategy: "rotate", FreeOnly: true, RequireTools: true,
		Candidates: []catalog.ModelCandidate{{SourceID: catalog.GroupSource, Model: first.ID}, {SourceID: catalog.GroupSource, Model: second.ID}}}
	snapshot := Snapshot{Models: []catalog.CatalogModel{pool, first, second}, Sources: []catalog.ModelSource{{ID: "source"}}}
	config := accounting.DefaultConfiguration()
	confirmed := accounting.PriceRule{Mode: "free", Confirmed: true}
	configured := true
	config.Pricing.DefaultConfigured = &configured
	config.Pricing.Sources = map[string]accounting.SourcePricing{"source": {Models: map[string]accounting.PriceRule{"a": confirmed, "b": confirmed, "no-tools": confirmed}}}
	tools := true
	deps := Dependencies{
		Now:           func() time.Time { return now },
		Configuration: func() (accounting.Configuration, error) { return config, nil },
		InspectSource: func(context.Context, catalog.ModelSource, string) DirectoryEvidence {
			return DirectoryEvidence{Details: []agentproviders.SourceModelDetail{
				{ID: a.Model, Tools: &tools}, {ID: b.Model, Tools: &tools}, {ID: noTools.Model}, {ID: unknown.Model, Tools: &tools},
			}}
		},
	}
	var selector Selector
	choose := func() *Choice {
		t.Helper()
		choice, err := selector.Choose(context.Background(), snapshot, pool, Requirements{}, false, deps)
		if err != nil {
			t.Fatal(err)
		}
		return choice
	}
	requireNext := func(choice *Choice, want catalog.ModelCandidate) Leaf {
		t.Helper()
		leaf, ok, err := choice.Next()
		if err != nil || !ok || leaf.Candidate != want {
			t.Fatalf("next = %v, %t, %v; want %v", leaf.Candidate, ok, err, want)
		}
		return leaf
	}
	choice := choose()
	leaf := requireNext(choice, a)
	selector.Rest(leaf, pool, http.StatusTooManyRequests, 90*time.Second, now)
	selector.Rest(leaf, pool, http.StatusTooManyRequests, 60*time.Second, now.Add(time.Second))
	now = now.Add(90 * time.Second)
	requireNext(choice, b)
	if leaf, ok, err := choice.Next(); ok || err != nil {
		t.Fatalf("retried the same physical channel after cooldown: %+v %v", leaf, err)
	}
	requireNext(choose(), b)
	requireNext(choose(), a)

	selector.Rest(leaf, pool, http.StatusTooManyRequests, 120*time.Second, now)
	selector.Rest(leaf, pool, http.StatusTooManyRequests, 60*time.Second, now.Add(time.Second))
	selector.Rest(Leaf{ChannelID: b.Identity() + "/"}, pool, http.StatusTooManyRequests, 180*time.Second, now)
	if at := choose().NextAvailableAt(); !at.Equal(now.Add(120 * time.Second)) {
		t.Fatalf("later short cooldown cut the earlier limit: next available = %v", at)
	}
}
