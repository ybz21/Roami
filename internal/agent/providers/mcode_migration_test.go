package agentproviders

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMCodeLegacyScopedPresetMigratesToGlobalConfig(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	data := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")

	globalPath := filepath.Join(home, ".minimax", "config.yaml")
	const initialGlobal = "logLevel: info\ndefaultModel: minimax/MiniMax-M3.1-Flash\ndefaultModelVariant: thinking\ndefaultModelThinking:\n  effort: high\ndefaultModelContextWindow: 512000\n"
	if err := writePrivate(globalPath, []byte(initialGlobal)); err != nil {
		t.Fatal(err)
	}

	store := NewStore(data)
	input := modelInput("mcode")
	input.Name = "Roami Gateway"
	input.Model = "roami.gateway/local/node/source/demo/model"
	profile, err := store.Save(ctx, "mcode", "", input)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a pre-#1405 persisted state whose active preset pointed to <data>/agents/mcode/config.yaml.
	legacyPath := filepath.Join(data, "agents", "mcode", "config.yaml")
	if err := store.locked(func(state *catalog) error {
		cur := stateFor(state, "mcode")
		cur.Mode = "custom"
		cur.ActiveID = profile.ID
		cur.Paths = []string{legacyPath}
		cur.ProfileDigest = digest(cur.Profiles[0])
		return store.save(state)
	}); err != nil {
		t.Fatal(err)
	}

	// View (and MigrateLegacyMCode) should automatically migrate the active preset into ~/.minimax/config.yaml.
	view, err := store.View(ctx, "mcode")
	if err != nil {
		t.Fatalf("View after legacy state: %v", err)
	}
	if view.Mode != "custom" || view.ActiveID != profile.ID || view.Changed || view.Current.Model != input.Model || !reflect.DeepEqual(view.ConfigPaths, []string{globalPath}) {
		t.Fatalf("unexpected migrated view: %+v", view)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	values, err := yamlDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	provider := "roami_" + profile.ID
	if got := textAt(values, "defaultModel"); got != "custom_provider:"+provider+"/"+input.Model {
		t.Fatalf("defaultModel = %q, want custom_provider:%s/%s", got, provider, input.Model)
	}
	for _, stale := range []string{"defaultModelVariant", "defaultModelThinking", "defaultModelContextWindow"} {
		if _, exists := values[stale]; exists {
			t.Fatalf("stale modifier %s was not cleared during migration", stale)
		}
	}
	if textAt(values, "logLevel") != "info" {
		t.Fatalf("unrelated logLevel lost: %s", raw)
	}

	// Restoring should return the original MiniMax model and modifiers.
	restored, err := store.Restore(ctx, "mcode", view.Revision)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if restored.Mode != "official" || restored.Current.Model != "minimax/MiniMax-M3.1-Flash" {
		t.Fatalf("unexpected restored view: %+v", restored)
	}
	raw, err = os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	values, err = yamlDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	if textAt(values, "defaultModelVariant") != "thinking" {
		t.Fatalf("defaultModelVariant was not restored: %s", raw)
	}
}

func TestMCodeLegacyMigrationPreservesManualGlobalCustomProvider(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	data := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")

	globalPath := filepath.Join(home, ".minimax", "config.yaml")
	const manualCustom = "defaultModel: custom_provider:user_custom/demo\ncustom_provider:\n  user_custom:\n    name: User Custom\n    api: openai-completions\n    enabled: true\n    options:\n      baseURL: https://custom.example/v1\n      apiKey: secret\n"
	if err := writePrivate(globalPath, []byte(manualCustom)); err != nil {
		t.Fatal(err)
	}

	store := NewStore(data)
	profile, err := store.Save(ctx, "mcode", "", modelInput("mcode"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.locked(func(state *catalog) error {
		cur := stateFor(state, "mcode")
		cur.Mode = "custom"
		cur.ActiveID = profile.ID
		cur.Paths = []string{filepath.Join(data, "agents", "mcode", "config.yaml")}
		cur.ProfileDigest = digest(cur.Profiles[0])
		return store.save(state)
	}); err != nil {
		t.Fatal(err)
	}

	if err := store.MigrateLegacyMCode(ctx); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != manualCustom {
		t.Fatalf("migration overwrote manual global custom provider:\n%s", raw)
	}
}

func TestMCodeDisabledCustomProviderCountsAsOfficial(t *testing.T) {
	doc := document{
		Name:   "config",
		IsYAML: true,
		Data:   []byte("defaultModel: custom_provider:disabled_p/demo\ncustom_provider:\n  disabled_p:\n    enabled: false\n    options:\n      baseURL: https://disabled.example/v1\n"),
	}
	if mode := (nativeConfig{Documents: []document{doc}}).connectionMode("mcode"); mode != "official" {
		raw, _ := json.Marshal(mode)
		t.Fatalf("disabled custom provider reported mode %s, want official", raw)
	}
}
