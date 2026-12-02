package agentproviders

import "strings"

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
