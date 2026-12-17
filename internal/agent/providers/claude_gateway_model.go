package agentproviders

import (
	"bytes"
	"slices"
	"strings"
)

// Claude discovers gateway models only when their IDs contain its provider name.
func ClaudeGatewayModelID(model string) string {
	if model == "" || strings.HasPrefix(model, "roami-claude/") {
		return model
	}
	return "roami-claude/" + model
}

func activeRoamiGatewayProfile(view View) (ProfileSummary, bool) {
	curBase := strings.TrimRight(view.Current.BaseURL, "/")
	for _, profile := range view.Profiles {
		if profile.ID == view.ActiveID && profile.Name == "Roami Gateway" && strings.TrimRight(profile.BaseURL, "/") == curBase {
			return profile, true
		}
	}
	if curBase != "" {
		for _, profile := range view.Profiles {
			if profile.Name == "Roami Gateway" && strings.TrimRight(profile.BaseURL, "/") == curBase {
				return profile, true
			}
		}
	}
	return ProfileSummary{}, false
}

func profileContainsModel(profile ProfileSummary, model string) bool {
	if profile.Model == model {
		return true
	}
	for _, entry := range profile.Models {
		if entry.ID == model {
			return true
		}
	}
	return false
}

// HasActiveRoamiGateway reports whether kind currently routes through a Roami Gateway profile.
func HasActiveRoamiGateway(kind string, view View) bool {
	if kind == "claude" {
		for _, profile := range view.Profiles {
			if profile.ID == view.ActiveID && profile.Name == "Roami Gateway" && profile.BaseURL == view.Current.BaseURL {
				return true
			}
		}
		return false
	}
	_, ok := activeRoamiGatewayProfile(view)
	return ok
}

func NativeModelID(kind, model string, view View) string {
	if model == "" {
		return model
	}
	switch kind {
	case "claude":
		if HasActiveRoamiGateway("claude", view) {
			return ClaudeGatewayModelID(model)
		}
	case "mcode":
		if strings.HasPrefix(model, "custom_provider:") {
			return model
		}
		if profile, ok := activeRoamiGatewayProfile(view); ok &&
			(model == "roami-default" || strings.HasPrefix(model, "roami.gateway/") || profileContainsModel(profile, model)) {
			return "custom_provider:roami_" + profile.ID + "/" + model
		}
	case "opencode":
		if profile, ok := activeRoamiGatewayProfile(view); ok {
			prefix := "roami_" + profile.ID + "/"
			if strings.HasPrefix(model, prefix) {
				return model
			}
			if model == "roami-default" || strings.HasPrefix(model, "roami.gateway/") || profileContainsModel(profile, model) {
				return prefix + model
			}
		}
	}
	return model
}

func claudeGatewayAllowlist(fields []field) *field {
	for i := range fields {
		if fields[i].Document == "settings" && len(fields[i].Path) == 1 && fields[i].Path[0] == "availableModels" {
			return &fields[i]
		}
	}
	return nil
}

func claudeGatewaySettings(state *kindState, config nativeConfig, fields []field) ([]field, error) {
	original := claudeGatewayAllowlist(state.Original)
	if next := claudeGatewayAllowlist(fields); next != nil {
		if original == nil {
			captured, err := config.capture([]field{*next})
			if err != nil {
				return nil, err
			}
			state.Original = append(state.Original, captured...)
		}
		return fields, nil
	}
	if previous := claudeGatewayAllowlist(state.AppliedFields); previous != nil && original != nil {
		actual, err := config.capture([]field{*previous})
		if err != nil {
			return nil, err
		}
		if digest(actual[0].Value) == digest(previous.Value) {
			// Restore only a setting Roami still owns when leaving gateway mode.
			fields = append(fields, *original)
		}
	}
	return fields, nil
}

func applyClaudeCompactWindow(state *kindState, config nativeConfig, profile *Profile, fields []field) ([]field, error) {
	settings, err := config.Documents[0].values()
	if err != nil {
		return nil, err
	}
	previous := state.ClaudeManagedWindow
	state.ClaudeManagedWindow = nil
	if previous != nil && !bytes.Equal(valueAt(settings, previous.Path), previous.Value) {
		previous = nil
	}

	if profile != nil && profile.Name == "Roami Gateway" && ClaudeGatewayModelID(profile.Model) == profile.Model && profile.ClaudeAutoCompactWindow != nil && *profile.ClaudeAutoCompactWindow >= 100000 {
		path := []string{"modelSettings", profile.Model, "autoCompactWindow"}
		if previous != nil && slices.Equal(previous.Path, path) {
			previous = nil
		} else if valueAt(settings, path) != nil {
			// Claude's /autocompact setting belongs to the user.
			path = nil
		}
		if path != nil {
			next := field{Document: "settings", Path: path, Value: jsonValue(min(*profile.ClaudeAutoCompactWindow, 1000000))}
			state.ClaudeManagedWindow = &next
			fields = append(fields, next)
		}
	}
	if previous != nil {
		fields = append(fields, field{Document: previous.Document, Path: previous.Path})
	}
	return fields, nil
}
