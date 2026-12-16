package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGatewayDiscoveryLANUsesOpenRouterContract(t *testing.T) {
	t.Setenv("ROAMI_MODEL_GATEWAY_RACK", "Rack 03")
	t.Setenv("ROAMI_MODEL_GATEWAY_NODE", "Compute 01")
	t.Setenv("ROAMI_MODEL_GATEWAY_NAME", "Inference")
	const (
		prefix    = "roami.gateway/rack-03/compute-01/inference"
		sourceID  = "b74945f7-1f4b-4629-8000-d6ef3421a7ca"
		poolID    = "2d062d22-5d95-4b22-ba38-602336352b47"
		modelName = "vendor/coder:free"
	)
	var discoveryCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			discoveryCalls.Add(1)
			_, _ = io.WriteString(w, `{"data":[{"id":"vendor/coder:free","created":1795705284,"description":"Fixture model","context_length":65536,"top_provider":{"context_length":32768,"max_completion_tokens":4096,"is_moderated":true},"architecture":{"input_modalities":["text","image"],"output_modalities":["text"],"tokenizer":"GPT"},"supported_parameters":["tools","temperature"]}]}`)
			return
		}
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Header.Get("Authorization") != "Bearer upstream-secret" {
			t.Errorf("upstream request invalid: %v", err)
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":1}}`, body.Model)
	}))
	defer upstream.Close()

	h := catalogHandler(t, upstream.URL+"/v1", "openai-completions")
	s := h.Catalog
	cfg := s.snapshot()
	cfg.Sources[0].ID, cfg.Sources[0].Name = sourceID, "OpenRouter Free"
	legacyKey := sourceID
	cfg.Sources[0].SourceKey = &legacyKey
	cfg.Models[0].Candidates = []ModelCandidate{{SourceID: sourceID, Model: modelName}}
	cfg.Models[0].GatewayAlias = "coder"
	disabled := false
	cfg.Models = append(cfg.Models,
		CatalogModel{ID: poolID, Name: "Coding Pool", Protocol: "openai-completions", Aggregate: true, Strategy: "order", HideMembers: true, Candidates: []ModelCandidate{{SourceID: sourceID, Model: "hidden-upstream"}}},
		CatalogModel{ID: "hidden-route", Name: "Hidden", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: sourceID, Model: "hidden-upstream"}}},
		CatalogModel{ID: "disabled-route", Name: "Disabled", Protocol: "openai-completions", Strategy: "fixed", Enabled: &disabled, Candidates: []ModelCandidate{{SourceID: sourceID, Model: "disabled-upstream"}}},
	)
	if err := s.update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	cfg = s.snapshot()
	cfg.Sources[0].Name, cfg.Models[1].Name = "New source label", "New pool label"
	if err := s.update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	pricing := testConfiguration(nil)
	pricing.Pricing.Sources = map[string]SourcePricing{sourceID: {Default: PriceRule{Mode: "free", Confirmed: true}}}
	if err := h.state.accounting.Configure(pricing); err != nil {
		t.Fatal(err)
	}
	const key = "fixture-external-directory"
	if w := setAccessKey(t, h, http.MethodPut, key, s.value.Revision); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	cfg = s.snapshot()
	cfg.LANEnabled = true
	if err := s.persist(cfg); err != nil {
		t.Fatal(err)
	}
	reopened, err := openCatalog(h.state)
	if err != nil {
		t.Fatal(err)
	}
	reopened.baseURL = s.baseURL
	h.Catalog = reopened

	lanRequest := func(method, path, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "192.168.120.12:41155"
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.serveGatewayLAN(w, r)
		return w
	}
	list := func() []openRouterModel {
		t.Helper()
		w := lanRequest("GET", "/v1/models", key, "")
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || len(envelope) != 3 ||
			string(envelope["total_count"]) != "2" || string(envelope["links"]) != `{"next":null}` {
			t.Fatalf("OpenRouter envelope: %s (%v)", w.Body, err)
		}
		var response openRouterModelList
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || len(response.Data) != 2 {
			t.Fatalf("discovery: %d %s (%v)", w.Code, w.Body, err)
		}
		for _, private := range []string{sourceID, poolID, "hidden-upstream", "disabled-upstream", "upstream-secret", upstream.URL, `"roami":`, `"display_name":`, `"strategy":`} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatalf("private catalog material published: %q", private)
			}
		}
		return response.Data
	}
	cold := list()
	if !strings.HasPrefix(cold[0].ID, prefix+"/") || cold[0].SupportedParameters == nil || len(cold[0].SupportedParameters) != 0 || cold[0].TopProvider.ContextLength != nil || discoveryCalls.Load() != 0 {
		t.Fatal("cold discovery performed an upstream request or invented capabilities")
	}
	if w := lanRequest("GET", "/v1/models", "", ""); w.Code != 401 {
		t.Fatal("public discovery accepted an unauthenticated client")
	}

	directID := prefix + "/source/openrouter-free." + gatewayDiscriminator(sourceID) + "/" + modelName
	publishedPool := prefix + "/pool/coding-pool/" + gatewayDiscriminator(poolID)
	query := url.Values{"route": {directID}, "contextRoute": {directID}, "enabled": {"true"}, "capability": {"tools"}, "free": {"true"}}
	private := httptest.NewRecorder()
	h.ServeHTTP(private, httptest.NewRequest("GET", "/v1/model-gateway/models?"+query.Encode(), nil))
	if private.Code != 200 || !strings.Contains(private.Body.String(), `"gatewayModelId":"`+directID+`"`) || !strings.Contains(private.Body.String(), `"id":"coding-main"`) || strings.Contains(private.Body.String(), poolID) {
		t.Fatalf("agent lookup did not resolve the selected route: %d %s", private.Code, private.Body)
	}
	models := list()
	direct, pool := models[0], models[1]
	if direct.ID != directID || direct.CanonicalSlug != directID || direct.ContextLength == nil || *direct.ContextLength != 65536 ||
		direct.TopProvider.MaxCompletionTokens == nil || *direct.TopProvider.MaxCompletionTokens != 4096 ||
		direct.TopProvider.ContextLength == nil || *direct.TopProvider.ContextLength != 32768 || !direct.TopProvider.IsModerated ||
		direct.Created != 1795705284 || direct.Description != "Fixture model" || direct.Architecture.Modality == nil || *direct.Architecture.Modality != "text+image->text" ||
		direct.Architecture.Tokenizer != "GPT" || direct.Pricing.Prompt != "0" || direct.Pricing.Completion != "0" ||
		!slices.Equal(direct.SupportedParameters, []string{"temperature", "tools"}) || len(direct.Endpoints) != 3 || discoveryCalls.Load() != 1 {
		t.Fatalf("direct discovery facts: %+v", direct)
	}
	if pool.ID != publishedPool || pool.ContextLength != nil || pool.Architecture.Modality != nil || len(pool.SupportedParameters) != 0 || pool.Architecture.InputModalities == nil || pool.TopProvider.MaxCompletionTokens != nil {
		t.Fatalf("pool discovery facts: %+v", pool)
	}
	detail := lanRequest("GET", direct.Links.Details, key, "")
	var item struct{ Data openRouterModel }
	if err := json.Unmarshal(detail.Body.Bytes(), &item); err != nil || detail.Code != http.StatusOK || item.Data.ID != direct.ID {
		t.Fatalf("model details link: %d %s (%v)", detail.Code, detail.Body, err)
	}
	hiddenID := prefix + "/source/openrouter-free." + gatewayDiscriminator(sourceID) + "/hidden-upstream"
	if w := lanRequest("GET", "/v1/model/"+url.PathEscape(hiddenID), key, ""); w.Code != http.StatusNotFound {
		t.Fatalf("hidden model details exposed: %d %s", w.Code, w.Body)
	}
	pricing.Currency = "USD"
	pricing.Pricing.Models = map[string]ModelPricing{"coding-main": {InputPerMillion: 0.25, OutputPerMillion: 1.5}}
	if err := h.state.accounting.Configure(pricing); err != nil {
		t.Fatal(err)
	}
	if paid := list()[0].Pricing; paid.Prompt != "0.00000025" || paid.Completion != "0.0000015" {
		t.Fatalf("expected per-token USD prices: %+v", paid)
	}
	pricing.Currency = "CNY"
	if err := h.state.accounting.Configure(pricing); err != nil {
		t.Fatal(err)
	}
	if unconverted := list()[0].Pricing; unconverted != dynamicOpenRouterPrice {
		t.Fatalf("non-USD pricing was advertised as USD: %+v", unconverted)
	}
	call := func(id string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, id)
		return lanRequest("POST", "/v1/chat/completions", key, body)
	}
	for _, id := range []string{directID, sourceID + "/" + modelName, "coder", "coding-main"} {
		if w := call(id); w.Code != 200 || !strings.Contains(w.Body.String(), modelName) {
			t.Fatalf("published ID or legacy alias did not route: %d %s", w.Code, w.Body)
		}
	}
	if w := call(publishedPool); w.Code != 200 || !strings.Contains(w.Body.String(), "hidden-upstream") {
		t.Fatalf("pool could not route to its hidden member: %d %s", w.Code, w.Body)
	}
	if w := call(strings.Replace(directID, "rack-03", "rack-99", 1)); w.Code != 400 || !strings.Contains(w.Body.String(), "MODEL_NOT_CONFIGURED") {
		t.Fatalf("foreign gateway ID accepted: %d %s", w.Code, w.Body)
	}
	t.Log("GET /v1/models (LAN) → 200, OpenRouter envelope: data, total_count, links.next")
	t.Logf("  %s", direct.ID)
	t.Logf("    context_length=%d  supported_parameters=%v  pricing.prompt=%q", *direct.ContextLength, direct.SupportedParameters, direct.Pricing.Prompt)
	t.Logf("  %s", pool.ID)
	t.Log("GET management directory (route + enabled + tools + free) → 200, one match")
	t.Log("POST /v1/chat/completions → 200 for listed IDs and legacy aliases")
}

func TestOpenAIClientDiscoverySharesOpenRouterContract(t *testing.T) {
	h := catalogHandler(t, "https://upstream.example/v1", "openai-completions")
	s := h.Catalog
	catalog := s.snapshot()
	catalog.Models[0].GatewayAlias = "native-model"
	if err := s.update(context.Background(), catalog); err != nil {
		t.Fatal(err)
	}
	publishedID := s.value.gatewayNames().published[catalog.Models[0].ID].ID
	for _, kind := range []string{"pi", "opencode", "roami", "codex", "mcode"} {
		t.Run(kind, func(t *testing.T) {
			key := s.credential(kind)
			r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			r.Header.Set("Authorization", "Bearer "+key)
			w := httptest.NewRecorder()
			h.servePublicModels(w, r, false)
			var response openRouterModelList
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || response.Links.Next != nil {
				t.Fatalf("OpenRouter discovery contract: %d %s (%v)", w.Code, w.Body, err)
			}
			found := false
			for _, entry := range response.Data {
				if entry.ID == publishedID && entry.CanonicalSlug == publishedID && entry.Links.Details == "/v1/model/"+url.PathEscape(publishedID) {
					found = true
				}
			}
			if !found {
				t.Fatalf("published ID absent from unified OpenRouter discovery: %s", w.Body)
			}
		})
	}
}
