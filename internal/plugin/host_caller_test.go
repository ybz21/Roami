package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/runtime"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/pkg/plugin/manifest"
)

func clearCallerEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"ROAMI_SESSION", "ROAMI_SESSION_LABEL", "ROAMI_AGENT_KIND", "ROAMI_AGENT_CALLER_ROLE", "ROAMI_SWARM_ID", "ROAMI_MEMBER_ID"} {
		t.Setenv(k, "")
	}
}

func TestResolveCallerContext(t *testing.T) {
	homeDir := t.TempDir()
	dataDir := filepath.Join(homeDir, ".roami")
	env := NewEnv(runtime.Runtime{HomeDir: homeDir, DataDir: dataDir})
	connector := RegisteredPlugin{Manifest: manifest.Manifest{ID: "roam.im-bridge", Category: "connector"}}
	clearCallerEnv(t)

	// Without meta.db, the lookup is skipped and never creates the database.
	t.Setenv("ROAMI_SESSION", "2026-1229-1827-1b08")
	if got := resolveCallerContext(env, connector, "cli:ai", "/tmp"); got == nil || got.SessionID != "2026-1229-1827-1b08" || got.AgentKind != "" {
		t.Fatalf("expected env-only caller without meta.db, got %+v", got)
	}
	if _, err := os.Stat(env.metaDBPath()); err == nil {
		t.Fatalf("resolveCallerContext must not create meta.db")
	}

	meta := sessmeta.New(homeDir)
	meta.DataDir = dataDir
	if err := meta.Put(sessmeta.Row{Session: "2026-1229-1827-1b08", Label: "PR5770冲突解决"}); err != nil {
		t.Fatalf("meta.Put: %v", err)
	}
	if err := meta.SetAgentKind("2026-1229-1827-1b08", "claude"); err != nil {
		t.Fatalf("meta.SetAgentKind: %v", err)
	}

	// Non-CLI actors and non-connector plugins get nil.
	t.Setenv("ROAMI_AGENT_KIND", "codex")
	for _, nonCLI := range []string{"web:ui", "scheduler:plugind", "watcher:plugind", "plugin:roam.cron"} {
		if got := resolveCallerContext(env, connector, nonCLI, "/tmp"); got != nil {
			t.Fatalf("expected nil caller for actor=%q, got %+v", nonCLI, got)
		}
	}
	cron := RegisteredPlugin{Manifest: manifest.Manifest{ID: "roam.cron", Category: "automation"}}
	if got := resolveCallerContext(env, cron, "cli:ai", "/tmp"); got != nil {
		t.Fatalf("expected nil caller for non-connector plugin, got %+v", got)
	}

	// sessmeta AgentKind wins over a spoofed env value.
	t.Setenv("ROAMI_SWARM_ID", "sw-1")
	t.Setenv("ROAMI_MEMBER_ID", "reviewer")
	got := resolveCallerContext(env, connector, "cli:ai", "/tmp")
	if got == nil || got.SessionID != "2026-1229-1827-1b08" || got.SessionLabel != "PR5770冲突解决" || got.AgentKind != "claude" || got.SwarmID != "sw-1" || got.MemberID != "reviewer" {
		t.Fatalf("unexpected caller from ROAMI_SESSION + sessmeta: %+v", got)
	}

	// Worktree path fallback, including subdirectories.
	clearCallerEnv(t)
	wt := resolveCallerContext(env, connector, "cli:ai", "/repo/.worktrees/2026-1229-1827-1b08/frontend/src")
	if wt == nil || wt.SessionID != "2026-1229-1827-1b08" || wt.SessionLabel != "PR5770冲突解决" || wt.AgentKind != "claude" {
		t.Fatalf("expected worktree fallback caller, got %+v", wt)
	}

	// Swarm member without a sessmeta row uses host-injected env attribution.
	t.Setenv("ROAMI_SESSION", "sw-team-reviewer-abcd")
	t.Setenv("ROAMI_SESSION_LABEL", "研发团队 · 审查员")
	t.Setenv("ROAMI_AGENT_KIND", "codex")
	t.Setenv("ROAMI_MEMBER_ID", "reviewer")
	sw := resolveCallerContext(env, connector, "cli:ai", "/tmp")
	if sw == nil || sw.SessionID != "sw-team-reviewer-abcd" || sw.SessionLabel != "研发团队 · 审查员" || sw.AgentKind != "codex" {
		t.Fatalf("expected swarm env attribution, got %+v", sw)
	}

	// Caller roles: only main maps to home.
	for role, want := range map[string]string{"main": "home", "worker": "native", "research": "native"} {
		clearCallerEnv(t)
		t.Setenv("ROAMI_AGENT_CALLER_ROLE", role)
		c := resolveCallerContext(env, connector, "cli:ai", "/tmp")
		if c == nil || c.AgentKind != want || c.CallerRole != role {
			t.Fatalf("role %q: expected AgentKind=%q, got %+v", role, want, c)
		}
	}

	// Control characters are stripped and values are capped.
	clearCallerEnv(t)
	t.Setenv("ROAMI_SESSION_LABEL", "bad\x1b[31mlabel"+strings.Repeat("x", 300))
	c := resolveCallerContext(env, connector, "cli:ai", "/tmp")
	if c == nil || strings.ContainsRune(c.SessionLabel, 0x1b) || len([]rune(c.SessionLabel)) > maxCallerFieldRunes {
		t.Fatalf("expected sanitized label, got %+v", c)
	}
}
