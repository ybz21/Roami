package sdkapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"gopkg.in/yaml.v3"
)

const maxAgentModelConfigBytes = 1 << 20

var errModelNotConfigured = errors.New("MODEL_NOT_CONFIGURED")

// AgentModelOption describes a configured model exposed safely to SDK clients (never contains credentials).
type AgentModelOption struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Provider string `json:"provider,omitempty"`
}

func modelSwitchModeFor(kind string) string {
	switch normalizeAgentKind(kind) {
	case "claude", "codex":
		return "slash_command"
	default:
		return "restart"
	}
}

func friendlyModelLabel(modelKey, configuredName string) string {
	name := strings.TrimSpace(configuredName)
	key := strings.TrimSpace(modelKey)
	if name != "" && !strings.Contains(name, "roami.gateway/") && len(name) <= 64 {
		return name
	}
	if key == "" {
		return name
	}
	// Strip custom_provider:<provider>/ prefix if passed directly.
	if rest, ok := strings.CutPrefix(key, "custom_provider:"); ok {
		if _, after, found := strings.Cut(rest, "/"); found && after != "" {
			key = after
		}
	}
	// For gateway route IDs like roami.gateway/local/.../source/guiji/deepseek-ai/DeepSeek-V4.1-Flash,
	// display the concise trailing model name while preserving the full canonical ID.
	if strings.Contains(key, "/") {
		parts := strings.Split(key, "/")
		last := strings.TrimSpace(parts[len(parts)-1])
		if last != "" && last != "auto" && last != "free" {
			return last
		}
		if len(parts) >= 2 {
			prev := strings.TrimSpace(parts[len(parts)-2])
			if prev != "" && last != "" {
				return prev + "/" + last
			}
		}
	}
	return key
}

func readBoundedFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxAgentModelConfigBytes {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(path)
}

func mcodeConfigPaths(dataDir string) []string {
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		cleaned := filepath.Clean(p)
		if !seen[cleaned] {
			seen[cleaned] = true
			paths = append(paths, cleaned)
		}
	}
	if profile := agentlifecycle.MCodeProfile(dataDir); profile != "" {
		add(filepath.Join(profile, "config.yaml"))
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		add(filepath.Join(home, ".minimax", "config.yaml"))
	}
	if strings.TrimSpace(dataDir) != "" {
		add(filepath.Join(dataDir, "agents", "mcode", "config.yaml"))
	}
	return paths
}

func loadMCodeModelCatalog(dataDir string) (string, []AgentModelOption) {
	var defaultModel string
	var out []AgentModelOption
	seenID := map[string]bool{}
	seenProviderModel := map[string]bool{}

	appendOpt := func(opt AgentModelOption, dedupeKey string) {
		opt.ID = strings.TrimSpace(opt.ID)
		if opt.ID == "" {
			return
		}
		lowID := strings.ToLower(opt.ID)
		if seenID[lowID] {
			return
		}
		if dedupeKey != "" {
			lowKey := strings.ToLower(dedupeKey)
			if seenProviderModel[lowKey] {
				return
			}
			seenProviderModel[lowKey] = true
		}
		seenID[lowID] = true
		if strings.TrimSpace(opt.Label) == "" {
			opt.Label = friendlyModelLabel(opt.ID, "")
		}
		out = append(out, opt)
	}

	for _, cfgPath := range mcodeConfigPaths(dataDir) {
		raw, err := readBoundedFile(cfgPath)
		if err != nil || len(raw) == 0 {
			continue
		}
		var doc map[string]any
		if yaml.Unmarshal(raw, &doc) != nil || doc == nil {
			continue
		}
		fileDefault, _ := doc["defaultModel"].(string)
		fileDefault = strings.TrimSpace(fileDefault)
		if defaultModel == "" && fileDefault != "" {
			defaultModel = fileDefault
		}

		// Determine preferred custom provider key from defaultModel so duplicates keep the active key.
		preferredCustomProv := ""
		if rest, ok := strings.CutPrefix(fileDefault, "custom_provider:"); ok {
			if provKey, _, found := strings.Cut(rest, "/"); found {
				preferredCustomProv = provKey
			}
		}

		// 1. Custom / BYOK providers (e.g. Roami Gateway -> DeepSeek-V4.1-Flash, Qwen, etc.)
		if cpRaw, ok := doc["custom_provider"].(map[string]any); ok {
			provKeys := make([]string, 0, len(cpRaw))
			for k := range cpRaw {
				provKeys = append(provKeys, k)
			}
			sort.Slice(provKeys, func(i, j int) bool {
				if provKeys[i] == preferredCustomProv {
					return true
				}
				if provKeys[j] == preferredCustomProv {
					return false
				}
				return provKeys[i] < provKeys[j]
			})
			for _, provKey := range provKeys {
				provMap, ok := cpRaw[provKey].(map[string]any)
				if !ok {
					continue
				}
				provName, _ := provMap["name"].(string)
				provName = strings.TrimSpace(provName)
				if provName == "" {
					provName = provKey
				}
				modelsMap, ok := provMap["models"].(map[string]any)
				if !ok {
					continue
				}
				modelKeys := make([]string, 0, len(modelsMap))
				for mk := range modelsMap {
					modelKeys = append(modelKeys, mk)
				}
				sort.Strings(modelKeys)
				for _, mk := range modelKeys {
					entryName := ""
					if entryMap, ok := modelsMap[mk].(map[string]any); ok {
						entryName, _ = entryMap["name"].(string)
					}
					canonical := "custom_provider:" + provKey + "/" + mk
					appendOpt(AgentModelOption{
						ID:       canonical,
						Label:    friendlyModelLabel(mk, entryName),
						Provider: provName,
					}, provName+"|"+mk)
				}
			}
		}

		// 2. Built-in / official providers (e.g. provider.minimax.models)
		if provRaw, ok := doc["provider"].(map[string]any); ok {
			provKeys := make([]string, 0, len(provRaw))
			for k := range provRaw {
				provKeys = append(provKeys, k)
			}
			sort.Strings(provKeys)
			for _, provKey := range provKeys {
				provMap, ok := provRaw[provKey].(map[string]any)
				if !ok {
					continue
				}
				provName, _ := provMap["name"].(string)
				provName = strings.TrimSpace(provName)
				if provName == "" {
					provName = provKey
				}
				modelsMap, ok := provMap["models"].(map[string]any)
				if !ok {
					continue
				}
				ordered := make([]string, 0, len(modelsMap))
				seenOrder := map[string]bool{}
				if orderRaw, ok := provMap["model_order"].([]any); ok {
					for _, item := range orderRaw {
						if mk, ok := item.(string); ok {
							if _, exists := modelsMap[mk]; exists && !seenOrder[mk] {
								ordered = append(ordered, mk)
								seenOrder[mk] = true
							}
						}
					}
				}
				var rest []string
				for mk := range modelsMap {
					if !seenOrder[mk] {
						rest = append(rest, mk)
					}
				}
				sort.Strings(rest)
				ordered = append(ordered, rest...)
				for _, mk := range ordered {
					entryName := ""
					if entryMap, ok := modelsMap[mk].(map[string]any); ok {
						entryName, _ = entryMap["name"].(string)
					}
					appendOpt(AgentModelOption{
						ID:       mk,
						Label:    friendlyModelLabel(mk, entryName),
						Provider: provName,
					}, provName+"|"+mk)
				}
			}
		}

		// Stop after the primary config file yields models so stale shadow configs do not duplicate entries.
		if len(out) > 0 {
			break
		}
	}

	if defaultModel != "" {
		// Ensure defaultModel is present and promoted to the top of the list.
		idx := -1
		for i, item := range out {
			if strings.EqualFold(item.ID, defaultModel) {
				idx = i
				break
			}
		}
		if idx == -1 {
			out = append([]AgentModelOption{{
				ID:    defaultModel,
				Label: friendlyModelLabel(defaultModel, ""),
			}}, out...)
		} else if idx > 0 {
			chosen := out[idx]
			copy(out[1:idx+1], out[0:idx])
			out[0] = chosen
		}
	}
	return defaultModel, out
}

func loadPresetCatalogModels(dataDir, kind string) []AgentModelOption {
	if strings.TrimSpace(dataDir) == "" {
		return nil
	}
	raw, err := readBoundedFile(filepath.Join(dataDir, "agents", "professional", "provider-presets.json"))
	if err != nil {
		return nil
	}
	var catalog struct {
		Kinds map[string]struct {
			Profiles []struct {
				Name      string `json:"name"`
				Model     string `json:"model"`
				ModelName string `json:"modelName"`
				Models    []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"models"`
			} `json:"profiles"`
		} `json:"kinds"`
	}
	if json.Unmarshal(raw, &catalog) != nil {
		return nil
	}
	ks, ok := catalog.Kinds[normalizeAgentKind(kind)]
	if !ok {
		return nil
	}
	var out []AgentModelOption
	seen := map[string]bool{}
	add := func(id, label, provider string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[strings.ToLower(id)] {
			return
		}
		seen[strings.ToLower(id)] = true
		out = append(out, AgentModelOption{
			ID:       id,
			Label:    friendlyModelLabel(id, label),
			Provider: strings.TrimSpace(provider),
		})
	}
	for _, p := range ks.Profiles {
		add(p.Model, p.ModelName, p.Name)
		for _, m := range p.Models {
			add(m.ID, m.Name, p.Name)
		}
	}
	return out
}

func loadClaudeModelCatalog(dataDir string) (string, []AgentModelOption) {
	var defaultModel string
	var out []AgentModelOption
	seen := map[string]bool{}
	add := func(id, label, provider string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[strings.ToLower(id)] {
			return
		}
		seen[strings.ToLower(id)] = true
		out = append(out, AgentModelOption{
			ID:       id,
			Label:    friendlyModelLabel(id, label),
			Provider: provider,
		})
	}
	dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
			dir = filepath.Join(home, ".claude")
		}
	}
	if dir != "" {
		if raw, err := readBoundedFile(filepath.Join(dir, "settings.json")); err == nil {
			var doc struct {
				Model           string            `json:"model"`
				AvailableModels []string          `json:"availableModels"`
				Env             map[string]string `json:"env"`
			}
			if json.Unmarshal(raw, &doc) == nil {
				defaultModel = strings.TrimSpace(doc.Model)
				if defaultModel == "" {
					defaultModel = strings.TrimSpace(doc.Env["ANTHROPIC_MODEL"])
				}
				if defaultModel != "" {
					add(defaultModel, "", "")
				}
				for _, m := range doc.AvailableModels {
					add(m, "", "")
				}
			}
		}
	}
	for _, m := range loadPresetCatalogModels(dataDir, "claude") {
		add(m.ID, m.Label, m.Provider)
	}
	return defaultModel, out
}

func loadCodexModelCatalog(dataDir string) (string, []AgentModelOption) {
	var defaultModel string
	var out []AgentModelOption
	seen := map[string]bool{}
	add := func(id, label, provider string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[strings.ToLower(id)] {
			return
		}
		seen[strings.ToLower(id)] = true
		out = append(out, AgentModelOption{
			ID:       id,
			Label:    friendlyModelLabel(id, label),
			Provider: provider,
		})
	}
	dir := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
			dir = filepath.Join(home, ".codex")
		}
	}
	if dir != "" {
		if raw, err := readBoundedFile(filepath.Join(dir, "config.toml")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "[") {
					break
				}
				if key, val, ok := strings.Cut(trimmed, "="); ok && strings.TrimSpace(key) == "model" {
					val = strings.Trim(strings.TrimSpace(val), `"'`)
					if val != "" {
						defaultModel = val
						add(val, "", "")
					}
					break
				}
			}
		}
	}
	for _, m := range loadPresetCatalogModels(dataDir, "codex") {
		add(m.ID, m.Label, m.Provider)
	}
	return defaultModel, out
}

func (h *Handler) agentModelCatalog(kind string) (defaultModel string, models []AgentModelOption, switchMode string) {
	normalized := normalizeAgentKind(kind)
	switchMode = modelSwitchModeFor(normalized)
	switch normalized {
	case "mcode":
		defaultModel, models = loadMCodeModelCatalog(h.DataDir)
	case "claude":
		defaultModel, models = loadClaudeModelCatalog(h.DataDir)
	case "codex":
		defaultModel, models = loadCodexModelCatalog(h.DataDir)
	default:
		models = loadPresetCatalogModels(h.DataDir, normalized)
	}
	return defaultModel, models, switchMode
}

// resolveAgentModel resolves a user-supplied model ID or friendly label against the configured
// catalog. For MCode (when configured models exist), unknown models are rejected with
// errModelNotConfigured so MCode never traps the TUI in an interactive "Add provider" wizard.
func (h *Handler) resolveAgentModel(kind, requested string) (string, error) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" {
		return "", nil
	}
	normalized := normalizeAgentKind(kind)
	_, models, _ := h.agentModelCatalog(normalized)
	if len(models) == 0 {
		return trimmed, nil
	}
	for _, m := range models {
		if strings.EqualFold(m.ID, trimmed) {
			return m.ID, nil
		}
	}
	for _, m := range models {
		if strings.EqualFold(m.Label, trimmed) {
			return m.ID, nil
		}
	}
	suffix := "/" + strings.ToLower(trimmed)
	for _, m := range models {
		if strings.HasSuffix(strings.ToLower(m.ID), suffix) {
			return m.ID, nil
		}
	}
	if normalized == "mcode" {
		return "", fmt.Errorf("%w: model %q is not configured in MCode config; choose a configured model instead", errModelNotConfigured, trimmed)
	}
	return trimmed, nil
}
