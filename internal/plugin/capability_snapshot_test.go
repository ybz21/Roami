package plugin

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/pkg/plugin/manifest"
)

func TestSyncAgentCapabilities(t *testing.T) {
	dir := t.TempDir()
	env := NewEnv(runtime.Runtime{HomeDir: dir, DataDir: dir, Now: time.Now})
	store, err := Open(env)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	m := manifest.Manifest{
		ManifestVersion: 1,
		ID:              "acme.testim",
		Publisher:       "acme",
		Name:            "testim",
		Version:         "1.0.0",
		Runtime:         manifest.Runtime{Kind: "exec"},
		Contributes: manifest.Contribs{
			Commands: []manifest.CommandContrib{
				{
					ID:            "testim.send",
					Title:         manifest.LocaleText{"zh-CN": "发消息"},
					Description:   manifest.LocaleText{"zh-CN": "向同事发送飞书消息"},
					ExposeToAgent: true,
					Effect:        "external_send",
					ConfirmPolicy: "policy",
					SearchTerms:   []string{"飞书", "发消息"},
					InputSchema: map[string]any{
						"type":     "object",
						"required": []string{"text"},
					},
				},
				{
					ID:    "testim.internal",
					Title: manifest.LocaleText{"zh-CN": "内部命令"},
				},
			},
		},
	}
	if err := store.InstallExternal(m, dir); err != nil {
		t.Fatalf("InstallExternal: %v", err)
	}
	if err := store.SetEnabled(m.ID, true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}

	raw, err := os.ReadFile(env.AgentCapabilitiesPath())
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	var snap AgentCapabilitySnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if len(snap.Plugins) != 1 || snap.Plugins[0].PluginID != "acme.testim" {
		t.Fatalf("unexpected plugins: %+v", snap.Plugins)
	}
	if len(snap.Plugins[0].Commands) != 1 || snap.Plugins[0].Commands[0].Name != "testim_send" {
		t.Fatalf("expected only exposed command testim_send, got %+v", snap.Plugins[0].Commands)
	}

	if err := store.SetEnabled(m.ID, false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	raw, err = os.ReadFile(env.AgentCapabilitiesPath())
	if err != nil {
		t.Fatalf("read snapshot after disable: %v", err)
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal snapshot after disable: %v", err)
	}
	if len(snap.Plugins) != 0 {
		t.Fatalf("expected 0 plugins after disable, got %+v", snap.Plugins)
	}
}
