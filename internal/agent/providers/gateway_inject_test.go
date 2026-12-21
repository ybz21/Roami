package agentproviders

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayInjectDefaultScriptsPreviewAndApplyAllAgents(t *testing.T) {
	ctx := context.Background()
	const secretKey = "roami-secret-test-key-9876543210"
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+secretKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": "roami-default", "name": "Roami Default"},
				{"id": "roami.gateway/demo/deepseek-v4", "name": "DeepSeek V4"},
			},
		})
	}))
	defer gateway.Close()

	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	t.Setenv("MINIMAX_DATA_DIR", "")

	// Seed existing user settings to verify the built-in inject scripts preserve them.
	if err := writePrivate(filepath.Join(home, ".minimax", "config.yaml"), []byte("logLevel: info\npermissionMode: off\ndefaultModelVariant: stale-variant\n")); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(home, ".claude", "settings.json"), []byte("{\"theme\":\"dark\"}\n")); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(home, ".codex", "config.toml"), []byte("# user comment\napproval_policy = \"never\"\n")); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(home, ".config", "opencode", "opencode.json"), []byte("{\"theme\":\"dark\"}\n")); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(home, ".pi", "agent", "settings.json"), []byte("{\"theme\":\"dark\"}\n")); err != nil {
		t.Fatal(err)
	}

	store := NewStore(data)

	cases := []struct {
		kind        string
		protocol    string
		baseURL     string
		expectDisk  string
		mustContain []string
		mustKeep    []string
	}{
		{
			kind: "claude", protocol: "anthropic-messages", baseURL: gateway.URL,
			expectDisk:  filepath.Join(home, ".claude", "settings.json"),
			mustContain: []string{`"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "1"`, `"ANTHROPIC_BASE_URL"`, `"availableModels"`},
			mustKeep:    []string{`"theme": "dark"`},
		},
		{
			kind: "codex", protocol: "openai-responses", baseURL: gateway.URL + "/v1",
			expectDisk:  filepath.Join(home, ".codex", "config.toml"),
			mustContain: []string{`model_provider = "roami_test"`, `model_catalog_url = "` + gateway.URL + `/v1/models"`},
			mustKeep:    []string{`# user comment`, `approval_policy = "never"`},
		},
		{
			kind: "opencode", protocol: "openai-completions", baseURL: gateway.URL + "/v1",
			expectDisk:  filepath.Join(home, ".config", "opencode", "opencode.json"),
			mustContain: []string{`"roami_test"`, `"roami.gateway/demo/deepseek-v4"`},
			mustKeep:    []string{`"theme": "dark"`},
		},
		{
			kind: "pi", protocol: "openai-completions", baseURL: gateway.URL + "/v1",
			expectDisk:  filepath.Join(home, ".pi", "agent", "models.json"),
			mustContain: []string{`"roami_test"`, `"roami.gateway/demo/deepseek-v4"`},
			mustKeep:    nil,
		},
		{
			kind: "mcode", protocol: "openai-completions", baseURL: gateway.URL + "/v1",
			expectDisk:  filepath.Join(home, ".minimax", "config.yaml"),
			mustContain: []string{`defaultModel: "custom_provider:roami_test/roami.gateway/demo/deepseek-v4"`, `roami.gateway/demo/deepseek-v4`},
			mustKeep:    []string{`permissionMode: off`, `logLevel: info`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			env := GatewayInjectEnv{
				Origin:        gateway.URL,
				BaseURL:       tc.baseURL,
				ModelsURL:     gateway.URL + "/v1/models",
				APIKey:        secretKey,
				ProviderID:    "roami_test",
				DefaultModel:  "roami.gateway/demo/deepseek-v4",
				Protocol:      tc.protocol,
				AuthMode:      "api-key",
				OpenCodeMajor: 2,
			}

			beforeRaw, _ := os.ReadFile(tc.expectDisk)

			// Preview must report diff, redact secret key, and NOT write to disk.
			preview, err := store.RunGatewayInject(ctx, tc.kind, env, GatewayInjectRunRequest{DryRun: true})
			if err != nil {
				t.Fatalf("preview(%s): %v", tc.kind, err)
			}
			if preview.ErrorCode != "" || preview.Applied || !preview.Changed {
				t.Fatalf("unexpected preview result for %s: %+v", tc.kind, preview)
			}
			if strings.Contains(preview.Stdout+preview.Stderr, secretKey) {
				t.Fatalf("preview leaked secret key in logs")
			}
			for _, f := range preview.Files {
				if strings.Contains(f.Diff, secretKey) {
					t.Fatalf("preview diff leaked secret key for %s", tc.kind)
				}
			}
			stillBefore, _ := os.ReadFile(tc.expectDisk)
			if string(stillBefore) != string(beforeRaw) {
				t.Fatalf("dry-run preview modified disk file %s", tc.expectDisk)
			}

			// Run must commit valid merged config and preserve existing user settings.
			applied, err := store.RunGatewayInject(ctx, tc.kind, env, GatewayInjectRunRequest{DryRun: false})
			if err != nil {
				t.Fatalf("run(%s): %v", tc.kind, err)
			}
			if applied.ErrorCode != "" || !applied.Applied || !applied.Changed {
				t.Fatalf("unexpected run result for %s: %+v", tc.kind, applied)
			}
			afterRaw, err := os.ReadFile(tc.expectDisk)
			if err != nil {
				t.Fatalf("read disk %s: %v", tc.expectDisk, err)
			}
			afterText := string(afterRaw)
			for _, want := range tc.mustContain {
				if !strings.Contains(afterText, want) {
					t.Fatalf("%s missing %q in:\n%s", tc.kind, want, afterText)
				}
			}
			for _, keep := range tc.mustKeep {
				if !strings.Contains(afterText, keep) {
					t.Fatalf("%s lost existing setting %q in:\n%s", tc.kind, keep, afterText)
				}
			}
			if tc.kind == "mcode" && strings.Contains(afterText, "defaultModelVariant") {
				t.Fatalf("mcode should have cleared stale defaultModelVariant:\n%s", afterText)
			}

			// Re-running with unchanged models should report changed=false, applied=false.
			second, err := store.RunGatewayInject(ctx, tc.kind, env, GatewayInjectRunRequest{DryRun: false})
			if err != nil {
				t.Fatalf("second run(%s): %v", tc.kind, err)
			}
			if second.ErrorCode != "" || second.Changed || second.Applied {
				t.Fatalf("expected idempotent second run for %s, got %+v", tc.kind, second)
			}
		})
	}
}

func TestGatewayInjectCustomScriptValidationAndReset(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	data := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	cfgPath := filepath.Join(home, ".claude", "settings.json")
	if err := writePrivate(cfgPath, []byte("{\"original\": true}\n")); err != nil {
		t.Fatal(err)
	}
	store := NewStore(data)

	initial, err := store.GatewayInject(ctx, "claude")
	if err != nil || !initial.IsDefault || !initial.Enabled || !initial.AutoSync || !initial.AutoOnLaunch {
		t.Fatalf("unexpected initial view: %+v, %v", initial, err)
	}

	// Custom script producing invalid JSON must be rejected without touching real file.
	brokenScript := "#!/usr/bin/env bash\nprintf '{invalid-json' > \"$ROAMI_AGENT_CONFIG_PATH\"\n"
	saved, err := store.SaveGatewayInject(ctx, "claude", GatewayInjectUpdate{Script: &brokenScript})
	if err != nil || saved.IsDefault {
		t.Fatalf("save custom script failed: %+v, %v", saved, err)
	}
	res, err := store.RunGatewayInject(ctx, "claude", GatewayInjectEnv{Origin: "http://127.0.0.1:1"}, GatewayInjectRunRequest{DryRun: false})
	if err != nil {
		t.Fatalf("unexpected hard error: %v", err)
	}
	if res.ErrorCode != "AGENT_CONFIG_INVALID" || res.Applied {
		t.Fatalf("expected AGENT_CONFIG_INVALID without apply, got %+v", res)
	}
	diskRaw, _ := os.ReadFile(cfgPath)
	if string(diskRaw) != "{\"original\": true}\n" {
		t.Fatalf("disk file was corrupted: %q", diskRaw)
	}

	// Non-zero exit script reports GATEWAY_INJECT_FAILED and redacts secret in stderr.
	failScript := "#!/usr/bin/env bash\necho \"boom $ROAMI_GATEWAY_API_KEY\" >&2\nexit 7\n"
	failRes, err := store.RunGatewayInject(ctx, "claude", GatewayInjectEnv{APIKey: "top-secret-key"}, GatewayInjectRunRequest{ScriptOverride: failScript, DryRun: true})
	if err != nil {
		t.Fatalf("unexpected hard error: %v", err)
	}
	if failRes.ErrorCode != "GATEWAY_INJECT_FAILED" || failRes.ExitCode != 7 || strings.Contains(failRes.Stderr, "top-secret-key") || !strings.Contains(failRes.Stderr, "[REDACTED]") {
		t.Fatalf("unexpected fail result: %+v", failRes)
	}

	// Reset restores built-in default script.
	autoOff := false
	resetView, err := store.SaveGatewayInject(ctx, "claude", GatewayInjectUpdate{Reset: true, AutoOnLaunch: &autoOff})
	if err != nil || !resetView.IsDefault || resetView.AutoOnLaunch {
		t.Fatalf("reset view mismatch: %+v, %v", resetView, err)
	}
}

func TestGatewayInjectMCodeUpdatesQuotedAndSpacedProviderInPlace(t *testing.T) {
	ctx := context.Background()
	const secretKey = "roami-secret-mcode-spaced"
	models := []map[string]any{
		{"id": "roami-default", "name": "Roami Default"},
		{"id": "roami.gateway/demo/old-model", "name": "Old Model"},
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": models})
	}))
	defer gateway.Close()

	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")

	cfgPath := filepath.Join(home, ".minimax", "config.yaml")
	initial := strings.Join([]string{
		`defaultModel: "custom_provider:Roami Gateway/roami.gateway/demo/old-model"`,
		`logLevel: info`,
		`permissionMode: "off"`,
		`custom_provider:`,
		`  roami_existing:`,
		`    name: Other Gateway`,
		`    api: openai-completions`,
		`    enabled: true`,
		`    options:`,
		`      baseURL: http://127.0.0.1:19999/v1`,
		`      apiKey: other-key`,
		`    models:`,
		`      keep-me:`,
		`        name: Keep Me`,
		`  "Roami Gateway":`,
		`    name: Roami Gateway`,
		`    api: openai-completions`,
		`    enabled: true`,
		`    options:`,
		`      baseURL: "` + gateway.URL + `/v1"`,
		`      apiKey: old-key`,
		`    models:`,
		`      roami.gateway/demo/old-model:`,
		`        name: Old Model`,
		`defaultModelVariant: ""`,
		"",
	}, "\n")
	if err := writePrivate(cfgPath, []byte(initial)); err != nil {
		t.Fatal(err)
	}

	// Simulate adding a new model (including a numeric/colon model ID) on the gateway.
	models = append(models,
		map[string]any{"id": "roami.gateway/demo/new-model:free", "name": "New Model"},
		map[string]any{"id": "12345", "name": "Numeric Model"},
	)

	store := NewStore(data)
	env := GatewayInjectEnv{
		Origin:       gateway.URL,
		BaseURL:      gateway.URL + "/v1",
		ModelsURL:    gateway.URL + "/v1/models",
		APIKey:       secretKey,
		ProviderID:   "Roami Gateway",
		DefaultModel: "roami.gateway/demo/old-model",
		Protocol:     "openai-completions",
		AuthMode:     "api-key",
	}

	res, err := store.RunGatewayInject(ctx, "mcode", env, GatewayInjectRunRequest{DryRun: false, Trigger: "gateway_refresh"})
	if err != nil {
		t.Fatalf("RunGatewayInject: %v", err)
	}
	if res.ErrorCode != "" || !res.Applied || !res.Changed {
		t.Fatalf("expected clean in-place update without duplicate key error, got %+v", res)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	values, err := yamlDocument(raw)
	if err != nil {
		t.Fatalf("updated config.yaml is not valid YAML: %v\n%s", err, raw)
	}
	if got := textAt(values, "custom_provider", "Roami Gateway", "models", "roami.gateway/demo/new-model:free", "name"); got != "New Model" {
		t.Fatalf("missing newly added gateway model in Roami Gateway provider, got %q\n%s", got, raw)
	}
	if got := textAt(values, "custom_provider", "Roami Gateway", "models", "12345", "name"); got != "Numeric Model" {
		t.Fatalf("missing numeric model key, got %q\n%s", got, raw)
	}
	if got := textAt(values, "custom_provider", "roami_existing", "models", "keep-me", "name"); got != "Keep Me" {
		t.Fatalf("unrelated custom_provider entry was clobbered: %q\n%s", got, raw)
	}
	if strings.Contains(string(raw), "defaultModelVariant") {
		t.Fatalf("stale defaultModelVariant should be removed:\n%s", raw)
	}

	// Second run with the same catalog must be idempotent.
	second, err := store.RunGatewayInject(ctx, "mcode", env, GatewayInjectRunRequest{DryRun: false, Trigger: "pre_launch"})
	if err != nil {
		t.Fatalf("second RunGatewayInject: %v", err)
	}
	if second.ErrorCode != "" || second.Changed || second.Applied {
		t.Fatalf("expected idempotent second run, got %+v", second)
	}
}
