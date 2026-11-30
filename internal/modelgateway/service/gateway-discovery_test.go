package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGatewayDiscoveryLANPublishesIdentityAndSchedulingFacts(t *testing.T) {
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
			_, _ = io.WriteString(w, `{"data":[{"id":"vendor/coder:free","context_length":65536,"top_provider":{"max_completion_tokens":4096},"architecture":{"input_modalities":["text","image"]},"supported_parameters":["tools"]}]}`)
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
	cfg.Models[0].Candidates = []ModelCandidate{{sourceID, modelName}}
	cfg.Models[0].GatewayAlias = "coder"
	disabled := false
	cfg.Models = append(cfg.Models,
		CatalogModel{ID: poolID, Name: "Coding Pool", Protocol: "openai-completions", Aggregate: true, Strategy: "order", HideMembers: true, Candidates: []ModelCandidate{{sourceID, "hidden-upstream"}}},
		CatalogModel{ID: "hidden-route", Name: "Hidden", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{sourceID, "hidden-upstream"}}},
		CatalogModel{ID: "disabled-route", Name: "Disabled", Protocol: "openai-completions", Strategy: "fixed", Enabled: &disabled, Candidates: []ModelCandidate{{sourceID, "disabled-upstream"}}},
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
	list := func() (gatewayIdentity, []gatewayModelEntry) {
		t.Helper()
		w := lanRequest("GET", "/v1/models", key, "")
		var response struct {
			Object string
			Data   []gatewayModelEntry
			Roami  gatewayIdentity
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || response.Object != "list" || len(response.Data) != 2 {
			t.Fatalf("discovery: %d %s (%v)", w.Code, w.Body, err)
		}
		for _, private := range []string{sourceID, poolID, "hidden-upstream", "disabled-upstream", "upstream-secret", upstream.URL} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatalf("private catalog material published: %q", private)
			}
		}
		return response.Roami, response.Data
	}
	identity, cold := list()
	if identity.Prefix != prefix || cold[0].Roami.Capabilities["tools"].Support != "unknown" || discoveryCalls.Load() != 0 {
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
	_, models := list()
	direct, pool := models[0], models[1]
	if direct.ID != directID || direct.Roami.UpstreamModel != modelName || direct.Roami.ContextWindow != 65536 || direct.Roami.MaxOutputTokens != 4096 ||
		direct.Roami.Alias != "coder" || direct.Roami.Pricing != "confirmed-free" || direct.Roami.Capabilities["tools"].Evidence != "advertised" ||
		direct.Roami.Capabilities["tools"].Delivery != "unknown" || len(direct.Roami.Protocols) != 3 || discoveryCalls.Load() != 1 {
		t.Fatalf("direct discovery facts: %+v", direct)
	}
	if pool.ID != publishedPool || pool.Roami.Kind != "aggregate" || pool.Roami.Strategy != "order" || pool.Roami.Source != "" || pool.Roami.Capabilities["tools"].Support != "unknown" {
		t.Fatalf("pool discovery facts: %+v", pool)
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
	t.Logf("GET /v1/models (LAN) → 200  rack=%s  node=%s  gateway=%s", identity.Rack, identity.Node, identity.Gateway)
	t.Logf("  %s", direct.ID)
	t.Logf("    upstream=%s  context=%d  tools=%s  pricing=%s", direct.Roami.UpstreamModel, direct.Roami.ContextWindow, direct.Roami.Capabilities["tools"].Evidence, direct.Roami.Pricing)
	t.Logf("  %s  strategy=%s", pool.ID, pool.Roami.Strategy)
	t.Log("GET management directory (route + enabled + tools + free) → 200, one match")
	t.Log("POST /v1/chat/completions → 200 for listed IDs and legacy aliases")
}
