package agentproviders

import (
	"context"
	"net"
	"net/url"

	agentinventory "github.com/ybz21/Roami/internal/agent/inventory"
)

type QuotaObservation struct {
	Preset     string
	Connection agentinventory.QuotaConnection
}

func (s *Store) QuotaConnections(ctx context.Context, kinds []string) map[string]QuotaObservation {
	result := make(map[string]QuotaObservation, len(kinds))
	_ = s.locked(func(catalog *catalog) error {
		for _, kind := range kinds {
			if kind == "mcode" {
				_ = s.migrateLegacyMCodeLocked(ctx, catalog)
			}
			config, err := s.readNative(ctx, kind, false)
			if err != nil {
				result[kind] = QuotaObservation{Connection: agentinventory.QuotaConnection{Custom: true}}
				continue
			}
			current := config.current(kind)
			connection := agentinventory.QuotaConnection{Provider: current.Provider, BaseURL: current.BaseURL, Custom: config.connectionMode(kind) == "custom"}
			connection.Key, _ = sourceSecret(config.quotaKey(kind, current.Provider))
			observation := QuotaObservation{Connection: connection}
			state := stateFor(catalog, kind)
			if state.ActiveID != "" {
				view, err := makeView(kind, state, config)
				if err == nil && view.ActiveID != "" {
					for _, profile := range view.Profiles {
						if profile.ID == view.ActiveID {
							observation.Preset = profile.Name
							observation.Connection.Gateway = profile.Name == "Roami Gateway" && profile.BaseURL == current.BaseURL && quotaGatewayIsLocal(current.BaseURL)
							break
						}
					}
				}
			}
			result[kind] = observation
		}
		return nil
	})
	return result
}

func quotaGatewayIsLocal(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil || u.Port() == "" {
		return false
	}
	host := u.Hostname()
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

func (config nativeConfig) quotaKey(kind, provider string) string {
	for _, doc := range config.Documents {
		values, _ := doc.values()
		switch kind {
		case "claude":
			if textAt(values, "apiKeyHelper") != "" {
				return ""
			}
			if token := textAt(values, "env", "ANTHROPIC_AUTH_TOKEN"); token != "" {
				return token
			}
			return textAt(values, "env", "ANTHROPIC_API_KEY")
		case "codex":
			if env := textAt(values, "model_providers", provider, "env_key"); env != "" {
				return "{env:" + env + "}"
			}
			return textAt(values, "model_providers", provider, "experimental_bearer_token")
		case "opencode":
			if key := textAt(values, "providers", provider, "settings", "apiKey"); key != "" {
				return key
			}
			return textAt(values, "provider", provider, "options", "apiKey")
		case "mcode":
			return textAt(values, "custom_provider", provider, "options", "apiKey")
		case "pi":
			if doc.Name == "models" {
				return textAt(values, "providers", provider, "apiKey")
			}
		}
	}
	return ""
}
