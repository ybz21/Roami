package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/ybz21/Roami/internal/modelgateway/directory"
)

func TestContextRouteRefreshLoadsNestedCandidateWindowsFromColdGateway(t *testing.T) {
	var requests, unrelated atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/models" {
			t.Errorf("unexpected source request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		_, _ = io.WriteString(w, `{"data":[{"id":"fixture","owned_by":"llamacpp","meta":{"n_ctx":262144,"n_ctx_train":1048576}}]}`)
	}))
	defer source.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unrelated.Add(1)
		http.NotFound(w, r)
	}))
	defer other.Close()

	const protocol = "openai-completions"
	h := catalogHandler(t, source.URL, protocol)
	config := h.Catalog.snapshot()
	config.Sources = append(config.Sources, ModelSource{
		ID: "unused", Name: "Unused", BaseURL: other.URL, Protocol: protocol,
		AuthMode: "bearer", APIKey: "fixture-unused",
	})
	disabled := false
	config.Models = append(config.Models,
		CatalogModel{ID: "unused-route", Name: "Unused", Protocol: protocol, Strategy: "fixed",
			Enabled: &disabled, Candidates: []ModelCandidate{{SourceID: "unused", Model: "fixture"}}},
		CatalogModel{ID: "pool", Name: "Pool", Protocol: protocol, Strategy: "order",
			Aggregate: true, Candidates: []ModelCandidate{
				{SourceID: groupSource, Model: "coding-main"}, {SourceID: groupSource, Model: "unused-route"},
			}},
	)
	if err := h.Catalog.update(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	pricing := testConfiguration(nil)
	pricing.Pricing.Sources = map[string]SourcePricing{
		"work":   {Default: PriceRule{Mode: "free", Confirmed: true}},
		"unused": {Default: PriceRule{Mode: "free", Confirmed: true}},
	}
	if err := h.state.accounting.Configure(pricing); err != nil {
		t.Fatal(err)
	}

	window := func(query string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/model-gateway/models"+query, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var response struct {
			Data struct {
				Models []directory.Row `json:"models"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK {
			t.Fatalf("directory %d %s: %v", w.Code, w.Body, err)
		}
		for _, model := range response.Data.Models {
			if model.ID == "pool" {
				return model.MinKnownContext
			}
		}
		t.Fatal("free pool missing from directory")
		return 0
	}
	if floor := window("?free=true"); floor != 0 || requests.Load() != 0 {
		t.Fatalf("ordinary read on cold gateway: window=%d requests=%d", floor, requests.Load())
	}
	id := h.Catalog.value.identity.Prefix + "/pool/pool"
	query := "?free=true&enabled=true&route=" + url.QueryEscape(id) + "&contextRoute=" + url.QueryEscape(id) + "&contextRoute=pool&contextRoute=unconfigured"
	for range 2 {
		if floor := window(query); floor != 262144 {
			t.Fatalf("selected route window: got %d, want 262144", floor)
		}
	}
	if requests.Load() != 1 || unrelated.Load() != 0 {
		t.Fatalf("unexpected fetch counts: selected=%d unrelated=%d", requests.Load(), unrelated.Load())
	}
}
