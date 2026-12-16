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
	"gopkg.in/yaml.v3"
)

func TestNativeAgentDefaultsAndCompleteModelCatalogs(t *testing.T) {
	for _, kind := range []string{"pi", "opencode", "codex", "mcode"} {
		t.Run(kind, func(t *testing.T) {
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
			second.ID = "second"
			s.value.Sources = append(s.value.Sources, second)
			s.value.Models = append(s.value.Models, CatalogModel{ID: "second-route", Name: "Second", Protocol: second.Protocol, Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: second.ID, Model: "second"}}})
			main := func(id string) {
				saveNodeModels(t, h.state, map[string]any{"connection": map[string]string{"baseUrl": s.baseURL + "/v1"}, "main": map[string]string{"model": id}})
			}
			main("coding-main")
			view, _ := s.agents.View(context.Background(), kind)
			body, _ := json.Marshal(map[string]string{"kind": kind, "model": gatewayDefaultModel, "revision": view.Revision, "catalogRevision": s.value.Revision})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/model-gateway/catalog/apply", strings.NewReader(string(body))))
			if w.Code != 200 {
				t.Fatalf("apply default: %d %s", w.Code, w.Body)
			}
			view, _ = s.agents.View(context.Background(), kind)
			if view.Current.Model != gatewayDefaultModel || !view.Profiles[0].Applied {
				t.Fatalf("wrong native default: %+v", view)
			}
			var native map[string]any
			switch kind {
			case "pi":
				raw, _ := os.ReadFile(filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "models.json"))
				_ = json.Unmarshal(raw, &native)
				var provider map[string]any
				for _, row := range native["providers"].(map[string]any) {
					provider = row.(map[string]any)
				}
				if len(provider["models"].([]any)) != 3 {
					t.Fatal("Pi cannot select all routes and default")
				}
			case "opencode":
				raw, _ := os.ReadFile(os.Getenv("OPENCODE_CONFIG"))
				_ = json.Unmarshal(raw, &native)
				var provider map[string]any
				for _, row := range native["providers"].(map[string]any) {
					provider = row.(map[string]any)
				}
				if len(provider["models"].(map[string]any)) != 3 {
					t.Fatal("OpenCode cannot select all routes and default")
				}
			case "mcode":
				var config struct {
					Default   string `yaml:"defaultModel"`
					Providers map[string]struct {
						API    string                           `yaml:"api"`
						Models map[string]struct{ Name string } `yaml:"models"`
					} `yaml:"custom_provider"`
				}
				raw, err := os.ReadFile(view.ConfigPaths[0])
				if err != nil || yaml.Unmarshal(raw, &config) != nil || !strings.HasSuffix(config.Default, "/"+gatewayDefaultModel) || len(config.Providers) != 1 {
					t.Fatal("invalid MiniMax Code default or provider")
				}
				for _, provider := range config.Providers {
					if provider.API != "openai-completions" || len(provider.Models) != 3 || provider.Models[gatewayDefaultModel].Name != "Roami Default" {
						t.Fatal("MiniMax Code cannot select all routes and default")
					}
				}
			case "codex":
				raw, _ := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"))
				if !strings.Contains(string(raw), `"model_catalog_url" = "`+s.baseURL+`/v1/models"`) {
					t.Fatal("Codex remote model discovery is not enabled")
				}
			}
			catalogPath := "/v1/models"
			if kind == "codex" {
				catalogPath += "?client_version=0.167.2"
			}
			w = requestWithKey(h, s.credential(kind), catalogPath, "")
			var list struct {
				Models []struct {
					Slug        string
					DisplayName string `json:"display_name"`
				}
				Data []struct{ ID, Name string }
			}
			if json.Unmarshal(w.Body.Bytes(), &list) != nil || w.Code != 200 || len(list.Models)+len(list.Data) != 3 {
				t.Fatalf("incomplete discovery: %d %s", w.Code, w.Body)
			}
			if kind == "codex" {
				if list.Models[0].Slug != view.Current.Model || list.Models[1].DisplayName != "work/fixture" {
					t.Fatalf("Codex catalog differs from the default or gateway labels: %+v", list.Models)
				}
			} else if list.Data[0].ID != view.Current.Model || list.Data[1].Name != "work/fixture" {
				t.Fatalf("%s catalog differs from the default or gateway labels: %+v", kind, list.Data)
			}
			if w = keyAction(t, h, kind, "rotate"); w.Code != 200 {
				t.Fatalf("key rotation failed: %d %s", w.Code, w.Body)
			}
			view, _ = s.agents.View(context.Background(), kind)
			if kind != "codex" && len(view.Profiles[0].Models) != 3 {
				t.Fatal("key rotation lost the native model catalog")
			}
			path, payload := "/v1/chat/completions", `{"model":"roami-default","messages":[{"role":"user","content":"hi"}]}`
			if kind == "codex" {
				path, payload = "/v1/responses", `{"model":"roami-default","input":"hi"}`
			}
			if w = requestWithKey(h, s.credential(kind), path, payload); w.Code != 200 || got != "fixture" {
				t.Fatalf("default forwarding: %d %s", w.Code, w.Body)
			}
			qualified := strings.Replace(payload, gatewayDefaultModel, s.value.identity.defaultName(), 1)
			if w = requestWithKey(h, s.credential(kind), path, qualified); w.Code != 200 || got != "fixture" {
				t.Fatalf("qualified default forwarding: %d %s", w.Code, w.Body)
			}
			main("second-route")
			if w = requestWithKey(h, s.credential(kind), path, payload); w.Code != 200 || got != "second" {
				t.Fatal("default did not follow main across sources")
			}
			if _, err := s.agents.Restore(context.Background(), kind, view.Revision); err != nil {
				t.Fatalf("restore failed: %v", err)
			}
		})
	}
}

func TestNativeGatewayInventoriesFollowCatalogChanges(t *testing.T) {
	ctx := context.Background()
	h := catalogHandler(t, "https://upstream.example/v1", "openai-completions")
	s := h.Catalog
	for _, kind := range []string{"pi", "opencode", "mcode"} {
		view, err := s.agents.View(ctx, kind)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(map[string]string{"kind": kind, "model": "coding-main", "revision": view.Revision, "catalogRevision": s.value.Revision})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/model-gateway/catalog/apply", strings.NewReader(string(input))))
		if w.Code != 200 {
			t.Fatalf("%s apply: %d %s", kind, w.Code, w.Body)
		}
	}
	original := s.snapshot()
	next := s.snapshot()
	next.Models = append(next.Models, CatalogModel{ID: "new-route", Name: "New route", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "work", Model: "new"}}})
	check := func(catalog ModelCatalog, want []agentproviders.ModelOption) {
		t.Helper()
		catalog.Revision = s.value.Revision
		if err := s.update(ctx, catalog); err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{"pi", "opencode", "mcode"} {
			view, err := s.agents.View(ctx, kind)
			if err != nil || len(view.Profiles) != 1 || !view.Profiles[0].Applied || view.Current.Model != want[0].ID || !slices.Equal(view.Profiles[0].Models, want) {
				t.Fatalf("%s default or inventory mismatch: %+v, %v", kind, view, err)
			}
		}
	}
	prefix := s.value.identity.Prefix + "/source/work/"
	first := agentproviders.ModelOption{ID: prefix + "fixture", Name: "work/fixture"}
	check(next, []agentproviders.ModelOption{first, {ID: prefix + "new", Name: "work/new"}})
	check(original, []agentproviders.ModelOption{first})
}

func TestGatewayDefaultAndNativeCatalogRespectAggregateState(t *testing.T) {
	h := catalogHandler(t, "https://upstream.example/v1", "openai-completions")
	s := h.Catalog
	native := s.value.Models[0]
	active := CatalogModel{ID: "active-pool", Name: "Active", Aggregate: true, Protocol: native.Protocol, Strategy: "smart", Candidates: native.Candidates}
	disabled := active
	disabled.ID, disabled.Name = "disabled-pool", "Disabled"
	off := false
	disabled.Enabled = &off
	s.value.Models = []CatalogModel{disabled, active, native}
	main := func(endpoint, model string) {
		saveNodeModels(t, h.state, map[string]any{"connection": map[string]string{"baseUrl": endpoint, "apiKey": "upstream-secret"}, "main": map[string]string{"model": model}})
	}
	main(s.baseURL+"/v1", active.ID)
	if model := s.defaultModel(s.value); model == nil || model.ID != active.ID {
		t.Fatal("enabled group cannot be the gateway default")
	}
	options := s.modelOptions(s.value)
	if len(options) != 3 || options[0].ID != gatewayDefaultModel || options[1].ID != s.value.identity.Prefix+"/pool/"+active.ID || options[2].ID != s.value.identity.Prefix+"/source/work/fixture" {
		t.Fatalf("disabled group leaked into native catalog: %+v", options)
	}
	for _, kind := range []string{"claude", "codex"} {
		path := "/v1/models"
		if kind == "codex" {
			path += "?client_version=0.167.2"
		}
		result := requestWithKey(h, s.credential(kind), path, "")
		if result.Code != 200 || strings.Contains(result.Body.String(), disabled.ID) || !strings.Contains(result.Body.String(), active.ID) {
			t.Fatalf("invalid %s discovery: %d %s", kind, result.Code, result.Body)
		}
	}
	main(s.baseURL+"/v1", disabled.ID)
	if model := s.defaultModel(s.value); model != nil {
		t.Fatal("disabled group became the gateway default")
	}
	main("https://upstream.example/v1", "fixture")
	if model := s.defaultModel(s.value); model == nil || model.ID != native.ID {
		t.Fatal("direct source was mistaken for a group sharing its first member")
	}
}
