package agentproviders

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMCodeYAMLValidationAndPatching(t *testing.T) {
	for name, input := range map[string]string{
		"root sequence":  "- defaultModel",
		"root scalar":    "null",
		"duplicate root": "defaultModel: first\n'defaultModel': second\n",
		"duplicate nested": "custom_provider:\n  existing:\n    options:\n" +
			"      baseURL: x\n      baseURL: y\n",
		"duplicate in sequence": "memory:\n  - enabled: true\n    enabled: false\n",
		"malformed":             "defaultModel: [",
		"anchor":                "memory: &config {enabled: true}\n",
		"alias":                 "memory: *config\n",
		"merge":                 "memory: {<<: {enabled: true}}\n",
		"extra document":        "defaultModel: first\n---\ndefaultModel: second\n",
		"oversized":             strings.Repeat(" ", maxFileSize+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := yamlDocument([]byte(input)); err != errInvalidYAMLConfig {
				t.Fatalf("invalid YAML was accepted: %v", err)
			}
			if _, err := patchYAML([]byte(input), []string{"defaultModel"}, jsonValue("next")); err != errInvalidYAMLConfig {
				t.Fatalf("invalid YAML was patched: %v", err)
			}
		})
	}
	data := []byte("# keep this comment\nmemory: {enabled: true}\n")
	path := []string{"custom_provider", "fixture", "models", "001", "name"}
	patched, err := patchYAML(data, path, jsonValue("Model 001"))
	if err != nil {
		t.Fatal(err)
	}
	values, err := yamlDocument(patched)
	if err != nil || textAt(values, path...) != "Model 001" || !bytes.Contains(patched, []byte("# keep this comment")) ||
		!bytes.Contains(patched, []byte("memory: {enabled: true}")) {
		t.Fatalf("patch lost settings or structure: %s, %v", patched, err)
	}
	patched, err = patchYAML(patched, path[:2], nil)
	if err != nil {
		t.Fatal(err)
	}
	values, err = yamlDocument(patched)
	if err != nil || valueAt(values, path[:2]) != nil {
		t.Fatalf("provider was not removed: %s, %v", patched, err)
	}
}

func TestMCodeProfileLifecycle(t *testing.T) {
	for _, protocol := range []string{"openai-completions", "openai-responses", "anthropic-messages"} {
		for _, credential := range []string{"literal", "env"} {
			t.Run(protocol+"/"+credential, func(t *testing.T) {
				testMCodeProfileLifecycle(t, protocol, credential == "env")
			})
		}
	}
}

func testMCodeProfileLifecycle(t *testing.T, protocol string, useEnv bool) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	home := t.TempDir()
	store := NewStore(root)
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")
	path := filepath.Join(home, ".minimax", "config.yaml")
	const original = `# existing config
defaultModel: custom_provider:existing/old/model
logLevel: debug
memory: {enabled: false}
dataContribution: false
custom_provider:
  existing:
    name: Existing
    api: openai-completions
    options: {baseURL: 'https://existing.example/v1', apiKey: 'existing-key'}
    models: {old/model: {name: Original}}
  disabled:
    enabled: false
    options: {baseURL: 'https://disabled.example', apiKey: 'ignored'}
  oauth:
    kind: oauth
    options: {baseURL: 'https://oauth.example', apiKey: 'ignored'}
  oauth_option:
    options: {baseURL: 'https://oauth-option.example', apiKey: 'ignored', authMode: oauth}
  unsupported:
    api: other
    options: {baseURL: 'https://unsupported.example', apiKey: 'ignored'}
`
	if err := writePrivate(path, []byte(original)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	initial, err := store.View(ctx, "mcode")
	if err != nil || initial.Mode != "custom" || initial.Current != (CurrentModel{Provider: "existing", Model: "old/model", BaseURL: "https://existing.example/v1"}) ||
		!reflect.DeepEqual(initial.ConfigPaths, []string{path}) {
		t.Fatalf("invalid initial view: %+v, %v", initial, err)
	}

	input := modelInput("mcode")
	input.Protocol = protocol
	input.Model = "fixture/path/model"
	secret := *input.APIKey
	expectedKey := secret
	if useEnv {
		input.APIKey, input.KeyEnv = nil, "MCODE_TEST_KEY"
		expectedKey = "${" + input.KeyEnv + "}"
		t.Setenv(input.KeyEnv, secret)
	}
	profile, err := store.Save(ctx, "mcode", "", input)
	if err != nil {
		t.Fatal(err)
	}
	input.ModelName = "Model title"
	if !useEnv {
		input.APIKey = nil
	}
	if _, err := store.Save(ctx, "mcode", profile.ID, input); err != nil {
		t.Fatal(err)
	}
	view, err := store.Apply(ctx, "mcode", profile.ID, initial.Revision)
	if err != nil || view.Current.Model != input.Model || view.ActiveID != profile.ID || !view.Profiles[0].Applied || view.Mode != "custom" {
		t.Fatalf("apply: %+v, %v", view, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("native config was not written with mode 0600: %v, %v", info, err)
	}
	values, err := yamlDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	provider := "roami_" + profile.ID
	if textAt(values, "defaultModel") != "custom_provider:"+provider+"/"+input.Model ||
		textAt(values, "custom_provider", provider, "options", "apiKey") != expectedKey ||
		textAt(values, "custom_provider", provider, "api") != protocol ||
		textAt(values, "custom_provider", provider, "models", input.Model, "name") != input.ModelName {
		t.Fatal("native provider does not match saved configuration")
	}
	sources, err := store.LocalSources(ctx, "mcode")
	if err != nil || len(sources) != 4 {
		t.Fatalf("unexpected local source count: %d, %v", len(sources), err)
	}
	var found bool
	for _, source := range sources {
		p := source.Profile
		if p.BaseURL == input.BaseURL {
			found = true
			if source.Unavailable || p.APIKey != secret || p.Protocol != protocol || p.Model != input.Model {
				t.Fatal("local source lost model or credential")
			}
		}
		if p.BaseURL == "https://unsupported.example" && !source.Unavailable {
			t.Fatal("unsupported protocol can be imported")
		}
	}
	if !found {
		t.Fatal("missing local provider")
	}
	if err := store.Delete(ctx, "mcode", profile.ID); err == nil || err.Error() != "MODEL_PROFILE_ACTIVE" {
		t.Fatalf("active profile deletion: %v", err)
	}
	official, err := store.UseOfficial(ctx, "mcode", view.Revision)
	if err != nil || official.Mode != "official" || official.Current.Model != "" || official.ActiveID != "" {
		t.Fatalf("switch to official: %+v, %v", official, err)
	}
	restored, err := store.Restore(ctx, "mcode", official.Revision)
	if err != nil || initial.Current != restored.Current || restored.Mode != "custom" {
		t.Fatalf("restore: %+v, %v", restored, err)
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	values, err = yamlDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := yamlDocument([]byte(original))
	for _, key := range []string{"defaultModel", "memory", "logLevel", "dataContribution"} {
		if !reflect.DeepEqual(values[key], before[key]) {
			t.Fatalf("restore changed %s", key)
		}
	}
	if !bytes.Equal(valueAt(values, []string{"custom_provider", "existing"}), valueAt(before, []string{"custom_provider", "existing"})) ||
		!bytes.Contains(raw, []byte("# existing config")) {
		t.Fatal("unrelated provider or comment was lost")
	}
	if err := store.Delete(ctx, "mcode", profile.ID); err != nil {
		t.Fatal(err)
	}
	final, err := store.View(ctx, "mcode")
	if err != nil || len(final.Profiles) != 0 || bytes.Contains(jsonValue(view), []byte(secret)) {
		t.Fatal("profile remained or leaked its credential")
	}
}

func TestMCodeApplyKeepsCommentOnlyConfigHeader(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")
	store := NewStore(t.TempDir())
	path, err := store.mcodeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	const header = "\uFEFF# First comment\n\n# Second comment\n"
	if err := writePrivate(path, []byte(header)); err != nil {
		t.Fatal(err)
	}
	initial, err := store.View(ctx, "mcode")
	if err != nil {
		t.Fatal(err)
	}
	input := modelInput("mcode")
	profile, err := store.Save(ctx, "mcode", "", input)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := store.Apply(ctx, "mcode", profile.ID, initial.Revision)
	if err != nil || applied.Current.Model != input.Model {
		t.Fatalf("apply: %+v, %v", applied, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(raw, []byte(strings.TrimPrefix(header, "\uFEFF"))) {
		t.Fatalf("comment header missing: %s (%v)", raw, err)
	}
}
