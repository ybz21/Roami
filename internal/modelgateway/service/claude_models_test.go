package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent/providers"
)

func TestClaudeAppliesKnownWindowWithoutOverwritingUserSettings(t *testing.T) {
	const model = "deepseek-v4.1-flash-1017"
	const tokenPlan = "https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1"
	h := catalogHandler(t, tokenPlan, "openai-completions")
	s := h.Catalog
	s.value.Models[0].Candidates[0].Model = model
	s.rememberSourceDetails(s.value.Sources[0], s.value.Revision, []agentproviders.SourceModelDetail{{ID: model}})

	ctx := context.Background()
	nativeID := claudeModelPrefix + s.value.gatewayNames().published["coding-main"].ID
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"modelSettings":{"`+nativeID+`":{"effortLevel":"high"},"my-other-model":{"autoCompactWindow":200000}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	type modelSetting struct {
		Window int    `json:"autoCompactWindow"`
		Effort string `json:"effortLevel"`
	}
	readSettings := func() map[string]modelSetting {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var settings struct {
			ModelSettings map[string]modelSetting
		}
		if err := json.Unmarshal(raw, &settings); err != nil {
			t.Fatal(err)
		}
		return settings.ModelSettings
	}
	apply := func() {
		t.Helper()
		view, err := s.agents.View(ctx, "claude")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]string{"kind": "claude", "model": nativeID, "revision": view.Revision, "catalogRevision": s.value.Revision})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/model-gateway/catalog/apply", strings.NewReader(string(body))))
		if w.Code != 200 {
			t.Fatalf("apply returned %d: %s", w.Code, w.Body)
		}
	}
	restore := func() {
		t.Helper()
		view, err := s.agents.View(ctx, "claude")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.agents.Restore(ctx, "claude", view.Revision); err != nil {
			t.Fatal(err)
		}
	}

	apply()
	settings := readSettings()
	if settings[nativeID] != (modelSetting{1000000, "high"}) || settings["my-other-model"].Window != 200000 {
		t.Fatalf("incorrect per-model window or settings: %+v", settings)
	}
	restore()
	if got := readSettings()[nativeID]; got != (modelSetting{0, "high"}) {
		t.Fatalf("restore did not remove only the managed field: %+v", got)
	}

	s.rememberSourceDetails(s.value.Sources[0], s.value.Revision, []agentproviders.SourceModelDetail{{ID: model, Context: 262144}})
	apply()
	if got := readSettings()[nativeID].Window; got != 262144 {
		t.Fatalf("provider metadata must take precedence, got %d", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), "262144", "200000", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	apply()
	restore()
	if got := readSettings()[nativeID].Window; got != 200000 {
		t.Fatalf("user's window did not survive reapply and restore: %d", got)
	}
}

func TestClaudeDiscoveryAndDefaultFollowSavedMainAcrossSources(t *testing.T) {
	var got string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = body.Model
		_, _ = io.WriteString(w, `{"id":"fixture","choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	}))
	defer upstream.Close()
	h := catalogHandler(t, upstream.URL, "openai-completions")
	s := h.Catalog
	second := s.value.Sources[0]
	second.ID, second.Name = "other", "Other"
	otherKey := "other"
	second.SourceKey = &otherKey
	s.value.Sources = append(s.value.Sources, second)
	s.value.Models = append(s.value.Models, CatalogModel{ID: "another-model", Name: "Another", Protocol: second.Protocol, Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: second.ID, Model: "second"}}})
	main := func(id string) {
		saveNodeModels(t, h.state, map[string]any{"connection": map[string]string{"baseUrl": s.baseURL + "/v1", "apiKey": s.credential("roami")}, "main": map[string]string{"model": id}})
	}
	main("coding-main")
	view, _ := s.agents.View(context.Background(), "claude")
	body, _ := json.Marshal(map[string]string{"kind": "claude", "model": gatewayDefaultModel, "revision": view.Revision, "catalogRevision": s.value.Revision})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/model-gateway/catalog/apply", strings.NewReader(string(body))))
	if w.Code != 200 || s.view(context.Background()).DefaultModel != "coding-main" {
		t.Fatalf("default apply failed: %d %s", w.Code, w.Body)
	}
	raw, _ := os.ReadFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"))
	var settings struct {
		Model           string
		Env             map[string]string
		AvailableModels []string
	}
	_ = json.Unmarshal(raw, &settings)
	if settings.Model != "" || settings.Env["ANTHROPIC_DEFAULT_MODEL"] != gatewayDefaultModel || settings.Env["ANTHROPIC_MODEL"] != "" || !slices.Equal(settings.AvailableModels, []string{"roami"}) {
		t.Fatal("Claude's Default option does not follow the gateway")
	}
	for _, family := range []string{"OPUS", "SONNET", "FABLE", "HAIKU"} {
		if settings.Env["ANTHROPIC_DEFAULT_"+family+"_MODEL"] != "" {
			t.Fatalf("duplicate %s row remains configured", family)
		}
	}
	request := func(kind, method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+s.credential(kind))
		h.publicModels(w, r)
		return w
	}
	listed := request("claude", "GET", "/v1/models?limit=1000", "")
	var list struct {
		Data []struct {
			ID          string
			DisplayName string `json:"display_name"`
		}
	}
	_ = json.Unmarshal(listed.Body.Bytes(), &list)
	if listed.Code != 200 || len(list.Data) != 2 {
		t.Fatalf("missing gateway models: %s", listed.Body)
	}
	catalog := s.view(context.Background())
	for index, route := range []string{"coding-main", "another-model"} {
		row := list.Data[index]
		wantName := []string{"work/fixture", "other/second"}[index]
		if row.DisplayName != wantName || row.DisplayName != catalog.PublishedModelNames[route] || row.ID != claudeModelPrefix+catalog.PublishedModelIDs[route] {
			t.Fatalf("Claude discovery and catalog differ for %s: %+v", route, row)
		}
	}
	payload := func(id string) string {
		return `{"model":"` + id + `","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
	}
	for id, want := range map[string]string{
		gatewayDefaultModel: "fixture", gatewayDefaultModel + "[1m]": "fixture", "coding-main": "fixture",
		list.Data[1].ID: "second", list.Data[1].ID + "[1m]": "second", claudeModelPrefix + "another-model": "second",
	} {
		got = ""
		w := request("claude", "POST", "/v1/messages", payload(id))
		if w.Code != 200 || got != want || !strings.Contains(w.Body.String(), `"model":"`+id+`"`) {
			t.Fatalf("route %s: %d %s upstream=%s", id, w.Code, w.Body, got)
		}
	}
	main("another-model")
	if w := request("claude", "POST", "/v1/messages", payload(gatewayDefaultModel)); w.Code != 200 || got != "second" {
		t.Fatalf("default did not follow changed main: %d %s", w.Code, w.Body)
	}
	if uses := s.uses(context.Background()); !slices.Contains(uses["another-model"], "claude") {
		t.Fatal("default target is not protected from deletion")
	}
	main("missing")
	got = ""
	if w := request("claude", "POST", "/v1/messages", payload(gatewayDefaultModel)); w.Code != 400 || got != "" {
		t.Fatal("missing default silently chose another model")
	}
	if w := request("codex", "GET", "/v1/models", ""); strings.Contains(w.Body.String(), claudeModelPrefix) {
		t.Fatal("Claude discovery aliases leaked into other clients")
	}
}

func TestClaudeLabelsDistinguishRoutesSharingTheSameUpstream(t *testing.T) {
	h := catalogHandler(t, "https://upstream.example/v1", "openai-completions")
	c := h.Catalog.snapshot()
	source := c.Sources[0]
	model := c.Models[0]
	duplicate := model
	duplicate.ID = "another-route"
	pool := CatalogModel{ID: "pool", Name: "Coding Pool", GatewayAlias: "coding-pool", Aggregate: true, Strategy: "order", Protocol: source.Protocol, Candidates: model.Candidates}
	failover := CatalogModel{ID: "backup", Name: "Backups", GatewayAlias: "coding-backup", Strategy: "failover", Protocol: source.Protocol, Candidates: []ModelCandidate{{SourceID: source.ID, Model: "fixture"}, {SourceID: source.ID, Model: "backup"}}}
	c.Models = append(c.Models, duplicate, pool, failover)
	names := c.gatewayNames().modelLabels(c, nil)
	if a, b := names[model.ID], names[duplicate.ID]; a == b || !strings.HasPrefix(a, "work/fixture · ") || !strings.HasPrefix(b, "work/fixture · ") {
		t.Fatalf("routes sharing the upstream do not have distinct source-qualified labels: %q, %q", a, b)
	}
	if names[pool.ID] != "Coding Pool" || names[failover.ID] != "coding-backup" {
		t.Fatalf("route labels do not reflect their configured aliases: %v", names)
	}
}

func TestClaudeDefaultMatchesOnlyTheSavedDirectSource(t *testing.T) {
	h := catalogHandler(t, "https://upstream.example/v1", "openai-completions")
	saveNodeModels(t, h.state, map[string]any{"connection": map[string]string{"baseUrl": "https://upstream.example/v1", "apiKey": "upstream-secret"}, "main": map[string]string{"model": "fixture"}})
	if model := h.Catalog.defaultModel(h.Catalog.value); model == nil || model.ID != "coding-main" {
		t.Fatal("saved direct main cannot use its existing gateway route")
	}
	saveNodeModels(t, h.state, map[string]any{"connection": map[string]string{"baseUrl": "https://other.example/v1", "apiKey": "upstream-secret"}, "main": map[string]string{"model": "fixture"}})
	if model := h.Catalog.defaultModel(h.Catalog.value); model != nil {
		t.Fatal("same model name matched a different source")
	}
}
