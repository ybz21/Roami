package connector

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/pkg/plugin/manifest"
	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

type stubRunner struct {
	plugins []plugin.RegisteredPlugin
	invoke  func(p plugin.RegisteredPlugin, handler string, params map[string]string) (json.RawMessage, error)
}

func (s stubRunner) ListPlugins() ([]plugin.RegisteredPlugin, error) { return s.plugins, nil }
func (s stubRunner) Invoke(p plugin.RegisteredPlugin, handler string, params map[string]string) (json.RawMessage, error) {
	return s.invoke(p, handler, params)
}

func samplePlugins() []plugin.RegisteredPlugin {
	return []plugin.RegisteredPlugin{
		{
			Enabled: true,
			Manifest: manifest.Manifest{
				ID:       "roam.im-bridge",
				Name:     "im-bridge",
				Category: "connector",
				Version:  "1.0.0",
				Contributes: manifest.Contribs{
					Commands: []manifest.CommandContrib{
						{ID: "im-bridge.accounts"},
						{ID: "im-bridge.sync"},
						{ID: "im-bridge.query"},
						{ID: "im-bridge.digest"},
						{ID: "im-bridge.act"},
					},
					Connectors: []manifest.ConnectorCatalogEntry{
						{ID: "feishu", ConnectorKind: "im"},
						{ID: "dingtalk", ConnectorKind: "im"},
					},
				},
			},
		},
		{
			Enabled: true,
			Manifest: manifest.Manifest{
				ID:       "roam.mail-bridge",
				Name:     "mail-bridge",
				Category: "connector",
				Version:  "1.0.0",
				Contributes: manifest.Contribs{
					Commands: []manifest.CommandContrib{
						{ID: "mail-bridge.accounts"},
						{ID: "mail-bridge.sync"},
						{ID: "mail-bridge.query"},
						{ID: "mail-bridge.digest"},
					},
					Connectors: []manifest.ConnectorCatalogEntry{
						{ID: "email", ConnectorKind: "email"},
					},
				},
			},
		},
		{
			Enabled: true,
			Manifest: manifest.Manifest{
				ID:       "roam.code-review",
				Name:     "code-review",
				Category: "extension",
				Version:  "1.0.0",
			},
		},
	}
}

func TestConnectorListFiltersByCategory(t *testing.T) {
	var out, errOut bytes.Buffer
	code := RunWith(stubRunner{plugins: samplePlugins()}, []string{"ls", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut.String())
	}
	var resp struct {
		Connectors []connectorListEntry `json:"connectors"`
		Count      int                  `json:"count"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Count != 2 || resp.Connectors[0].PluginID != "roam.im-bridge" || resp.Connectors[1].PluginID != "roam.mail-bridge" {
		t.Fatalf("unexpected connectors: %+v", resp)
	}
	if len(resp.Connectors[0].Platforms) != 2 || len(resp.Connectors[0].Commands) != 5 {
		t.Fatalf("unexpected im-bridge metadata: %+v", resp.Connectors[0])
	}
}

func TestConnectorQueryFansOutSortsAndCollectsPartialErrors(t *testing.T) {
	runner := stubRunner{
		plugins: samplePlugins(),
		invoke: func(p plugin.RegisteredPlugin, handler string, params map[string]string) (json.RawMessage, error) {
			if handler != sdk.ConnectorCmdQuery {
				t.Fatalf("unexpected handler %s", handler)
			}
			if params["unread_only"] != "true" || params["hours"] != "24" {
				t.Fatalf("unexpected params %+v", params)
			}
			if p.Manifest.ID == "roam.im-bridge" {
				return json.Marshal(sdk.ConnectorQueryResponse{
					Items: []sdk.ConnectorItem{
						{ItemUID: "im:1", Source: sdk.ConnectorSource{Platform: "feishu"}, BodyText: "older", CreatedAtMs: 1000},
						{ItemUID: "im:2", Source: sdk.ConnectorSource{Platform: "dingtalk"}, BodyText: "newest", CreatedAtMs: 3000},
					},
					Count: 2,
				})
			}
			return nil, errors.New("imap timeout")
		},
	}
	var out, errOut bytes.Buffer
	code := RunWith(runner, []string{"query", "--hours", "24", "--unread", "--limit", "1", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut.String())
	}
	var resp struct {
		Items         []sdk.ConnectorItem `json:"items"`
		Count         int                 `json:"count"`
		PartialErrors []string            `json:"partialErrors"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Count != 1 || resp.Items[0].ItemUID != "im:2" || resp.Items[0].Source.PluginID != "roam.im-bridge" {
		t.Fatalf("unexpected merged items: %+v", resp.Items)
	}
	if len(resp.PartialErrors) != 1 {
		t.Fatalf("expected 1 partial error, got %+v", resp.PartialErrors)
	}
}

func TestConnectorActForwardsToTargetPlugin(t *testing.T) {
	var gotPlugin, gotHandler string
	var gotParams map[string]string
	runner := stubRunner{
		plugins: samplePlugins(),
		invoke: func(p plugin.RegisteredPlugin, handler string, params map[string]string) (json.RawMessage, error) {
			gotPlugin, gotHandler, gotParams = p.Manifest.ID, handler, params
			return json.RawMessage(`{"status":"pending_confirm","confirmToken":"tok-1"}`), nil
		},
	}
	var out, errOut bytes.Buffer
	code := RunWith(runner, []string{"act", "--plugin", "im-bridge", "--target", "ou_123", "--text", "hi"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut.String())
	}
	if gotPlugin != "roam.im-bridge" || gotHandler != sdk.ConnectorCmdAct || gotParams["target"] != "ou_123" || gotParams["text"] != "hi" {
		t.Fatalf("unexpected dispatch: %s %s %+v", gotPlugin, gotHandler, gotParams)
	}
}
