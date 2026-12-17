package agentproviders

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ybz21/Roami/internal/agent/mcode"
)

func findMCodeGatewayProfile(state *kindState, providerKey string) *Profile {
	if state == nil {
		return nil
	}
	if providerKey != "" {
		for i := range state.Profiles {
			if "roami_"+state.Profiles[i].ID == providerKey {
				return &state.Profiles[i]
			}
		}
	}
	if state.ActiveID != "" {
		for i := range state.Profiles {
			if state.Profiles[i].ID == state.ActiveID && state.Profiles[i].Name == "Roami Gateway" {
				return &state.Profiles[i]
			}
		}
	}
	for i := range state.Profiles {
		if state.Profiles[i].Name == "Roami Gateway" {
			return &state.Profiles[i]
		}
	}
	return nil
}

func findCrossKindGatewayProfile(all *catalog) *Profile {
	if all == nil {
		return nil
	}
	for _, kind := range []string{"opencode", "pi", "codex", "claude"} {
		ks := all.Kinds[kind]
		if ks == nil {
			continue
		}
		p := findMCodeGatewayProfile(ks, "")
		if p == nil || p.BaseURL == "" || (p.APIKey == "" && p.KeyEnv == "") {
			continue
		}
		base := strings.TrimRight(p.BaseURL, "/")
		if !strings.HasSuffix(base, "/v1") {
			base += "/v1"
		}
		return &Profile{
			ID:       "gateway",
			Name:     "Roami Gateway",
			Protocol: "openai-completions",
			BaseURL:  base,
			APIKey:   p.APIKey,
			KeyEnv:   p.KeyEnv,
			Model:    "roami-default",
		}
	}
	return nil
}

func findExistingMCodeGatewayProvider(values map[string]any) (string, string) {
	rawProviders, ok := values["custom_provider"].(map[string]any)
	if !ok || len(rawProviders) == 0 {
		return "", ""
	}
	keys := make([]string, 0, len(rawProviders))
	for k := range rawProviders {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pick := func(match func(string, map[string]any) bool) (string, string) {
		for _, k := range keys {
			entry, ok := rawProviders[k].(map[string]any)
			if !ok || mcodeProviderDisabled(values, k) || textAt(values, "custom_provider", k, "options", "baseURL") == "" {
				continue
			}
			if !match(k, entry) {
				continue
			}
			firstModel := ""
			if models, ok := entry["models"].(map[string]any); ok && len(models) > 0 {
				mkeys := make([]string, 0, len(models))
				for mk := range models {
					mkeys = append(mkeys, mk)
				}
				sort.Strings(mkeys)
				firstModel = mkeys[0]
			}
			return k, firstModel
		}
		return "", ""
	}
	if k, m := pick(func(k string, _ map[string]any) bool { return strings.HasPrefix(k, "roami_") }); k != "" {
		return k, m
	}
	return pick(func(k string, entry map[string]any) bool {
		name, _ := entry["name"].(string)
		return strings.EqualFold(strings.TrimSpace(name), "Roami Gateway") || strings.EqualFold(strings.TrimSpace(k), "Roami Gateway")
	})
}

// EnsureMCodeGatewayLaunchConfig ensures that when MiniMax Code launches with a
// local gateway / custom_provider model (or has an active Roami Gateway preset),
// its config.yaml has the custom_provider entry enabled, lists the requested
// model, and sets defaultModel to a custom_provider:* reference rather than an
// official minimax/* model. MiniMax Code's TUI checks defaultModel during boot
// before applying --model, so leaving defaultModel unset or on minimax/* causes
// a blocking "Login required" screen even when --model custom_provider:... is
// passed.
func (s *Store) EnsureMCodeGatewayLaunchConfig(ctx context.Context, model string) (string, error) {
	if s == nil || s.dataRoot == "" {
		return model, nil
	}
	model = strings.TrimSpace(model)
	resolved := model
	err := s.locked(func(state *catalog) error {
		_ = s.migrateLegacyMCodeLocked(ctx, state)
		kindState := state.Kinds["mcode"]
		config, err := s.readNative(ctx, "mcode", false)
		if err != nil {
			return err
		}
		if len(config.Documents) == 0 {
			return nil
		}
		doc := config.Documents[0]
		values, err := doc.values()
		if err != nil {
			return err
		}

		currentDefault := textAt(values, "defaultModel")
		currentProvider, _ := splitMCodeModel(currentDefault)
		defaultNeedsRepair := currentProvider == "" ||
			mcodeProviderDisabled(values, currentProvider) ||
			textAt(values, "custom_provider", currentProvider, "options", "baseURL") == ""

		var targetProvider, targetModel string
		var matchedProfile *Profile

		switch {
		case strings.HasPrefix(model, "custom_provider:"):
			targetProvider, targetModel = splitMCodeModel(model)
			if targetProvider == "" || targetModel == "" {
				return nil
			}
			matchedProfile = findMCodeGatewayProfile(kindState, targetProvider)
		case model == "roami-default" || strings.HasPrefix(model, "roami.gateway/"):
			if p := findMCodeGatewayProfile(kindState, ""); p != nil {
				matchedProfile = p
				targetProvider = "roami_" + p.ID
				targetModel = model
			} else if existing, _ := findExistingMCodeGatewayProvider(values); existing != "" {
				targetProvider = existing
				targetModel = model
			} else if p := findCrossKindGatewayProfile(state); p != nil {
				matchedProfile = p
				targetProvider = "roami_" + p.ID
				targetModel = model
			} else {
				return nil
			}
		case model == "":
			if !defaultNeedsRepair {
				return nil
			}
			if kindState != nil && kindState.Mode == "custom" && kindState.ActiveID != "" {
				if p := findMCodeGatewayProfile(kindState, ""); p != nil && p.Model != "" {
					matchedProfile = p
					targetProvider = "roami_" + p.ID
					targetModel = p.Model
				}
			}
			if targetProvider == "" {
				return nil
			}
		default:
			// Explicit non-gateway model (e.g. minimax/MiniMax-M4); leave config untouched.
			return nil
		}

		hasConfiguredProvider := textAt(values, "custom_provider", targetProvider, "options", "baseURL") != ""
		if !hasConfiguredProvider && matchedProfile == nil {
			return nil
		}

		targetRef := "custom_provider:" + targetProvider + "/" + targetModel
		if model != "" {
			resolved = targetRef
		}

		var patches []field
		addPatch := func(value any, path ...string) {
			var encoded []byte
			if value != nil {
				encoded = jsonValue(value)
			}
			patches = append(patches, field{Document: "config", Path: path, Value: encoded})
		}

		if !hasConfiguredProvider && matchedProfile != nil {
			key := matchedProfile.APIKey
			if matchedProfile.KeyEnv != "" {
				key = "${" + matchedProfile.KeyEnv + "}"
			}
			models, _ := nativeGatewayModels("mcode", *matchedProfile).(map[string]any)
			if models == nil {
				models = map[string]any{}
			}
			if _, exists := models[targetModel]; !exists {
				models[targetModel] = map[string]any{"name": targetModel}
			}
			addPatch(map[string]any{
				"name":    matchedProfile.Name,
				"api":     matchedProfile.Protocol,
				"enabled": true,
				"options": map[string]any{"baseURL": matchedProfile.BaseURL, "apiKey": key},
				"models":  models,
			}, "custom_provider", targetProvider)
		} else {
			if mcodeProviderDisabled(values, targetProvider) {
				addPatch(true, "custom_provider", targetProvider, "enabled")
			}
			if valueAt(values, []string{"custom_provider", targetProvider, "models", targetModel}) == nil {
				addPatch(map[string]any{"name": targetModel}, "custom_provider", targetProvider, "models", targetModel)
			}
		}

		if defaultNeedsRepair {
			addPatch(targetRef, "defaultModel")
			addPatch(nil, "defaultModelVariant")
			addPatch(nil, "defaultModelThinking")
			addPatch(nil, "defaultModelContextWindow")
		}

		if len(patches) == 0 {
			return nil
		}
		if err := s.prepareNativeWrite("mcode"); err != nil {
			return err
		}
		after, err := config.render(patches)
		if err != nil {
			return err
		}
		afterDoc := after.Documents[0]
		return mcode.WriteProfileConfig(filepath.Dir(afterDoc.Path), afterDoc.Data, afterDoc.Exists)
	})
	if err != nil {
		return model, err
	}
	return resolved, nil
}
