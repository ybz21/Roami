package agentproviders

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/tailscale/hujson"
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/mcode"
	"gopkg.in/yaml.v3"
)

// ConfigValidationError carries a user-readable syntax detail alongside AGENT_CONFIG_INVALID.
type ConfigValidationError struct {
	Detail string
}

func (e *ConfigValidationError) Error() string { return "AGENT_CONFIG_INVALID" }

type NativeSettingFile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Format  string `json:"format"`
	Content string `json:"content"`
	Exists  bool   `json:"exists"`
}

type NativeSettingsView struct {
	Kind     string              `json:"kind"`
	Revision string              `json:"revision"`
	Files    []NativeSettingFile `json:"files"`
}

type NativeSettingsUpdate struct {
	Name     string `json:"name"`
	Content  string `json:"content"`
	Revision string `json:"revision"`
}

type nativeAgentSpec struct {
	documents       func(home string) ([]document, error)
	defaultScript   string
	defaultEnabled  bool
	defaultAutoSync bool
	defaultOnLaunch bool
	hasGatewayURL   func(doc document, values map[string]any, matches func(string) bool) bool
}

var nativeAgentSpecs = map[string]nativeAgentSpec{
	"claude": {
		documents: func(home string) ([]document, error) {
			dir, err := configDirectory("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
			if err != nil {
				return nil, err
			}
			return []document{{Name: "settings", Path: filepath.Join(dir, "settings.json")}}, nil
		},
		defaultScript:   claudeDefaultInjectScript,
		defaultEnabled:  true,
		defaultAutoSync: true,
		defaultOnLaunch: true,
		hasGatewayURL: func(_ document, values map[string]any, matches func(string) bool) bool {
			return matches(textAt(values, "env", "ANTHROPIC_BASE_URL"))
		},
	},
	"codex": {
		documents: func(home string) ([]document, error) {
			dir, err := configDirectory("CODEX_HOME", filepath.Join(home, ".codex"))
			if err != nil {
				return nil, err
			}
			return []document{{Name: "config", Path: filepath.Join(dir, "config.toml"), IsTOML: true}}, nil
		},
		defaultScript:   codexDefaultInjectScript,
		defaultEnabled:  true,
		defaultAutoSync: true,
		defaultOnLaunch: true,
		hasGatewayURL: func(_ document, values map[string]any, matches func(string) bool) bool {
			providers, ok := values["model_providers"].(map[string]any)
			if !ok {
				return false
			}
			for id := range providers {
				if matches(textAt(values, "model_providers", id, "base_url")) {
					return true
				}
			}
			return false
		},
	},
	"opencode": {
		documents: func(home string) ([]document, error) {
			dir, err := configDirectory("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			if err != nil {
				return nil, err
			}
			path := os.Getenv("OPENCODE_CONFIG")
			if path == "" {
				path = filepath.Join(dir, "opencode", "opencode.json")
				if _, statErr := os.Stat(path + "c"); statErr == nil {
					path += "c"
				}
			}
			if os.Getenv("OPENCODE_CONFIG_CONTENT") != "" {
				return nil, fmt.Errorf("AGENT_CONFIG_INLINE_OVERRIDE")
			}
			return []document{{Name: "config", Path: path}}, nil
		},
		defaultScript:   opencodeDefaultInjectScript,
		defaultEnabled:  true,
		defaultAutoSync: true,
		defaultOnLaunch: true,
		hasGatewayURL: func(_ document, values map[string]any, matches func(string) bool) bool {
			if providers, ok := values["providers"].(map[string]any); ok {
				for id := range providers {
					if matches(textAt(values, "providers", id, "settings", "baseURL")) {
						return true
					}
				}
			}
			if providers, ok := values["provider"].(map[string]any); ok {
				for id := range providers {
					if matches(textAt(values, "provider", id, "options", "baseURL")) {
						return true
					}
				}
			}
			return false
		},
	},
	"pi": {
		documents: func(home string) ([]document, error) {
			dir, err := configDirectory("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
			if err != nil {
				return nil, err
			}
			return []document{
				{Name: "settings", Path: filepath.Join(dir, "settings.json")},
				{Name: "models", Path: filepath.Join(dir, "models.json")},
			}, nil
		},
		defaultScript:   piDefaultInjectScript,
		defaultEnabled:  true,
		defaultAutoSync: true,
		defaultOnLaunch: true,
		hasGatewayURL: func(_ document, values map[string]any, matches func(string) bool) bool {
			providers, ok := values["providers"].(map[string]any)
			if !ok {
				return false
			}
			for id := range providers {
				if matches(textAt(values, "providers", id, "baseUrl")) {
					return true
				}
			}
			return false
		},
	},
	"mcode": {
		documents: func(home string) ([]document, error) {
			dir, err := configDirectory(mcode.DataDirEnv, filepath.Join(home, ".minimax"))
			if err != nil {
				return nil, err
			}
			return []document{{Name: "config", Path: filepath.Join(dir, "config.yaml"), IsYAML: true}}, nil
		},
		defaultScript:   mcodeDefaultInjectScript,
		defaultEnabled:  true,
		defaultAutoSync: true,
		defaultOnLaunch: true,
		hasGatewayURL: func(_ document, values map[string]any, matches func(string) bool) bool {
			providers, ok := values["custom_provider"].(map[string]any)
			if !ok {
				return false
			}
			for id := range providers {
				if !mcodeProviderDisabled(values, id) && matches(textAt(values, "custom_provider", id, "options", "baseURL")) {
					return true
				}
			}
			return false
		},
	},
	"antigravity": {
		documents: func(_ string) ([]document, error) {
			agyHome := agent.AntigravityHomeDir()
			if agyHome == "" {
				return nil, errConfigPathInvalid
			}
			return []document{{Name: "settings", Path: filepath.Join(agyHome, "settings.json")}}, nil
		},
		defaultScript:   antigravityDefaultInjectScript,
		defaultEnabled:  false,
		defaultAutoSync: false,
		defaultOnLaunch: false,
	},
}

// HasNativeSettings reports whether a registered agent exposes editable native settings files.
func HasNativeSettings(kind string) bool {
	_, ok := nativeAgentSpecs[kind]
	return ok && agent.Get(kind) != nil
}

func (s *Store) nativeSettingsDocuments(kind string) (string, []document, error) {
	spec, ok := nativeAgentSpecs[kind]
	if !ok {
		return "", nil, fmt.Errorf("INVALID_AGENT_KIND")
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", nil, errConfigPathInvalid
	}
	docs, err := spec.documents(home)
	if err != nil {
		return "", nil, err
	}
	for i := range docs {
		docs[i], err = s.readDocument(docs[i])
		if err != nil {
			return "", nil, err
		}
	}
	return home, docs, nil
}

func settingFormat(kind string, doc document) string {
	if doc.IsTOML {
		return "toml"
	}
	if doc.IsYAML {
		return "yaml"
	}
	if kind == "opencode" || strings.HasSuffix(strings.ToLower(doc.Path), ".jsonc") {
		return "jsonc"
	}
	return "json"
}

func displaySettingPath(home, path string) string {
	cleanPath := filepath.Clean(path)
	if home == "" {
		return cleanPath
	}
	rel, err := filepath.Rel(filepath.Clean(home), cleanPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return cleanPath
	}
	if rel == "." {
		return "~"
	}
	return "~/" + filepath.ToSlash(rel)
}

func makeNativeSettingsView(kind, home string, docs []document) NativeSettingsView {
	files := make([]NativeSettingFile, 0, len(docs))
	for _, doc := range docs {
		files = append(files, NativeSettingFile{
			Name:    doc.Name,
			Path:    displaySettingPath(home, doc.Path),
			Format:  settingFormat(kind, doc),
			Content: string(doc.Data),
			Exists:  doc.Exists,
		})
	}
	return NativeSettingsView{
		Kind:     kind,
		Revision: (nativeConfig{Documents: docs}).revision(),
		Files:    files,
	}
}

func validateNativeSettingContent(kind string, doc document, data []byte) error {
	if len(data) > maxFileSize {
		return fmt.Errorf("AGENT_CONFIG_TOO_LARGE")
	}
	if !utf8.Valid(data) {
		return &ConfigValidationError{Detail: "settings content must be valid UTF-8"}
	}
	if doc.IsTOML {
		parsed := map[string]any{}
		if err := toml.Unmarshal(data, &parsed); err != nil {
			return &ConfigValidationError{Detail: err.Error()}
		}
		return nil
	}
	if doc.IsYAML {
		return validateYAMLSettings(data)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return &ConfigValidationError{Detail: "JSON settings must be a JSON object"}
	}
	allowJSONC := kind == "opencode" || strings.HasSuffix(strings.ToLower(doc.Path), ".jsonc")
	if !allowJSONC {
		var obj map[string]any
		if err := json.Unmarshal(data, &obj); err != nil {
			return &ConfigValidationError{Detail: err.Error()}
		}
		if obj == nil {
			return &ConfigValidationError{Detail: "JSON settings root must be an object"}
		}
	}
	parsed, err := hujson.Parse(append([]byte{}, data...))
	if err != nil {
		return &ConfigValidationError{Detail: err.Error()}
	}
	if err := uniqueJSONKeys(parsed); err != nil {
		return &ConfigValidationError{Detail: "duplicate JSON object key"}
	}
	parsed.Standardize()
	var obj map[string]any
	if err := json.Unmarshal(parsed.Pack(), &obj); err != nil {
		return &ConfigValidationError{Detail: err.Error()}
	}
	if obj == nil {
		return &ConfigValidationError{Detail: "JSON settings root must be an object"}
	}
	return nil
}

func validateYAMLSettings(data []byte) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	err := decoder.Decode(&doc)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return &ConfigValidationError{Detail: err.Error()}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return &ConfigValidationError{Detail: "YAML root must be a mapping"}
	}
	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return &ConfigValidationError{Detail: "multiple YAML documents are not supported"}
	}
	if !validYAMLNode(doc.Content[0]) {
		return &ConfigValidationError{Detail: "YAML contains duplicate keys, non-string keys, or unsupported anchors/aliases"}
	}
	return nil
}

// NativeSettings reads the agent's native setting files without failing on pre-existing syntax errors
// so users can inspect and repair broken files in the settings editor.
func (s *Store) NativeSettings(ctx context.Context, kind string) (NativeSettingsView, error) {
	if !HasNativeSettings(kind) {
		return NativeSettingsView{}, fmt.Errorf("INVALID_AGENT_KIND")
	}
	var view NativeSettingsView
	err := s.locked(func(state *catalog) error {
		if kind == "mcode" {
			_ = s.migrateLegacyMCodeLocked(ctx, state)
		}
		home, docs, err := s.nativeSettingsDocuments(kind)
		if err != nil {
			return err
		}
		view = makeNativeSettingsView(kind, home, docs)
		return nil
	})
	return view, err
}

// SaveNativeSettings validates and atomically writes one native setting file for the agent.
func (s *Store) SaveNativeSettings(ctx context.Context, kind string, update NativeSettingsUpdate) (NativeSettingsView, error) {
	if !HasNativeSettings(kind) {
		return NativeSettingsView{}, fmt.Errorf("INVALID_AGENT_KIND")
	}
	var view NativeSettingsView
	err := s.locked(func(state *catalog) error {
		if err := s.prepareNativeWrite(kind); err != nil {
			return err
		}
		home, docs, err := s.nativeSettingsDocuments(kind)
		if err != nil {
			return err
		}
		before := nativeConfig{Documents: docs}
		if update.Revision == "" || update.Revision != before.revision() {
			return fmt.Errorf("AGENT_CONFIG_CHANGED")
		}
		index := -1
		for i, doc := range docs {
			if doc.Name == update.Name {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("BAD_REQUEST")
		}
		nextData := []byte(update.Content)
		if err := validateNativeSettingContent(kind, docs[index], nextData); err != nil {
			return err
		}
		afterDocs := append([]document{}, docs...)
		afterDocs[index].Data = nextData
		afterDocs[index].Exists = true
		after := nativeConfig{Documents: afterDocs}
		if err := s.commitNative(ctx, state, before, after); err != nil {
			return err
		}
		view = makeNativeSettingsView(kind, home, afterDocs)
		return nil
	})
	return view, err
}
