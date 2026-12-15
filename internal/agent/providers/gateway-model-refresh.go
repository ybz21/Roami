package agentproviders

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
)

func nativeGatewayModels(kind string, profile Profile) any {
	name := profile.ModelName
	if name == "" {
		name = profile.Model
	}
	if kind == "opencode" || kind == "mcode" {
		models := map[string]any{profile.Model: map[string]any{"name": name}}
		for _, model := range profile.Models {
			models[model.ID] = map[string]any{"name": model.Name}
		}
		return models
	}
	if len(profile.Models) == 0 {
		return []any{map[string]any{"id": profile.Model, "name": name}}
	}
	models := make([]any, 0, len(profile.Models))
	for _, model := range profile.Models {
		models = append(models, map[string]any{"id": model.ID, "name": model.Name})
	}
	return models
}

// RefreshGatewayModels updates only the installed model inventory. Native defaults and
// user-edited providers remain under the client's ownership.
func (s *Store) RefreshGatewayModels(ctx context.Context, baseURL string, models []ModelOption) error {
	var refreshErr error
	for _, kind := range []string{"pi", "opencode", "mcode"} {
		err := s.locked(func(state *catalog) error {
			if kind == "mcode" {
				if err := s.migrateLegacyMCodeLocked(ctx, state); err != nil {
					return err
				}
			}
			return s.refreshGatewayModels(ctx, state, kind, baseURL, models)
		})
		refreshErr = errors.Join(refreshErr, err)
	}
	return refreshErr
}

func (s *Store) refreshGatewayModels(ctx context.Context, state *catalog, kind, baseURL string, models []ModelOption) error {
	current := state.Kinds[kind]
	if current == nil || current.ActiveID == "" {
		return nil
	}
	for i, previous := range current.Profiles {
		if previous.ID != current.ActiveID || previous.Name != "Roami Gateway" || previous.BaseURL != baseURL ||
			digest(previous) != current.ProfileDigest || slices.Equal(previous.Models, models) {
			continue
		}
		if err := s.prepareNativeWrite(kind); err != nil {
			return err
		}
		config, err := s.readNative(ctx, kind, false)
		if err != nil || !reflect.DeepEqual(current.Paths, configPaths(config)) || config.current(kind).Provider != providerID(previous) {
			return err
		}
		captured, err := config.capture(current.AppliedFields)
		if err != nil {
			return err
		}
		applied := digest(captured) == current.NativeDigest
		if !applied && digest(current.AppliedFields) != current.NativeDigest {
			return nil
		}
		index := slices.IndexFunc(current.AppliedFields, func(f field) bool {
			return len(f.Path) == 2 && (f.Path[0] == "providers" || f.Path[0] == "provider" || f.Path[0] == "custom_provider") && f.Path[1] == providerID(previous)
		})
		if index < 0 || digest(captured[index].Value) != digest(current.AppliedFields[index].Value) {
			return nil
		}
		var provider map[string]any
		if err := json.Unmarshal(captured[index].Value, &provider); err != nil {
			return err
		}
		if provider == nil {
			return nil
		}
		next := previous
		next.Models = models
		provider["models"] = nativeGatewayModels(kind, next)
		updated := current.AppliedFields[index]
		updated.Value = jsonValue(provider)
		after, err := config.render([]field{updated})
		if err != nil {
			return err
		}
		fields := slices.Clone(current.AppliedFields)
		fields[index] = updated
		if applied {
			captured, err = after.capture(fields)
			if err != nil {
				return err
			}
			current.NativeDigest = digest(captured)
		} else {
			// Keep an independently changed native default visible as a config change.
			current.NativeDigest = digest(fields)
		}
		current.Profiles[i] = next
		current.ProfileDigest = digest(next)
		current.AppliedFields = fields
		return s.commitNative(ctx, state, config, after)
	}
	return nil
}
