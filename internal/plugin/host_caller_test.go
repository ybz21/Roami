package plugin

import (
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/runtime"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

func TestResolveCallerContext(t *testing.T) {
	homeDir := t.TempDir()
	dataDir := filepath.Join(homeDir, ".roami")
	env := NewEnv(runtime.Runtime{HomeDir: homeDir, DataDir: dataDir})

	meta := sessmeta.New(homeDir)
	meta.DataDir = dataDir
	if err := meta.Put(sessmeta.Row{
		Session: "2026-1229-1827-1b08",
		Label:   "PR5770冲突解决",
	}); err != nil {
		t.Fatalf("meta.Put: %v", err)
	}
	if err := meta.SetAgentKind("2026-1229-1827-1b08", "claude"); err != nil {
		t.Fatalf("meta.SetAgentKind: %v", err)
	}

	// 1. Non-CLI actors must return nil even when env vars are set.
	t.Setenv("ROAMI_SESSION", "2026-1229-1827-1b08")
	t.Setenv("ROAMI_AGENT_KIND", "codex")
	for _, nonCLI := range []string{"web:ui", "scheduler:plugind", "watcher:plugind", "plugin:roam.cron"} {
		if got := resolveCallerContext(env, nonCLI, "/tmp"); got != nil {
			t.Fatalf("expected nil caller for actor=%q, got %+v", nonCLI, got)
		}
	}

	// 2. CLI actor with ROAMI_SESSION hydrates label and authoritative AgentKind from sessmeta.
	t.Setenv("ROAMI_SWARM_ID", "sw-1")
	t.Setenv("ROAMI_MEMBER_ID", "reviewer")
	got := resolveCallerContext(env, "cli:ai", "/tmp")
	if got == nil {
		t.Fatalf("expected non-nil caller for cli actor")
	}
	if got.SessionID != "2026-1229-1827-1b08" || got.SessionLabel != "PR5770冲突解决" || got.AgentKind != "claude" || got.SwarmID != "sw-1" || got.MemberID != "reviewer" {
		t.Fatalf("unexpected caller from ROAMI_SESSION + sessmeta: %+v", got)
	}

	// 3. Worktree path fallback when ROAMI_SESSION is empty.
	t.Setenv("ROAMI_SESSION", "")
	t.Setenv("ROAMI_AGENT_KIND", "")
	t.Setenv("ROAMI_SWARM_ID", "")
	t.Setenv("ROAMI_MEMBER_ID", "")
	t.Setenv("ROAMI_AGENT_CALLER_ROLE", "")
	wt := resolveCallerContext(env, "cli:ai", "/repo/.worktrees/2026-1229-1827-1b08")
	if wt == nil || wt.SessionID != "2026-1229-1827-1b08" || wt.SessionLabel != "PR5770冲突解决" || wt.AgentKind != "claude" {
		t.Fatalf("expected worktree fallback caller, got %+v", wt)
	}

	// 4. Home Personal Agent caller role maps to AgentKind="home".
	t.Setenv("ROAMI_AGENT_CALLER_ROLE", "main")
	homeCaller := resolveCallerContext(env, "cli:ai", "/tmp")
	if homeCaller == nil || homeCaller.AgentKind != "home" || homeCaller.CallerRole != "main" {
		t.Fatalf("expected home agent caller, got %+v", homeCaller)
	}
}
