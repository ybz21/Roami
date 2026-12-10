package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSaveSDKCreatesAndUpdatesSectionPreservingComments(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	initial := "# top comment\nweb:\n  bind: 0.0.0.0:13579\n\ncluster:\n  mode: \"standard\"\n"
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	firstKey := strings.Join([]string{"rsk", "first", "001"}, "_")
	want := SDK{
		Enabled:         true,
		APIKey:          firstKey,
		AllowedOrigins:  []string{"https://app.example.com", "http://127.0.0.1:5666"},
		FrameAncestors:  []string{"https://app.example.com"},
		AllowedRoots:    []string{"/srv/workspaces/demo"},
		AllowedMCPHosts: []string{"mcp.example.com", "*.internal.example.com"},
		MaxUploadBytes:  50 << 20,
	}
	if err := SaveSDK(cfgPath, want); err != nil {
		t.Fatalf("SaveSDK create failed: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# top comment") || !strings.Contains(string(raw), "cluster:") {
		t.Fatalf("expected existing comments and sections preserved:\n%s", string(raw))
	}
	parsed, err := Parse(raw, cfgPath)
	if err != nil {
		t.Fatalf("Parse after SaveSDK failed: %v", err)
	}
	if parsed.SDK.APIKey != firstKey || !parsed.SDK.Enabled || !reflect.DeepEqual(parsed.SDK.AllowedOrigins, want.AllowedOrigins) ||
		!reflect.DeepEqual(parsed.SDK.AllowedRoots, want.AllowedRoots) || !reflect.DeepEqual(parsed.SDK.AllowedMCPHosts, want.AllowedMCPHosts) ||
		parsed.SDK.MaxUploadBytes != want.MaxUploadBytes {
		t.Fatalf("parsed SDK mismatch: got %+v want %+v", parsed.SDK, want)
	}

	// Update existing sdk: block in place without duplicating it.
	secondKey := strings.Join([]string{"rsk", "second", "002"}, "_")
	updated := SDK{
		Enabled:        true,
		APIKey:         secondKey,
		AllowedOrigins: []string{"https://next.example.com"},
		AllowedRoots:   []string{"/srv/workspaces/next"},
	}
	if err := SaveSDK(cfgPath, updated); err != nil {
		t.Fatalf("SaveSDK update failed: %v", err)
	}
	raw2, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw2), "\nsdk:\n") != 1 {
		t.Fatalf("expected exactly one sdk: block:\n%s", string(raw2))
	}
	parsed2, err := Parse(raw2, cfgPath)
	if err != nil {
		t.Fatalf("Parse after second SaveSDK failed: %v", err)
	}
	if parsed2.SDK.APIKey != secondKey || !reflect.DeepEqual(parsed2.SDK.AllowedOrigins, updated.AllowedOrigins) {
		t.Fatalf("updated SDK mismatch: %+v", parsed2.SDK)
	}
}
