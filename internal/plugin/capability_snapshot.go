package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// AgentCapabilitySnapshot is the atomic read-only catalog exported by plugind/store
// for agent-runtime's ToolDirectory to hot-load enabled plugin commands.
type AgentCapabilitySnapshot struct {
	Version string                      `json:"version"`
	Plugins []AgentCapabilityPluginItem `json:"plugins"`
}

type AgentCapabilityPluginItem struct {
	PluginID string                       `json:"pluginId"`
	Name     string                       `json:"name"`
	CLIBase  []string                     `json:"cliPrefix"`
	Commands []AgentCapabilityCommandItem `json:"commands"`
}

type AgentCapabilityCommandItem struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	CLI           []string       `json:"cli"`
	Description   string         `json:"description"`
	Effect        string         `json:"effect"`
	ConfirmPolicy string         `json:"confirmPolicy,omitempty"`
	SearchTerms   []string       `json:"searchTerms,omitempty"`
	InputSchema   map[string]any `json:"inputSchema,omitempty"`
}

// AgentCapabilitiesPath returns the snapshot file path shared with agent-runtime.
func (e Env) AgentCapabilitiesPath() string {
	return filepath.Join(e.DataDir(), "agent-capabilities.json")
}

// SyncAgentCapabilities writes enabled agent-exposed plugin commands to disk atomically.
func (s *Store) SyncAgentCapabilities() error {
	list, err := s.List()
	if err != nil {
		return err
	}
	var items []AgentCapabilityPluginItem
	for _, p := range list {
		if !p.Enabled {
			continue
		}
		var cmds []AgentCapabilityCommandItem
		for _, c := range p.Manifest.Contributes.Commands {
			if !c.ExposeToAgent {
				continue
			}
			short := c.ID
			if _, after, ok := strings.Cut(c.ID, "."); ok {
				short = after
			}
			desc := c.Description.Get("zh-CN")
			if desc == "" {
				desc = c.Title.Get("zh-CN")
			}
			effect := c.Effect
			if effect == "" {
				effect = "write"
			}
			toolName := strings.NewReplacer(".", "_", "-", "_").Replace(p.Manifest.Name + "_" + short)
			cmds = append(cmds, AgentCapabilityCommandItem{
				ID:            c.ID,
				Name:          toolName,
				CLI:           []string{"roami", p.Manifest.Name, short},
				Description:   desc,
				Effect:        effect,
				ConfirmPolicy: c.ConfirmPolicy,
				SearchTerms:   c.SearchTerms,
				InputSchema:   c.InputSchema,
			})
		}
		if len(cmds) == 0 {
			continue
		}
		sort.Slice(cmds, func(i, j int) bool { return cmds[i].Name < cmds[j].Name })
		items = append(items, AgentCapabilityPluginItem{
			PluginID: p.Manifest.ID,
			Name:     p.Manifest.Name,
			CLIBase:  []string{"roami", p.Manifest.Name},
			Commands: cmds,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].PluginID < items[j].PluginID })

	payloadBytes, err := json.Marshal(items)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(payloadBytes)
	snap := AgentCapabilitySnapshot{
		Version: "sha256:" + hex.EncodeToString(sum[:16]),
		Plugins: items,
	}
	if snap.Plugins == nil {
		snap.Plugins = []AgentCapabilityPluginItem{}
	}
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	target := s.env.AgentCapabilitiesPath()
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}
