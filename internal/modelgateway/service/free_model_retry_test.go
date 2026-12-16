package service

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/hostroute"
	"github.com/ybz21/Roami/internal/modelgateway/monitor"
	"github.com/ybz21/Roami/internal/modelgateway/routing"
	"github.com/ybz21/Roami/internal/modelplugins"
)

func TestFreeModelRetryUsesHTTPHeaderOnlyBeforeUpstreamAttempts(t *testing.T) {
	const retryHeader = "Retry-After"
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set(retryHeader, "120")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":4,"completion_tokens":1}}`)
	}))
	defer upstream.Close()
	h := catalogHandler(t, upstream.URL, "openai-completions")
	config := testConfiguration(nil)
	config.Pricing.Sources = map[string]SourcePricing{"work": {Default: PriceRule{Mode: "free", Confirmed: true}}}
	if err := h.state.accounting.Configure(config); err != nil {
		t.Fatal(err)
	}
	saveNodeModels(t, h.state, map[string]any{"connection": map[string]any{"baseUrl": upstream.URL, "apiKey": "fixture"}, "worker": map[string]any{"model": "default-worker"}})
	route, err := hostroute.Read(h.state.paths, "worker")
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now().Truncate(time.Millisecond)
	h.state.now = func() time.Time { return clock }
	call := func(free bool, private bool) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"model":"coding-main","roami_free_only":%t,"messages":[{"role":"user","content":"hello"}]}`, free)
		request := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
		if private {
			request.Header.Set("X-Roami-Model-Role", "worker")
			request.Header.Set("X-Roami-Model-Route", route.Identity())
			h.ServeHTTP(w, request)
		} else {
			request.Header.Set("Authorization", "Bearer "+h.Catalog.credential("roami"))
			h.publicModels(w, request)
		}
		return w
	}
	if first := call(true, true); first.Header().Get(retryHeader) != "" || hits.Load() != 1 {
		t.Fatalf("attempted request acquired a retry receipt: status=%d hits=%d header=%q", first.Code, hits.Load(), first.Header().Get(retryHeader))
	}
	at := clock.Add(120 * time.Second)
	if blocked := call(true, true); blocked.Code != 503 || hits.Load() != 1 || blocked.Header().Get(retryHeader) != "120" {
		t.Fatalf("missing retry delay on the private route: status=%d hits=%d header=%q body=%s", blocked.Code, hits.Load(), blocked.Header().Get(retryHeader), blocked.Body)
	}
	if public := call(true, false); public.Code != 503 || public.Header().Get(retryHeader) != "120" || hits.Load() != 1 {
		t.Fatalf("missing retry delay on the public route: %d %q", public.Code, public.Header().Get(retryHeader))
	}
	clock = at
	if recovered := call(true, true); recovered.Code != 200 || hits.Load() != 2 || recovered.Header().Get(retryHeader) != "" {
		t.Fatalf("did not recover through the original free route: status=%d hits=%d body=%s", recovered.Code, hits.Load(), recovered.Body)
	}
	h.restRoute(routing.Leaf{ChannelID: "work/fixture/"}, h.Catalog.snapshot().Models[0], http.StatusUnauthorized, 0)
	if unauthorized := call(true, true); unauthorized.Code != 503 || hits.Load() != 2 || unauthorized.Header().Get(retryHeader) != "" {
		t.Fatalf("authentication cooldown received a free-capacity receipt: %d %q", unauthorized.Code, unauthorized.Header().Get(retryHeader))
	}
	if regular := call(false, false); regular.Header().Get(retryHeader) != "" {
		t.Fatalf("regular route received a free-capacity hint: %d %q", regular.Code, regular.Header().Get(retryHeader))
	}
}

type freePoolTransport func(*http.Request) (*http.Response, error)

func (f freePoolTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenRouterCompressedQuotaSpansDuplicateSourcesAndPreservesLocalFailures(t *testing.T) {
	clock := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	reset := clock.Add(120 * time.Second)
	var attempts atomic.Int32
	var compressed atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		var payload struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode fixture request: %v", err)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch payload.Model {
		case "missing:free":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":404}}`)
		case "limited:free":
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.UnixMilli(), 10))
			if r.Header.Get("Accept-Encoding") != "gzip" {
				t.Error("gateway transport did not negotiate gzip")
				w.WriteHeader(400)
				return
			}
			compressed.Store(true)
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(429)
			writer := gzip.NewWriter(w)
			fmt.Fprint(writer, `{"error":{"metadata":{"limit_source":"openrouter_free_tier_per_minute"}}}`)
			if err := writer.Close(); err != nil {
				t.Errorf("compress fixture response: %v", err)
			}
		default:
			t.Errorf("dispatched again using the exhausted credential: %s", payload.Model)
			w.WriteHeader(500)
		}
	}))
	defer upstream.Close()
	h := catalogHandler(t, catalog.OpenRouterBaseURL, "openai-completions")
	h.state.now = func() time.Time { return clock }
	transport := h.Client.Transport
	h.Client.Transport = freePoolTransport(func(r *http.Request) (*http.Response, error) {
		out := r.Clone(r.Context())
		out.URL.Scheme = "http"
		out.URL.Host = strings.TrimPrefix(upstream.URL, "http://")
		return transport.RoundTrip(out)
	})
	value := h.Catalog.snapshot()
	value.Sources[0].APIKey = "shared"
	value.Sources = append(value.Sources, ModelSource{
		ID: "duplicate", Name: "Duplicate", BaseURL: catalog.OpenRouterBaseURL,
		APIKey: value.Sources[0].APIKey, Protocol: "openai-completions", AuthMode: "bearer",
	})
	missing := ModelCandidate{SourceID: "work", Model: "missing:free"}
	value.Models[0].Aggregate, value.Models[0].Strategy = true, "order"
	value.Models[0].Candidates = []ModelCandidate{missing, {SourceID: "work", Model: "limited:free"}, {SourceID: "duplicate", Model: "other:free"}}
	value.Models = append(value.Models, CatalogModel{
		ID: "missing-route", Name: "Missing route", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{missing},
	})
	if err := h.Catalog.update(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	config := defaultConfiguration()
	confirmed := PriceRule{Mode: "free", Confirmed: true}
	config.Pricing.Sources = map[string]SourcePricing{"work": {Default: confirmed}, "duplicate": {Default: confirmed}}
	if err := h.state.accounting.Configure(config); err != nil {
		t.Fatal(err)
	}
	call := func(model string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"model":%q,"roami_free_only":true,"messages":[{"role":"user","content":"hello"}]}`, model)
		request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+h.Catalog.credential("roami"))
		request.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.publicModels(w, request)
		return w
	}
	const nextAvailable = "X-Roami-Model-Next-Available-At"
	first := call("coding-main")
	if first.Code != 503 || attempts.Load() != 2 || !compressed.Load() || first.Header().Get(nextAvailable) != reset.Format(time.RFC3339Nano) {
		t.Fatalf("compressed shared quota: status=%d attempts=%d headers=%v", first.Code, attempts.Load(), first.Header())
	}
	blocked := call("missing-route")
	if blocked.Code != 503 || blocked.Header().Get("Retry-After") != "" || blocked.Header().Get(nextAvailable) != "" || attempts.Load() != 2 {
		t.Fatalf("active 404 was masked by shared quota: status=%d attempts=%d headers=%v", blocked.Code, attempts.Load(), blocked.Header())
	}
	clock = clock.Add(60 * time.Second)
	blocked = call("missing-route")
	if blocked.Code != 503 || blocked.Header().Get("Retry-After") != "60" || attempts.Load() != 2 {
		t.Fatalf("expected shared quota hint after the local cooldown expired: status=%d attempts=%d headers=%v", blocked.Code, attempts.Load(), blocked.Header())
	}
	t.Log("gzip quota response blocked the duplicate source; active 404 suppressed the retry hint until its cooldown expired")
}

func TestOpenRouterCooldownFollowsCatalogCredential(t *testing.T) {
	h := catalogHandler(t, catalog.OpenRouterBaseURL, "openai-completions")
	value := h.Catalog.snapshot()
	value.Models[0].Aggregate, value.Models[0].Strategy = true, "order"
	value.Models[0].Candidates = []ModelCandidate{{SourceID: "work", Model: "first:free"}, {SourceID: "work", Model: "second:free"}}
	value.Sources[0].APIKey = "old"
	if err := h.Catalog.update(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, time.November, 30, 23, 30, 0, 0, time.UTC)
	h.state.now = func() time.Time { return clock }
	var calls []string
	h.Client.Transport = freePoolTransport(func(r *http.Request) (*http.Response, error) {
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		calls = append(calls, key+"/"+body.Model)
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case key == "new":
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
		case body.Model == "first:free":
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"metadata":{"limit_source":"upstream_provider_shared_pool"}}}`)
		default:
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"metadata":{"limit_source":"openrouter_free_tier_daily"}}}`)
		}
		return w.Result(), nil
	})
	call := func() *httptest.ResponseRecorder {
		return requestWithKey(h, h.Catalog.credential("roami"), "/v1/chat/completions", `{"model":"coding-main","messages":[{"role":"user","content":"hello"}]}`)
	}
	checkBlocked := func(w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != 503 || w.Header().Get("X-Roami-Model-Next-Available-At") != "2026-12-01T00:00:00Z" || len(calls) != 2 {
			t.Fatalf("status=%d capacity=%s calls=%v", w.Code, w.Header().Get("X-Roami-Model-Next-Available-At"), calls)
		}
	}
	old := h.Catalog.snapshot()
	choice, err := h.newRoutingChoice(context.Background(), old, old.Models[0], routing.Requirements{}, false)
	if err != nil {
		t.Fatal(err)
	}
	inFlight, ok, err := choice.Next()
	if err != nil || !ok {
		t.Fatalf("could not reserve an old-key request: %+v %t %v", inFlight, ok, err)
	}
	checkBlocked(call())
	value = h.Catalog.snapshot()
	value.Sources[0].Name = "Renamed source"
	if err := h.Catalog.update(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	checkBlocked(call())
	metered := old.Models[0]
	metered.Candidates = []ModelCandidate{{SourceID: "work", Model: "metered-model"}}
	choice, err = h.newRoutingChoice(context.Background(), old, metered, routing.Requirements{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if leaf, ok, err := choice.Next(); err != nil || !ok || leaf.Candidate.Model != "metered-model" {
		t.Fatalf("free quota affected selection of an unrelated model: %+v %t %v", leaf, ok, err)
	}
	value = h.Catalog.snapshot()
	value.Sources[0].APIKey = "new"
	if err := h.Catalog.update(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	h.restResponse(inFlight, old.Models[0], old.Sources[0], &http.Response{
		StatusCode: 429,
		Body:       io.NopCloser(strings.NewReader(`{"error":{"metadata":{"limit_source":"openrouter_free_tier_daily"}}}`)),
	})
	result := call()
	want := []string{"old/first:free", "old/second:free", "new/first:free"}
	if result.Code != 200 || !slices.Equal(calls, want) {
		t.Fatalf("new key inherited a previous cooldown: status=%d calls=%v", result.Code, calls)
	}
	t.Log("same-key rename preserved cooldowns, and a late response on the old key did not block the replacement")
}

func TestFreePoolWorkBuddyAndOpenRouterFailover(t *testing.T) {
	if os.Getenv("ROAMI_MAGPIE_BUN") == "" {
		t.Skip("set ROAMI_MAGPIE_BUN for the WorkBuddy plugin fixture")
	}
	h := pluginTestHandler(t)
	plugin := `
export const Plugin = async () => ({
  config: async cfg => {
    cfg.provider ??= {}
    cfg.provider.workbuddy = {
      name: 'WorkBuddy', npm: '@ai-sdk/openai-compatible', api: 'https://workbuddy.invalid/v1',
      models: {
        'hy4flash-free': { name: 'Hy4 flash free', tool_call: true, modalities: { input: ['text','image'] } },
        hy4flash: { name: 'Hy4 flash', tool_call: true, modalities: { input: ['text','image'] } },
      },
    }
  },
  auth: {
    provider: 'workbuddy', methods: [{ type: 'api', label: 'Key' }],
    loader: async getAuth => ({
      apiKey: (await getAuth())?.key,
      fetch: async (_url, init) => {
        const body = JSON.parse(init.body)
        if (body.model !== 'hy4flash-free' || !body.tools?.length || !body.messages?.[0]?.content?.some(part => part.type === 'image_url'))
          return new Response('unexpected model, tools or image', { status: 400 })
        const account = (await getAuth())?.key
        if (init.body.includes('limit-workbuddy') || init.body.includes('limit-all'))
          return new Response('{}', { status: 429, headers: { 'Retry-After': account === 'ybz' ? '90' : '120' } })
        return Response.json({ choices: [{ message: { role: 'assistant', content: account } }],
          usage: { prompt_tokens: 2, completion_tokens: 1 } })
      },
    }),
  },
})
`
	uploaded := pluginUpload(t, h, map[string]string{"package.json": `{"name":"free-pool-workbuddy","main":"index.mjs"}`, "index.mjs": plugin}, true)
	var pkg struct{ Data modelplugins.Package }
	if uploaded.Code != 200 || json.Unmarshal(uploaded.Body.Bytes(), &pkg) != nil {
		t.Fatal(uploaded.Body)
	}
	pluginJSON(t, h, "POST", "/inspect", map[string]any{"packageId": pkg.Data.ID})
	var workbuddy []ModelCandidate
	for _, account := range []string{"ybz", "hmh"} {
		raw := pluginJSON(t, h, "POST", "/sources", map[string]any{"packageId": pkg.Data.ID, "providerId": "workbuddy", "revision": h.Catalog.value.Revision})
		var source struct{ SourceID string }
		if err := json.Unmarshal(raw, &source); err != nil || source.SourceID == "" {
			t.Fatalf("created source: %s (%v)", raw, err)
		}
		pluginJSON(t, h, "POST", "/sources/"+source.SourceID+"/auth", map[string]any{"action": "apiKey", "method": 0, "key": account})
		workbuddy = append(workbuddy, ModelCandidate{SourceID: source.SourceID, Model: "hy4flash-free"})
	}

	clock := h.state.now()
	h.state.now = func() time.Time { return clock }
	var openRouterCalls []string
	h.Client.Transport = freePoolTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "openrouter.ai" {
			return nil, fmt.Errorf("unexpected upstream %s", r.URL.Host)
		}
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"data":[
				{"id":"unverified","supported_parameters":["tools"],"architecture":{"input_modalities":["text","image"]}},
				{"id":"paid","supported_parameters":["tools"],"architecture":{"input_modalities":["text","image"]}},
				{"id":"no-tools:free","supported_parameters":[],"architecture":{"input_modalities":["text","image"]}},
				{"id":"text-only:free","supported_parameters":["tools"],"architecture":{"input_modalities":["text"]}},
				{"id":"vision:free","supported_parameters":["tools"],"architecture":{"input_modalities":["text","image"]}},
				{"id":"alternate:free","supported_parameters":["tools"],"architecture":{"input_modalities":["text","image"]}}
			]}`)
			return w.Result(), nil
		}
		var payload struct {
			Model    string
			Messages json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			return nil, err
		}
		openRouterCalls = append(openRouterCalls, payload.Model)
		switch {
		case strings.Contains(string(payload.Messages), "limit-all"):
			w.WriteHeader(429)
			fmt.Fprintf(w, `{"error":{"metadata":{"limit_source":"openrouter_free_tier_per_minute","headers":{"X-RateLimit-Reset":"%d"}}}}`, clock.Add(180*time.Second).UnixMilli())
		case payload.Model == "vision:free" && strings.Contains(string(payload.Messages), "limit-model"):
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"metadata":{"limit_source":"upstream_provider_shared_pool"}}}`)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"OpenRouter"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
		}
		return w.Result(), nil
	})
	value := h.Catalog.snapshot()
	value.Sources = append(value.Sources, ModelSource{ID: "openrouter", Name: "OpenRouter", BaseURL: catalog.OpenRouterBaseURL, Protocol: "openai-completions", AuthMode: "bearer"})
	models := []CatalogModel{
		{ID: "openrouter-pool", Name: "OpenRouter pool", Aggregate: true, Protocol: "openai-completions", Strategy: "order"},
		{ID: "free", Name: "free", Aggregate: true, RequireTools: true, Protocol: "openai-completions", Strategy: "order",
			Candidates: []ModelCandidate{{SourceID: workbuddy[0].SourceID, Model: "hy4flash"}, workbuddy[0], workbuddy[1], {SourceID: groupSource, Model: "openrouter-pool"}, {SourceID: "openrouter", Model: "vision:free"}}},
	}
	confirmed := PriceRule{Mode: "free", Confirmed: true}
	openRouterRules := map[string]PriceRule{"paid": {Mode: "tokens", Price: ModelPricing{InputPerMillion: 1}}}
	for _, id := range []string{"unverified", "paid", "no-tools:free", "text-only:free", "vision:free", "alternate:free"} {
		models[0].Candidates = append(models[0].Candidates, ModelCandidate{SourceID: "openrouter", Model: id})
		if strings.HasSuffix(id, ":free") {
			openRouterRules[id] = confirmed
		}
	}
	value.Models = append(value.Models, models...)
	if err := h.Catalog.update(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	config := defaultConfiguration()
	defaultConfigured := true
	config.Pricing.DefaultConfigured = &defaultConfigured
	config.Pricing.Sources = map[string]SourcePricing{"openrouter": {Models: openRouterRules}}
	for _, candidate := range workbuddy {
		config.Pricing.Sources[candidate.SourceID] = SourcePricing{Models: map[string]PriceRule{"hy4flash-free": confirmed}}
	}
	if err := h.state.accounting.Configure(config); err != nil {
		t.Fatal(err)
	}
	store, err := monitor.Open(filepath.Join(t.TempDir(), "monitor.ring"), 30, func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	h.Monitor = store
	t.Cleanup(func() { _ = store.Close() })

	call := func(prompt string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"model":"free","roami_free_only":true,"tools":[{"type":"function","function":{"name":"inspect","parameters":{"type":"object"}}}],"messages":[{"role":"user","content":[{"type":"text","text":%q},{"type":"image_url","image_url":{"url":"data:image/png;base64,ZmFrZQ=="}}]}]}`, prompt)
		return requestWithKey(h, h.Catalog.credential("roami"), "/v1/chat/completions", body)
	}
	checkAttempts := func(reply *httptest.ResponseRecorder, status int, sources []string, statuses []int) {
		t.Helper()
		rows, _, err := store.Snapshot()
		terminal, attempts := monitor.FindRequest(rows, reply.Header().Get(requestHeader))
		var gotSources []string
		var gotStatuses []int
		for _, attempt := range attempts {
			gotSources = append(gotSources, attempt.SourceID)
			gotStatuses = append(gotStatuses, attempt.Status)
		}
		if err != nil || terminal == nil || reply.Code != status || !slices.Equal(gotSources, sources) || !slices.Equal(gotStatuses, statuses) {
			t.Fatalf("status=%d body=%s sources=%v statuses=%v storage=%v", reply.Code, reply.Body, gotSources, gotStatuses, err)
		}
	}
	ybz, hmh := workbuddy[0].SourceID, workbuddy[1].SourceID
	checkAttempts(call("normal"), 200, []string{ybz}, []int{200})
	checkAttempts(call("limit-workbuddy"), 200, []string{ybz, hmh, "openrouter"}, []int{429, 429, 200})

	clock = clock.Add(120 * time.Second)
	exhausted := call("limit-all")
	checkAttempts(exhausted, 503, []string{ybz, hmh, "openrouter"}, []int{429, 429, 429})
	wantAt := clock.Add(90 * time.Second).Format(time.RFC3339Nano)
	if gotAt := exhausted.Header().Get("X-Roami-Model-Next-Available-At"); gotAt != wantAt || exhausted.Header().Get("Retry-After") != "" {
		t.Fatalf("unexpected capacity hint after dispatch: %v, want %s", exhausted.Header(), wantAt)
	}
	blocked := call("limit-all")
	checkAttempts(blocked, 503, nil, nil)
	if got := blocked.Header().Get("Retry-After"); got != "90" || blocked.Header().Get("X-Roami-Model-Next-Available-At") != wantAt {
		t.Fatalf("unexpected cooldown response: %v", blocked.Header())
	}
	clock = clock.Add(90 * time.Second)
	checkAttempts(call("limit-workbuddy"), 503, []string{ybz}, []int{429})
	clock = clock.Add(30 * time.Second)
	checkAttempts(call("limit-workbuddy"), 503, []string{hmh}, []int{429})
	clock = clock.Add(60 * time.Second)
	checkAttempts(call("limit-model"), 200, []string{ybz}, []int{200})
	checkAttempts(call("limit-workbuddy limit-model"), 200, []string{ybz, "openrouter", "openrouter"}, []int{429, 429, 200})
	if want := []string{"vision:free", "vision:free", "vision:free", "alternate:free"}; !slices.Equal(openRouterCalls, want) {
		t.Fatalf("OpenRouter dispatches = %v, want %v", openRouterCalls, want)
	}
	t.Log("WorkBuddy normal 200, 429/429/OpenRouter 200, shared limit one dispatch per source, immediate retry zero dispatches with Retry-After=90, model-specific 429 fallback 200")
}
