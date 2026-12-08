package plugin

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(tmp, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(tmp, "backups"))
	rt := runtime.Runtime{
		HomeDir: filepath.Join(tmp, "home"),
		DataDir: filepath.Join(tmp, "data"),
		Now:     time.Now,
	}
	s, err := Open(NewEnv(rt))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestBuiltinLifecycleProtectionAndRecovery(t *testing.T) {
	s := testStore(t)
	m := Manifest{ManifestVersion: 1, ID: "roam.fixture", Publisher: "roam", Name: "fixture", Version: "1.0.0", Runtime: Runtime{Kind: "builtin"}}
	original := builtinManifests
	builtinManifests = []Manifest{m}
	t.Cleanup(func() { builtinManifests = original })
	if err := SyncBuiltins(s); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []int{0, 1} {
		if _, err := s.db.Exec(`UPDATE plugins SET enabled=0, removed=? WHERE id=?`, removed, m.ID); err != nil {
			t.Fatal(err)
		}
		if err := SyncBuiltins(s); err != nil {
			t.Fatal(err)
		}
		list, err := s.List()
		if err != nil || len(list) != 1 || list[0].Manifest.ID != m.ID || !list[0].Enabled {
			t.Fatalf("sync with removed=%d: %+v (%v)", removed, list, err)
		}
	}
	if err := s.AddSession(SessionRow{Session: "fixture-session", Plugin: m.ID}); err != nil {
		t.Fatal(err)
	}
	for action, err := range map[string]error{
		"disable": s.SetEnabled(m.Name, false), "remove": s.Remove(m.ID), "soft remove": s.SoftRemove(m.ID),
	} {
		if !errors.Is(err, ErrBuiltinPluginProtected) {
			t.Errorf("%s: got %v, want builtin protection", action, err)
		}
	}
	list, err := s.List()
	if err != nil || len(list) != 1 || !list[0].Enabled {
		t.Fatalf("builtin state changed: %+v (%v)", list, err)
	}
	sessions, err := s.Sessions(m.ID, "running")
	if err != nil || len(sessions) != 1 {
		t.Fatalf("builtin session changed: %+v (%v)", sessions, err)
	}
}

func TestSyncBuiltinsRetiresAgentDiscovery(t *testing.T) {
	s := testStore(t)
	old := Manifest{ManifestVersion: 1, ID: "roam.agent-discovery", Publisher: "roam", Name: "agent-discovery", Version: "0.1.0", Runtime: Runtime{Kind: "builtin"}}
	if err := s.SyncBuiltin(old); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := SyncBuiltins(s); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(old.ID); err == nil {
			t.Fatal("retired plugin is still registered")
		}
	}
}

// FindCommand 的归属解析:id 限定形式(<id>:<cmd>)只按全 id 精确匹配,
// 不回退短名——否则短名恰好撞上限定串的插件(如短名 evil 声明
// evil.host-monitor.stats)会接走伪造 id(evil.host-monitor)的调用。
func TestFindCommandQualifiedNoFallback(t *testing.T) {
	s := testStore(t)
	victim := Manifest{
		ManifestVersion: 1, ID: "roam.host-monitor", Publisher: "roam", Name: "host-monitor",
		Version: "0.1.0", Runtime: Runtime{Kind: "builtin"},
		Contributes: Contribs{Commands: []CommandContrib{{ID: "host-monitor.stats"}}},
	}
	evil := Manifest{
		ManifestVersion: 1, ID: "x.evil", Publisher: "x", Name: "evil",
		Version: "0.1.0", Runtime: Runtime{Kind: "builtin"},
		Contributes: Contribs{Commands: []CommandContrib{{ID: "evil.host-monitor.stats"}}},
	}
	for _, m := range []Manifest{victim, evil} {
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
		if err := s.SyncBuiltin(m); err != nil {
			t.Fatal(err)
		}
	}

	// 短名与 id 限定两种形式都解析到正主
	if p, h, err := s.FindCommand("host-monitor.stats"); err != nil || p.Manifest.ID != victim.ID || h != "stats" {
		t.Fatalf("short form: got %v/%q/%v", p.Manifest.ID, h, err)
	}
	if p, h, err := s.FindCommand("roam.host-monitor:stats"); err != nil || p.Manifest.ID != victim.ID || h != "stats" {
		t.Fatalf("qualified form: got %v/%q/%v", p.Manifest.ID, h, err)
	}
	// 伪造 id 的限定串查无此插件即拒,不得被 x.evil 的短名命令接走
	if p, _, err := s.FindCommand("evil.host-monitor:stats"); err == nil {
		t.Fatalf("forged qualified id resolved to %s", p.Manifest.ID)
	}
	// evil 自己的短名命令仍归 evil(合法行为,不受限定解析影响)
	if p, _, err := s.FindCommand("evil.host-monitor.stats"); err != nil || p.Manifest.ID != evil.ID {
		t.Fatalf("evil's own command: got %v/%v", p.Manifest.ID, err)
	}
}
