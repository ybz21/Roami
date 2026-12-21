package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
)

func TestGatewayInjectHTTPEndpointsAndPreLaunch(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	ledger := newLedger(t)
	h := NewHandler(ledger)
	catalog, err := openCatalog(ledger)
	if err != nil {
		t.Fatal(err)
	}
	catalog.value.Sources = []ModelSource{{ID: "src", Name: "Demo", BaseURL: "https://example.invalid/v1", Protocol: "openai-completions", AuthMode: "bearer", APIKey: "k"}}
	catalog.value.Models = []CatalogModel{{ID: "m1", Name: "Demo Model", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "src", Model: "demo-1"}}}}
	h.Catalog = catalog

	pub := httptest.NewServer(http.HandlerFunc(h.publicModels))
	defer pub.Close()
	catalog.baseURL = pub.URL

	// GET returns default script and gateway metadata.
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/v1/model-gateway/inject-scripts/mcode", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET inject script: %d %s", getRec.Code, getRec.Body.String())
	}
	var view gatewayInjectAPIView
	if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.IsDefault || !view.GatewayReady || view.GatewayConnected || view.GatewayModelsURL != pub.URL+"/v1/models" {
		t.Fatalf("unexpected GET view: %+v", view)
	}

	// Pre-launch skips when agent is not connected and still uses default script (never hijacks Official mode).
	preSkip := httptest.NewRecorder()
	h.ServeHTTP(preSkip, httptest.NewRequest(http.MethodPost, "/v1/model-gateway/inject-scripts/mcode/pre-launch", nil))
	if preSkip.Code != http.StatusOK || !strings.Contains(preSkip.Body.String(), `"not_connected"`) {
		t.Fatalf("expected pre-launch not_connected skip, got %d %s", preSkip.Code, preSkip.Body.String())
	}

	// Preview runs against live publicModels endpoint without modifying disk.
	prevRec := httptest.NewRecorder()
	h.ServeHTTP(prevRec, httptest.NewRequest(http.MethodPost, "/v1/model-gateway/inject-scripts/mcode/preview", bytes.NewReader([]byte(`{}`))))
	if prevRec.Code != http.StatusOK {
		t.Fatalf("POST preview: %d %s", prevRec.Code, prevRec.Body.String())
	}
	var prevRes agentproviders.GatewayInjectResult
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prevRes); err != nil {
		t.Fatal(err)
	}
	if prevRes.ErrorCode != "" || !prevRes.Changed || prevRes.Applied {
		t.Fatalf("unexpected preview result: %+v", prevRes)
	}
	if _, err := os.Stat(filepath.Join(home, ".minimax", "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("preview should not have created ~/.minimax/config.yaml")
	}

	// Run injects live gateway config atomically.
	runRec := httptest.NewRecorder()
	h.ServeHTTP(runRec, httptest.NewRequest(http.MethodPost, "/v1/model-gateway/inject-scripts/mcode/run", bytes.NewReader([]byte(`{}`))))
	if runRec.Code != http.StatusOK {
		t.Fatalf("POST run: %d %s", runRec.Code, runRec.Body.String())
	}
	var runRes agentproviders.GatewayInjectResult
	if err := json.Unmarshal(runRec.Body.Bytes(), &runRes); err != nil {
		t.Fatal(err)
	}
	if runRes.ErrorCode != "" || !runRes.Applied || !runRes.Changed {
		t.Fatalf("unexpected run result: %+v", runRes)
	}
	written, err := os.ReadFile(filepath.Join(home, ".minimax", "config.yaml"))
	if err != nil || !strings.Contains(string(written), pub.URL+"/v1") {
		t.Fatalf("expected ~/.minimax/config.yaml to contain gateway baseURL, got %q (%v)", written, err)
	}

	// Now that mcode is connected, pre-launch runs cleanly.
	preRan := httptest.NewRecorder()
	h.ServeHTTP(preRan, httptest.NewRequest(http.MethodPost, "/v1/model-gateway/inject-scripts/mcode/pre-launch", nil))
	if preRan.Code != http.StatusOK || !strings.Contains(preRan.Body.String(), `"ran":true`) {
		t.Fatalf("expected pre-launch to run once connected, got %d %s", preRan.Code, preRan.Body.String())
	}

	// PUT updates custom script and flags.
	customBody, _ := json.Marshal(map[string]any{
		"script":       "#!/usr/bin/env bash\necho custom-ok\n",
		"autoOnLaunch": false,
	})
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, httptest.NewRequest(http.MethodPut, "/v1/model-gateway/inject-scripts/mcode", bytes.NewReader(customBody)))
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT custom script: %d %s", putRec.Code, putRec.Body.String())
	}
	var updated gatewayInjectAPIView
	if err := json.Unmarshal(putRec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.IsDefault || updated.AutoOnLaunch {
		t.Fatalf("unexpected PUT view: %+v", updated)
	}
}

func TestGatewayInjectMCodePreLaunchSyncsNewModelForSpacedProvider(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")

	ledger := newLedger(t)
	h := NewHandler(ledger)
	catalog, err := openCatalog(ledger)
	if err != nil {
		t.Fatal(err)
	}
	catalog.value.Sources = []ModelSource{{ID: "src", Name: "Demo", BaseURL: "https://example.invalid/v1", Protocol: "openai-completions", AuthMode: "bearer", APIKey: "k"}}
	catalog.value.Models = []CatalogModel{
		{ID: "m1", Name: "Demo Model 1", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "src", Model: "demo-1"}}},
	}
	h.Catalog = catalog

	pub := httptest.NewServer(http.HandlerFunc(h.publicModels))
	defer pub.Close()
	catalog.baseURL = pub.URL

	// Seed ~/.minimax/config.yaml connected to the gateway via a spaced/quoted provider ID.
	mcodeDir := filepath.Join(home, ".minimax")
	if err := os.MkdirAll(mcodeDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(mcodeDir, "config.yaml")
	seed := strings.Join([]string{
		`defaultModel: "custom_provider:Roami Gateway/roami-default"`,
		`permissionMode: "off"`,
		`custom_provider:`,
		`  "Roami Gateway":`,
		`    name: Roami Gateway`,
		`    api: openai-completions`,
		`    enabled: true`,
		`    options:`,
		`      baseURL: "` + pub.URL + `/v1"`,
		`      apiKey: "old-key"`,
		`    models:`,
		`      roami-default:`,
		`        name: Roami Default`,
		"",
	}, "\n")
	if err := os.WriteFile(cfgPath, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}

	// Add a new model on the gateway side.
	catalog.value.Models = append(catalog.value.Models, CatalogModel{
		ID: "m2", Name: "Brand New Model", Protocol: "openai-completions", Strategy: "fixed",
		Candidates: []ModelCandidate{{SourceID: "src", Model: "demo-2"}},
	})

	// Opening mcode triggers pre-launch inject; it must update "Roami Gateway" in place.
	preRec := httptest.NewRecorder()
	h.ServeHTTP(preRec, httptest.NewRequest(http.MethodPost, "/v1/model-gateway/inject-scripts/mcode/pre-launch", nil))
	if preRec.Code != http.StatusOK {
		t.Fatalf("POST pre-launch: %d %s", preRec.Code, preRec.Body.String())
	}
	var outcome struct {
		Ran         bool   `json:"ran"`
		Applied     bool   `json:"applied"`
		Changed     bool   `json:"changed"`
		ErrorCode   string `json:"errorCode"`
		ErrorDetail string `json:"errorDetail"`
	}
	if err := json.Unmarshal(preRec.Body.Bytes(), &outcome); err != nil {
		t.Fatal(err)
	}
	if !outcome.Ran || !outcome.Applied || !outcome.Changed || outcome.ErrorCode != "" {
		t.Fatalf("expected pre-launch to apply new model cleanly, got %+v", outcome)
	}
	written, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), "demo-2") {
		t.Fatalf("expected ~/.minimax/config.yaml to contain newly added model demo-2, got:\n%s", written)
	}
	if strings.Count(string(written), `"Roami Gateway":`) != 1 {
		t.Fatalf("expected exactly one Roami Gateway provider block, got:\n%s", written)
	}
}

func TestGatewayInjectClaudePreLaunchUsesBearerAuthByDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	ledger := newLedger(t)
	h := NewHandler(ledger)
	catalog, err := openCatalog(ledger)
	if err != nil {
		t.Fatal(err)
	}
	catalog.value.Sources = []ModelSource{{ID: "src", Name: "Demo", BaseURL: "https://example.invalid/v1", Protocol: "openai-completions", AuthMode: "bearer", APIKey: "k"}}
	catalog.value.Models = []CatalogModel{
		{ID: "m1", Name: "Demo Model", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "src", Model: "demo-1"}}},
	}
	h.Catalog = catalog

	pub := httptest.NewServer(http.HandlerFunc(h.publicModels))
	defer pub.Close()
	catalog.baseURL = pub.URL

	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(claudeDir, "settings.json")
	seed := `{"env":{"ANTHROPIC_BASE_URL":"` + pub.URL + `","ANTHROPIC_AUTH_TOKEN":"old-token"}}`
	if err := os.WriteFile(cfgPath, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}

	preRec := httptest.NewRecorder()
	h.ServeHTTP(preRec, httptest.NewRequest(http.MethodPost, "/v1/model-gateway/inject-scripts/claude/pre-launch", nil))
	if preRec.Code != http.StatusOK {
		t.Fatalf("POST pre-launch(claude): %d %s", preRec.Code, preRec.Body.String())
	}
	written, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(written)
	if !strings.Contains(text, `"ANTHROPIC_AUTH_TOKEN"`) || strings.Contains(text, `"ANTHROPIC_API_KEY"`) {
		t.Fatalf("expected claude inject to keep bearer auth token, got:\n%s", text)
	}
	if !strings.Contains(text, `"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "1"`) {
		t.Fatalf("expected claude discovery flag, got:\n%s", text)
	}
}

func TestGatewayInjectModelsOnlySyncPreservesNonGatewayDefaultAcrossAgents(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")

	ledger := newLedger(t)
	h := NewHandler(ledger)
	catalog, err := openCatalog(ledger)
	if err != nil {
		t.Fatal(err)
	}
	catalog.value.Sources = []ModelSource{{ID: "src", Name: "Demo", BaseURL: "https://example.invalid/v1", Protocol: "openai-completions", AuthMode: "bearer", APIKey: "k"}}
	catalog.value.Models = []CatalogModel{
		{ID: "m1", Name: "Brand New Model", Protocol: "openai-completions", Strategy: "fixed", Candidates: []ModelCandidate{{SourceID: "src", Model: "fresh-model"}}},
	}
	h.Catalog = catalog

	pub := httptest.NewServer(http.HandlerFunc(h.publicModels))
	defer pub.Close()
	catalog.baseURL = pub.URL

	// 1. mcode: active defaultModel is official minimax/MiniMax-M4, custom_provider has Roami Gateway
	// using origin-only baseURL (without /v1) and extra custom fields that must be preserved.
	mcodeDir := filepath.Join(home, ".minimax")
	if err := os.MkdirAll(mcodeDir, 0700); err != nil {
		t.Fatal(err)
	}
	mcodeCfg := filepath.Join(mcodeDir, "config.yaml")
	if err := os.WriteFile(mcodeCfg, []byte(strings.Join([]string{
		`defaultModel: minimax/MiniMax-M4`,
		`custom_provider:`,
		`  "Roami Gateway":`,
		`    name: My Local Gateway`,
		`    api: anthropic-messages`,
		`    enabled: true`,
		`    customMeta: keep-me`,
		`    options:`,
		`      baseURL: "` + pub.URL + `"`,
		`      apiKey: old-key`,
		`    models:`,
		`      stale-model:`,
		`        name: Stale`,
		"",
	}, "\n")), 0600); err != nil {
		t.Fatal(err)
	}

	// Verify GET view distinguishes active connection (false) from configured provider (true).
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/v1/model-gateway/inject-scripts/mcode", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET inject-scripts/mcode: %d %s", getRec.Code, getRec.Body.String())
	}
	var mcodeView gatewayInjectAPIView
	if err := json.Unmarshal(getRec.Body.Bytes(), &mcodeView); err != nil {
		t.Fatal(err)
	}
	if mcodeView.GatewayConnected || !mcodeView.GatewayProviderConfigured {
		t.Fatalf("expected gatewayConnected=false and gatewayProviderConfigured=true, got %+v", mcodeView)
	}

	// 2. codex: active model_provider is openai, [model_providers."Roami Gateway"] uses origin-only
	// base_url and custom provider settings that must be preserved in models_only mode.
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0700); err != nil {
		t.Fatal(err)
	}
	codexCfg := filepath.Join(codexDir, "config.toml")
	if err := os.WriteFile(codexCfg, []byte(strings.Join([]string{
		`model_provider = "openai"`,
		`model = "gpt-5"`,
		``,
		`[model_providers."Roami Gateway"]`,
		`name = "My Custom Gateway"`,
		`base_url = "` + pub.URL + `"`,
		`wire_api = "chat"`,
		`request_max_retries = 7`,
		`http_headers = { "X-Custom" = "keep" }`,
		`experimental_bearer_token = "old-key"`,
		"",
	}, "\n")), 0600); err != nil {
		t.Fatal(err)
	}

	// 3. pi: active defaultProvider is "other", but models.json has a local gateway provider (origin-only).
	piDir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0700); err != nil {
		t.Fatal(err)
	}
	piSettings := filepath.Join(piDir, "settings.json")
	piModels := filepath.Join(piDir, "models.json")
	if err := os.WriteFile(piSettings, []byte(`{"defaultProvider":"other","defaultModel":"other-1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(piModels, []byte(`{"providers":{"other":{"name":"Other","baseUrl":"https://other.invalid/v1","api":"openai-completions","apiKey":"k","models":[{"id":"other-1","name":"Other 1"}]},"Roami Gateway":{"name":"Roami Gateway","baseUrl":"`+pub.URL+`","api":"openai-completions","apiKey":"old","models":[{"id":"stale","name":"Stale"}]}}}`), 0600); err != nil {
		t.Fatal(err)
	}

	// 4. opencode: active model is "other/other-1", providers has a local gateway provider (origin-only).
	ocDir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(ocDir, 0700); err != nil {
		t.Fatal(err)
	}
	ocCfg := filepath.Join(ocDir, "opencode.json")
	if err := os.WriteFile(ocCfg, []byte(`{"model":"other/other-1","providers":{"other":{"name":"Other","package":"@opencode/ai/providers/openai-compatible","settings":{"baseURL":"https://other.invalid/v1","apiKey":"k"},"models":{"other-1":{"name":"Other 1"}}},"Roami Gateway":{"name":"Roami Gateway","package":"@opencode/ai/providers/openai-compatible","settings":{"baseURL":"`+pub.URL+`","apiKey":"old"},"models":{"stale":{"name":"Stale"}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}

	for _, kind := range []string{"mcode", "codex", "pi", "opencode"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/model-gateway/inject-scripts/"+kind+"/pre-launch", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"applied":true`) {
			t.Fatalf("pre-launch(%s) did not apply models_only sync: %d %s", kind, rec.Code, rec.Body.String())
		}
	}

	mcRaw, _ := os.ReadFile(mcodeCfg)
	mcText := string(mcRaw)
	if !strings.Contains(mcText, "defaultModel: minimax/MiniMax-M4") ||
		!strings.Contains(mcText, "fresh-model") ||
		!strings.Contains(mcText, "name: My Local Gateway") ||
		!strings.Contains(mcText, "api: anthropic-messages") ||
		!strings.Contains(mcText, "customMeta: keep-me") {
		t.Fatalf("mcode models_only clobbered provider fields or missed model:\n%s", mcText)
	}
	cxRaw, _ := os.ReadFile(codexCfg)
	cxText := string(cxRaw)
	if !strings.Contains(cxText, `model_provider = "openai"`) ||
		!strings.Contains(cxText, `model_catalog_url = "`+pub.URL+`/v1/models"`) ||
		!strings.Contains(cxText, `name = "My Custom Gateway"`) ||
		!strings.Contains(cxText, `wire_api = "chat"`) ||
		!strings.Contains(cxText, `request_max_retries = 7`) ||
		!strings.Contains(cxText, `http_headers = { "X-Custom" = "keep" }`) {
		t.Fatalf("codex models_only clobbered provider fields or missed catalog url:\n%s", cxText)
	}
	piSetRaw, _ := os.ReadFile(piSettings)
	piModRaw, _ := os.ReadFile(piModels)
	if !strings.Contains(string(piSetRaw), `"defaultProvider":"other"`) || !strings.Contains(string(piModRaw), "fresh-model") {
		t.Fatalf("pi models_only mismatch:\nsettings=%s\nmodels=%s", piSetRaw, piModRaw)
	}
	ocRaw, _ := os.ReadFile(ocCfg)
	if !strings.Contains(string(ocRaw), `"model": "other/other-1"`) || !strings.Contains(string(ocRaw), "fresh-model") {
		t.Fatalf("opencode models_only mismatch:\n%s", ocRaw)
	}
}
