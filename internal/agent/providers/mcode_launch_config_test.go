package agentproviders

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureMCodeGatewayLaunchConfigRepairsOfficialDefaultAndAddsModel(t *testing.T) {
	root := t.TempDir()
	mcodeHome := filepath.Join(t.TempDir(), ".minimax")
	t.Setenv("MINIMAX_DATA_DIR", mcodeHome)
	t.Setenv("MINIMAX_PROFILE", "")

	store := NewStore(root)
	ctx := context.Background()

	// Save a Roami Gateway profile for mcode, then leave config.yaml on official minimax/MiniMax-M4.
	key := "gw-secret-key"
	saved, err := store.Save(ctx, "mcode", "", ProfileInput{
		Name:     "Roami Gateway",
		Protocol: "openai-completions",
		BaseURL:  "http://127.0.0.1:41155/v1",
		APIKey:   &key,
		Model:    "roami-default",
		Models:   []ModelOption{{ID: "roami-default", Name: "Roami Default"}},
	})
	if err != nil {
		t.Fatalf("save gateway profile: %v", err)
	}
	if err := os.MkdirAll(mcodeHome, 0700); err != nil {
		t.Fatal(err)
	}
	initialYAML := "permissionMode: \"off\"\ndefaultModel: minimax/MiniMax-M4\ndefaultModelVariant: thinking\n"
	cfgPath := filepath.Join(mcodeHome, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(initialYAML), 0600); err != nil {
		t.Fatal(err)
	}

	targetPool := "roami.gateway/local/node/gateway/pool/workbuddy/abc123"
	resolved, err := store.EnsureMCodeGatewayLaunchConfig(ctx, targetPool)
	if err != nil {
		t.Fatalf("EnsureMCodeGatewayLaunchConfig: %v", err)
	}
	wantProvider := "roami_" + saved.ID
	wantRef := "custom_provider:" + wantProvider + "/" + targetPool
	if resolved != wantRef {
		t.Fatalf("resolved = %q, want %q", resolved, wantRef)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	values, err := yamlDocument(raw)
	if err != nil {
		t.Fatalf("parse updated config.yaml: %v", err)
	}
	if got := textAt(values, "defaultModel"); got != wantRef {
		t.Fatalf("defaultModel = %q, want %q", got, wantRef)
	}
	if got := textAt(values, "defaultModelVariant"); got != "" {
		t.Fatalf("defaultModelVariant should be cleared, got %q", got)
	}
	if got := textAt(values, "permissionMode"); got != "off" {
		t.Fatalf("permissionMode should be preserved, got %q", got)
	}
	if got := textAt(values, "custom_provider", wantProvider, "options", "baseURL"); got != "http://127.0.0.1:41155/v1" {
		t.Fatalf("baseURL = %q", got)
	}
	if valueAt(values, []string{"custom_provider", wantProvider, "models", targetPool}) == nil {
		t.Fatalf("expected %s to be added to custom_provider.%s.models", targetPool, wantProvider)
	}
}

func TestEnsureMCodeGatewayLaunchConfigPreservesExistingCustomDefault(t *testing.T) {
	root := t.TempDir()
	mcodeHome := filepath.Join(t.TempDir(), ".minimax")
	t.Setenv("MINIMAX_DATA_DIR", mcodeHome)
	t.Setenv("MINIMAX_PROFILE", "")

	if err := os.MkdirAll(mcodeHome, 0700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(mcodeHome, "config.yaml")
	initialYAML := `defaultModel: custom_provider:roami_demo/roami-default
custom_provider:
  roami_demo:
    name: Roami Gateway
    api: openai-completions
    enabled: true
    options:
      baseURL: http://127.0.0.1:41155/v1
      apiKey: gw-key
    models:
      roami-default:
        name: Roami Default
`
	if err := os.WriteFile(cfgPath, []byte(initialYAML), 0600); err != nil {
		t.Fatal(err)
	}

	store := NewStore(root)
	target := "roami.gateway/local/node/gateway/pool/workbuddy/xyz"
	resolved, err := store.EnsureMCodeGatewayLaunchConfig(context.Background(), target)
	if err != nil {
		t.Fatalf("EnsureMCodeGatewayLaunchConfig: %v", err)
	}
	if want := "custom_provider:roami_demo/" + target; resolved != want {
		t.Fatalf("resolved = %q, want %q", resolved, want)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	values, err := yamlDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	// Existing valid custom_provider defaultModel stays intact while adding the requested model entry.
	if got := textAt(values, "defaultModel"); got != "custom_provider:roami_demo/roami-default" {
		t.Fatalf("defaultModel changed unexpectedly to %q", got)
	}
	if valueAt(values, []string{"custom_provider", "roami_demo", "models", target}) == nil {
		t.Fatalf("expected %s to be added to models", target)
	}
}

func TestEnsureMCodeGatewayLaunchConfigIgnoresExplicitOfficialModel(t *testing.T) {
	root := t.TempDir()
	mcodeHome := filepath.Join(t.TempDir(), ".minimax")
	t.Setenv("MINIMAX_DATA_DIR", mcodeHome)
	t.Setenv("MINIMAX_PROFILE", "")

	store := NewStore(root)
	resolved, err := store.EnsureMCodeGatewayLaunchConfig(context.Background(), "minimax/MiniMax-M4")
	if err != nil {
		t.Fatalf("EnsureMCodeGatewayLaunchConfig: %v", err)
	}
	if resolved != "minimax/MiniMax-M4" {
		t.Fatalf("resolved = %q, want minimax/MiniMax-M4", resolved)
	}
	if _, err := os.Stat(filepath.Join(mcodeHome, "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("should not create config.yaml for explicit official model")
	}
}

func TestEnsureMCodeGatewayLaunchConfigBorrowsGatewayFromOtherAgentPreset(t *testing.T) {
	root := t.TempDir()
	mcodeHome := filepath.Join(t.TempDir(), ".minimax")
	t.Setenv("MINIMAX_DATA_DIR", mcodeHome)
	t.Setenv("MINIMAX_PROFILE", "")

	store := NewStore(root)
	ctx := context.Background()
	key := "gw-shared-key"
	if _, err := store.Save(ctx, "claude", "", ProfileInput{
		Name:     "Roami Gateway",
		Protocol: "anthropic-messages",
		BaseURL:  "http://127.0.0.1:41155",
		APIKey:   &key,
		Model:    "roami-default",
	}); err != nil {
		t.Fatalf("save claude gateway profile: %v", err)
	}

	target := "roami.gateway/local/node/gateway/pool/workbuddy/674a46764e54f343"
	resolved, err := store.EnsureMCodeGatewayLaunchConfig(ctx, target)
	if err != nil {
		t.Fatalf("EnsureMCodeGatewayLaunchConfig: %v", err)
	}
	want := "custom_provider:roami_gateway/" + target
	if resolved != want {
		t.Fatalf("resolved = %q, want %q", resolved, want)
	}
	raw, err := os.ReadFile(filepath.Join(mcodeHome, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	values, err := yamlDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := textAt(values, "defaultModel"); got != want {
		t.Fatalf("defaultModel = %q, want %q", got, want)
	}
	if got := textAt(values, "custom_provider", "roami_gateway", "options", "baseURL"); got != "http://127.0.0.1:41155/v1" {
		t.Fatalf("baseURL = %q, want http://127.0.0.1:41155/v1", got)
	}
}
