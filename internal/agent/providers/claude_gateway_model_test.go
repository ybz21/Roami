package agentproviders

import "testing"

func TestNativeModelIDOnlyPrefixesActiveClaudeGateway(t *testing.T) {
	v := View{ActiveID: "gateway", Current: CurrentModel{BaseURL: "http://localhost:1234"}, Profiles: []ProfileSummary{{ID: "gateway", Name: "Roami Gateway", BaseURL: "http://localhost:1234"}}}
	for _, tc := range []struct{ kind, model, want string }{
		{"claude", "free", "roami-claude/free"},
		{"claude", "roami-claude/free", "roami-claude/free"},
		{"claude", "", ""},
		{"codex", "free", "free"},
	} {
		if got := NativeModelID(tc.kind, tc.model, v); got != tc.want {
			t.Fatalf("%s/%s: %q, want %q", tc.kind, tc.model, got, tc.want)
		}
	}
	v.Current.BaseURL = "https://other.example"
	if NativeModelID("claude", "free", v) != "free" {
		t.Fatal("external provider changed")
	}
	v.Current.BaseURL = v.Profiles[0].BaseURL
	v.Profiles[0].Name = "Custom gateway"
	if NativeModelID("claude", "free", v) != "free" {
		t.Fatal("custom provider changed")
	}
}

func TestNativeModelIDMCodeAndOpenCodeGateway(t *testing.T) {
	const published = "roami.gateway/local/node-1/gateway/pool/workbuddy/674a46764e54f343"
	v := View{
		ActiveID: "cffd231af9b1d3e5eacd0fc8b303d75a",
		Current:  CurrentModel{BaseURL: "http://127.0.0.1:41155/v1"},
		Profiles: []ProfileSummary{{
			ID:      "cffd231af9b1d3e5eacd0fc8b303d75a",
			Name:    "Roami Gateway",
			BaseURL: "http://127.0.0.1:41155/v1/",
			Model:   published,
			Models:  []ModelOption{{ID: published, Name: "workbuddy"}},
		}},
	}
	for _, tc := range []struct{ kind, model, want string }{
		{"mcode", published, "custom_provider:roami_cffd231af9b1d3e5eacd0fc8b303d75a/" + published},
		{"mcode", "roami-default", "custom_provider:roami_cffd231af9b1d3e5eacd0fc8b303d75a/roami-default"},
		{"mcode", "custom_provider:roami_cffd231af9b1d3e5eacd0fc8b303d75a/" + published, "custom_provider:roami_cffd231af9b1d3e5eacd0fc8b303d75a/" + published},
		{"mcode", "minimax/MiniMax-M3", "minimax/MiniMax-M3"},
		{"opencode", published, "roami_cffd231af9b1d3e5eacd0fc8b303d75a/" + published},
		{"opencode", "roami_cffd231af9b1d3e5eacd0fc8b303d75a/" + published, "roami_cffd231af9b1d3e5eacd0fc8b303d75a/" + published},
		{"pi", published, published},
	} {
		if got := NativeModelID(tc.kind, tc.model, v); got != tc.want {
			t.Fatalf("%s/%s: %q, want %q", tc.kind, tc.model, got, tc.want)
		}
	}
	// Still resolves when ActiveID is empty after a user changed defaultModel on the same gateway base URL.
	v.ActiveID = ""
	if got := NativeModelID("mcode", published, v); got != "custom_provider:roami_cffd231af9b1d3e5eacd0fc8b303d75a/"+published {
		t.Fatalf("changed defaultModel mcode: %q", got)
	}
	// External provider must not be rewritten.
	v.Current.BaseURL = "https://other.example/v1"
	if got := NativeModelID("mcode", published, v); got != published {
		t.Fatalf("external mcode rewritten: %q", got)
	}
}
