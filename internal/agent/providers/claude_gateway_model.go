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

func NativeModelID(kind, model string, view View) string {
	if kind != "claude" || model == "" {
		return model
	}
	for _, profile := range view.Profiles {
		if profile.ID == view.ActiveID && profile.Name == "Roami Gateway" && profile.BaseURL == view.Current.BaseURL {
			return ClaudeGatewayModelID(model)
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
