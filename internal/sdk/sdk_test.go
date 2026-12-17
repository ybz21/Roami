package sdk

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidatePathWithinRootsRejectsTraversalAndSymlinkEscape(t *testing.T) {
	tmp := t.TempDir()
	allowed := filepath.Join(tmp, "allowed")
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(allowed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}

	insideDir := filepath.Join(allowed, "proj-a")
	if err := os.MkdirAll(insideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidatePathWithinRoots(insideDir, []string{allowed}); err != nil {
		t.Fatalf("expected valid inside path, got %v", err)
	}
	if _, err := ValidatePathWithinRoots(filepath.Join(allowed, "..", "outside"), []string{allowed}); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}

	link := filepath.Join(allowed, "escape-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidatePathWithinRoots(link, []string{allowed}); err == nil {
		t.Fatal("expected symlink escaping allowed root to be rejected")
	}
}

func TestValidateMCPBlocksBrowserStdioAndUnlistedHosts(t *testing.T) {
	policy := Policy{
		AllowedMCPHosts:       []string{"mcp.corp.internal", "*.trusted.dev"},
		AllowedStdioTemplates: []string{"approved-sqlite"},
	}

	if err := ValidateMCP(MCPServerInput{Name: "jira", Transport: "streamable_http", URL: "https://mcp.corp.internal/jira"}, policy); err != nil {
		t.Fatalf("expected allowed https mcp, got %v", err)
	}
	if err := ValidateMCP(MCPServerInput{Name: "sub", Transport: "sse", URL: "https://api.trusted.dev/sse"}, policy); err != nil {
		t.Fatalf("expected wildcard host allowed, got %v", err)
	}
	if err := ValidateMCP(MCPServerInput{Name: "evil", Transport: "streamable_http", URL: "https://evil.example.com/mcp"}, policy); err == nil {
		t.Fatal("expected unlisted host to fail")
	}
	if err := ValidateMCP(MCPServerInput{Name: "shell", Transport: "stdio", TemplateID: "unapproved"}, policy); err == nil {
		t.Fatal("expected unapproved stdio template to fail")
	}
	if err := ValidateMCP(MCPServerInput{Name: "sql", Transport: "stdio", TemplateID: "approved-sqlite"}, policy); err != nil {
		t.Fatalf("expected approved stdio template to pass, got %v", err)
	}
}

func TestMaterializeOverlayPerAgentIsolation(t *testing.T) {
	dataDir := t.TempDir()
	folderDir := filepath.Join(dataDir, "ref-docs")
	_ = os.MkdirAll(folderDir, 0o755)

	skills := []SkillInput{{
		Source:  "inline",
		Name:    "corp-review",
		SkillMD: "---\nname: corp-review\n---\nAlways run unit tests.\n",
	}}
	mcps := []MCPServerInput{{
		Name:             "jira",
		Transport:        "streamable_http",
		URL:              "https://mcp.corp.internal/jira",
		HeaderSecretRefs: map[string]string{"Authorization": "jira_secret"},
	}}
	folders := []FolderMount{{Alias: "docs", Type: "path", RealDir: folderDir, Access: "ro"}}
	secrets := map[string]string{"jira_secret": "Bearer super-secret-value"}

	claudeOverlay, err := Materialize(dataDir, OverlaySpec{
		SessionID: "sess-claude-1",
		Agent:     "claude",
		Workdir:   dataDir,
		Folders:   folders,
		Skills:    skills,
		MCPs:      mcps,
	}, secrets)
	if err != nil {
		t.Fatalf("claude materialize failed: %v", err)
	}
	if !strings.Contains(claudeOverlay.EnvPreview["CLAUDE_CONFIG_DIR"], "sess-claude-1") {
		t.Fatalf("unexpected CLAUDE_CONFIG_DIR: %v", claudeOverlay.EnvPreview)
	}
	if strings.Contains(claudeOverlay.LaunchPreview, "super-secret-value") {
		t.Fatal("secret leaked into launch preview")
	}
	if _, err := os.Stat(filepath.Join(claudeOverlay.OverlayDir, "claude-config", "skills", "corp-review", "SKILL.md")); err != nil {
		t.Fatalf("expected claude inline skill file: %v", err)
	}

	codexOverlay, err := Materialize(dataDir, OverlaySpec{
		SessionID: "sess-codex-1",
		Agent:     "codex",
		Workdir:   dataDir,
		Folders:   folders,
		Skills:    skills,
		MCPs:      mcps,
	}, secrets)
	if err != nil {
		t.Fatalf("codex materialize failed: %v", err)
	}
	if !strings.Contains(codexOverlay.EnvPreview["CODEX_HOME"], "sess-codex-1") {
		t.Fatalf("unexpected CODEX_HOME: %v", codexOverlay.EnvPreview)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(codexOverlay.OverlayDir, "codex-home", "config.toml"))
	if err != nil || !strings.Contains(string(cfgBytes), "[mcp_servers.jira]") {
		t.Fatalf("expected codex config.toml with mcp server, got err=%v content=%s", err, string(cfgBytes))
	}

	roamiOverlay, err := Materialize(dataDir, OverlaySpec{
		SessionID: "sess-roami-1",
		Agent:     "roami",
		Workdir:   dataDir,
		Skills:    skills,
		MCPs:      mcps,
	}, secrets)
	if err != nil || !roamiOverlay.HotReloadable {
		t.Fatalf("expected roami overlay hotReloadable=true, err=%v", err)
	}

	if err := Cleanup(dataDir, "sess-claude-1"); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	if _, err := os.Stat(claudeOverlay.OverlayDir); !os.IsNotExist(err) {
		t.Fatal("expected overlay dir removed after cleanup")
	}
}

func TestOverlayRegistrySupportsGenericFallbackAndCustomAdapters(t *testing.T) {
	dataDir := t.TempDir()
	// Unknown future agent automatically falls back to generic overlay without registration.
	if mode := OverlayModeFor("brand-new-agent"); !strings.Contains(mode, "ROAMI_SDK_OVERLAY_DIR") {
		t.Fatalf("expected generic overlay mode fallback, got %q", mode)
	}
	if mode := OverlayModeFor("mcode"); !strings.Contains(mode, "MINIMAX_DATA_DIR") {
		t.Fatalf("expected mcode overlay mode, got %q", mode)
	}
	ov, err := Materialize(dataDir, OverlaySpec{
		SessionID: "sess-future-1",
		Agent:     "brand-new-agent",
		Workdir:   dataDir,
		Skills:    []SkillInput{{Source: "inline", Name: "s1", SkillMD: "# S1\n"}},
	}, nil)
	if err != nil {
		t.Fatalf("generic materialize failed: %v", err)
	}
	if ov.EnvPreview["ROAMI_SDK_OVERLAY_DIR"] == "" {
		t.Fatalf("expected ROAMI_SDK_OVERLAY_DIR in env preview: %+v", ov.EnvPreview)
	}
}

func TestMaterializeMCodeMapsStreamableHTTPToHTTP(t *testing.T) {
	dataDir := t.TempDir()
	ov, err := Materialize(dataDir, OverlaySpec{
		SessionID: "sess-mcode-mcp-1",
		Agent:     "mcode",
		Workdir:   dataDir,
		Skills:    []SkillInput{{Source: "inline", Name: "heater-copilot", SkillMD: "# Heater\n"}},
		MCPs: []MCPServerInput{
			{
				Name:             "chemmind-frnc",
				Transport:        "streamable_http",
				URL:              "https://chem.example.com/mcp",
				HeaderSecretRefs: map[string]string{"Authorization": "chem_tok"},
			},
			{
				Name:      "legacy-sse",
				Transport: "sse",
				URL:       "https://chem.example.com/sse",
			},
		},
	}, map[string]string{"chem_tok": "Bearer top-secret"})
	if err != nil {
		t.Fatalf("mcode materialize failed: %v", err)
	}
	if strings.Contains(ov.LaunchPreview, "top-secret") {
		t.Fatal("secret leaked into mcode launch preview")
	}
	raw, err := os.ReadFile(filepath.Join(ov.OverlayDir, "mcp.json"))
	if err != nil {
		t.Fatalf("read mcode mcp.json: %v", err)
	}
	var doc struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse mcode mcp.json: %v\n%s", err, string(raw))
	}
	if got := doc.MCPServers["chemmind-frnc"].Type; got != "http" {
		t.Fatalf("expected mcode streamable_http mapped to type=http, got %q (raw=%s)", got, string(raw))
	}
	if got := doc.MCPServers["chemmind-frnc"].Headers["Authorization"]; got != "Bearer top-secret" {
		t.Fatalf("expected resolved secret header in mcode mcp.json, got %q", got)
	}
	if got := doc.MCPServers["legacy-sse"].Type; got != "sse" {
		t.Fatalf("expected sse transport preserved, got %q", got)
	}
}

func TestStateStoreRejectsCorruptedJSONAndUnmarshalablePayload(t *testing.T) {
	store, err := OpenStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	owner := Principal{AppID: "app", TenantID: "tenant", UserID: "user"}

	// Unmarshalable ContextEnvelope must return an error instead of silently persisting {}.
	err = store.SaveSession(&PersistedSession{
		ID:              "sess-bad-ctx",
		Owner:           owner,
		Agent:           "claude",
		WorkspaceID:     "ws_1",
		Workdir:         "/tmp",
		State:           "created",
		ContextEnvelope: map[string]any{"bad": func() {}},
	})
	if err == nil || !strings.Contains(err.Error(), "marshal session") {
		t.Fatalf("expected marshal error for unmarshalable context, got %v", err)
	}

	// Corrupted workspace JSON must surface an error on GetWorkspace.
	if err := store.SaveWorkspace(owner, &WorkspaceRecord{ID: "ws-corrupt", Mode: "managed", Workdir: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE sdk_workspaces SET folders_json = '{bad' WHERE id = 'ws-corrupt'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetWorkspace(owner, "ws-corrupt"); err == nil || !strings.Contains(err.Error(), "decode workspace") {
		t.Fatalf("expected decode error for corrupted workspace folders, got %v", err)
	}

	// Corrupted session JSON must surface an error on GetSession.
	if err := store.SaveSession(&PersistedSession{
		ID:          "sess-corrupt",
		Owner:       owner,
		Agent:       "claude",
		WorkspaceID: "ws_1",
		Workdir:     "/tmp",
		State:       "created",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE sdk_sessions SET skills_json = '[bad' WHERE id = 'sess-corrupt'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSession(owner, "sess-corrupt"); err == nil || !strings.Contains(err.Error(), "decode session") {
		t.Fatalf("expected decode error for corrupted session skills, got %v", err)
	}

	// Corrupted MCP JSON must surface an error on GetUserMCP and ListUserMCPs.
	if err := store.UpsertUserMCP(&UserMCPRecord{
		ID:        "mcp-corrupt",
		Owner:     owner,
		Name:      "demo",
		Transport: "sse",
		URL:       "https://example.test/sse",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE sdk_user_mcps SET headers_json = '{bad' WHERE id = 'mcp-corrupt'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetUserMCP(owner, "mcp-corrupt"); err == nil || !strings.Contains(err.Error(), "decode mcp") {
		t.Fatalf("expected decode error on GetUserMCP, got %v", err)
	}
	if _, err := store.ListUserMCPs(owner); err == nil || !strings.Contains(err.Error(), "decode mcp") {
		t.Fatalf("expected decode error on ListUserMCPs, got %v", err)
	}
}

func TestWorkspaceStorePropagatesPersistenceErrors(t *testing.T) {
	dataDir := t.TempDir()
	db, err := OpenStateStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ws := NewWorkspaceStoreWithDB(dataDir, db)
	owner := Principal{AppID: "app", TenantID: "tenant", UserID: "user"}
	existing, err := ws.CreateForOwner(owner, WorkspaceRequest{Mode: "managed"}, Policy{
		AllowCreateEphemeral: true,
		MaxUploadBytes:       1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = ws.CreateForOwner(owner, WorkspaceRequest{
		Mode: "managed",
		Files: []VirtualFileEntry{
			{Path: "hello.txt", Content: "world"},
		},
		Folders: []FolderMount{
			{
				Alias: "ctx",
				Type:  "virtual",
				Files: []VirtualFileEntry{{Path: "note.txt", Content: "note"}},
			},
		},
	}, Policy{
		AllowCreateEphemeral: true,
		MaxUploadBytes:       1 << 20,
	})
	if err == nil || !errors.Is(err, ErrStoragePersistence) || !strings.Contains(err.Error(), "persist workspace") {
		t.Fatalf("expected ErrStoragePersistence when DB is closed, got %v", err)
	}
	managedEntries, err := os.ReadDir(owner.ManagedWorkspacesDir(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(managedEntries) != 1 || managedEntries[0].Name() != existing.ID {
		t.Fatalf("expected failed create to clean up orphan managed dir, got %v", managedEntries)
	}
	if virtualEntries, err := os.ReadDir(filepath.Join(dataDir, "sdk-workspaces")); err == nil && len(virtualEntries) != 0 {
		t.Fatalf("expected failed create to clean up orphan virtual mount dir, got %v", virtualEntries)
	}

	_, err = ws.PutFilesForOwner(owner, existing.ID, []VirtualFileEntry{{Path: "a.txt", Content: "abc"}}, 1<<20)
	if err == nil || !errors.Is(err, ErrStoragePersistence) {
		t.Fatalf("expected PutFilesForOwner to return ErrStoragePersistence, got %v", err)
	}
}

func TestMaterializePropagatesSkillSymlinkCollision(t *testing.T) {
	dataDir := t.TempDir()
	skillSrc := t.TempDir()
	_, err := Materialize(dataDir, OverlaySpec{
		SessionID: "sess-dup-skill",
		Agent:     "claude",
		Workdir:   dataDir,
		Skills: []SkillInput{
			{Source: "path", Name: "dup", Path: skillSrc},
			{Source: "path", Name: "dup", Path: skillSrc},
		},
	}, nil)
	if err == nil {
		t.Fatal("expected symlink collision error for duplicate skill name, got nil")
	}
}
