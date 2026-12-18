package sessmeta

import (
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s := New(t.TempDir())
	s.Now = func() time.Time { return time.Date(2026, 7, 28, 11, 13, 0, 0, time.UTC) }
	return s
}

func TestPutParentChildren(t *testing.T) {
	s := newTestStore(t)
	if err := s.Put(Row{Session: "kid", Parent: "dad", CreatedBy: "fork", InitialCwd: "/repo"}); err != nil {
		t.Fatal(err)
	}
	if got := s.Parent("kid"); got != "dad" {
		t.Fatalf("Parent = %q, want dad", got)
	}
	if got := s.Children("dad"); len(got) != 1 || got[0] != "kid" {
		t.Fatalf("Children = %v, want [kid]", got)
	}
	all := s.All()
	if r, ok := all["kid"]; !ok || r.Parent != "dad" || r.InitialCwd != "/repo" || r.CreatedBy != "fork" {
		t.Fatalf("All = %+v", all)
	}
	if got, ok := s.Get("kid"); !ok || got.Backend != "native" {
		t.Fatalf("default backend should be native, got %+v", got)
	}
}

func TestParentWithoutOwnRowKeepsTree(t *testing.T) {
	s := newTestStore(t)
	if err := s.Put(Row{Session: "kid", Parent: "dad", CreatedBy: "fork"}); err != nil {
		t.Fatal(err)
	}
	if got := s.All()["kid"].Parent; got != "dad" {
		t.Fatalf("父没有自己的行时也该挂在它下面，got %q", got)
	}
}

func TestPutRejectsEmptySession(t *testing.T) {
	s := newTestStore(t)
	if err := s.Put(Row{Session: ""}); err == nil {
		t.Fatal("会话名为空必须报错")
	}
}

func TestRenameMovesKey(t *testing.T) {
	s := newTestStore(t)
	if err := s.Put(Row{Session: "kid", Parent: "dad"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Row{Session: "dad", CreatedBy: "new"}); err != nil {
		t.Fatal(err)
	}
	if err := s.OnRename("dad", "dad-v2"); err != nil {
		t.Fatal(err)
	}
	if got := s.Parent("kid"); got != "dad-v2" {
		t.Fatalf("改名后 Parent = %q, want dad-v2", got)
	}
	if got := s.Children("dad-v2"); len(got) != 1 || got[0] != "kid" {
		t.Fatalf("改名后 Children = %v", got)
	}
	if got := s.All()["kid"].Parent; got != "dad-v2" {
		t.Fatalf("All 投影 Parent = %q", got)
	}
}

func TestOnKillKeepsHistory(t *testing.T) {
	s := newTestStore(t)
	if err := s.Put(Row{Session: "kid", Parent: "dad"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Row{Session: "dad", CreatedBy: "new", InitialCwd: "/repo"}); err != nil {
		t.Fatal(err)
	}
	if err := s.OnKill("dad"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.All()["dad"]; ok {
		t.Fatal("死会话不该出现在活会话投影里")
	}
	if got := s.All()["kid"].Parent; got != "" {
		t.Fatalf("父死后孩子在投影里应成孤儿，got %q", got)
	}
	if got := s.Parent("kid"); got != "dad" {
		t.Fatalf("表里的来历不该被父亲的死改写，got %q", got)
	}
	hist := s.History(0)
	if len(hist) != 1 || hist[0].Session != "dad" || hist[0].InitialCwd != "/repo" {
		t.Fatalf("死会话应进历史且字段完整: %+v", hist)
	}
	if hist[0].DiedReason != "killed" {
		t.Fatalf("died_reason = %q, want killed", hist[0].DiedReason)
	}
}

func TestPutKeepsColumnsWrittenElsewhere(t *testing.T) {
	s := newTestStore(t)
	if err := s.Put(Row{Session: "kid", CreatedBy: "new"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHome("kid", "/repo/a", "/repo"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLabel("kid", "我的会话"); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Row{Session: "kid", CreatedBy: "fork", Parent: "dad"}); err != nil {
		t.Fatal(err)
	}
	db, err := s.db()
	if err != nil {
		t.Fatal(err)
	}
	var home, repo, label string
	err = db.QueryRow(`SELECT IFNULL(home_dir,''), IFNULL(repo_root,''), IFNULL(label,'')
		FROM sessions WHERE id='kid'`).Scan(&home, &repo, &label)
	if err != nil {
		t.Fatal(err)
	}
	if home != "/repo/a" || repo != "/repo" || label != "我的会话" {
		t.Fatalf("Put 抹掉了别处写的列: home=%q repo=%q label=%q", home, repo, label)
	}
	if got := s.Parent("kid"); got != "dad" {
		t.Fatalf("Put 该更新的列没更新, parent=%q", got)
	}
}

func TestSetHomeOverwritesButBlankKeeps(t *testing.T) {
	s := newTestStore(t)
	if err := s.SetHome("kid", "/first", "/repo"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHome("kid", "/second", ""); err != nil {
		t.Fatal(err)
	}
	db, _ := s.db()
	var home, repo string
	db.QueryRow(`SELECT IFNULL(home_dir,''), IFNULL(repo_root,'') FROM sessions WHERE id='kid'`).Scan(&home, &repo)
	if home != "/second" {
		t.Fatalf("显式改钉应当覆盖, got %q", home)
	}
	if repo != "/repo" {
		t.Fatalf("传空不该清掉已有的 repo_root: %q", repo)
	}
}

func TestHostGoneMarksLiveRowsDormant(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()
	for _, n := range []string{"a", "b"} {
		if err := s.Put(Row{Session: n, Backend: "native", HostInstanceID: "host-1", InitialCwd: dir}); err != nil {
			t.Fatal(err)
		}
	}
	s.ReconcileHost("native", "host-1", map[string]bool{"a": true, "b": true})
	seen := s.Now().Format(time.RFC3339)
	s.Now = func() time.Time { return time.Date(2026, 7, 29, 9, 0, 0, 0, time.UTC) }

	s.ReconcileHostGone("native", "host-1", "boot-1")

	if live := s.All(); len(live) != 0 {
		t.Fatalf("host 没了不该还有活行: %+v", live)
	}
	hist := s.History(0)
	if len(hist) != 2 {
		t.Fatalf("两行都该进历史，got %+v", hist)
	}
	for _, r := range hist {
		if r.DiedReason != "host-restart" {
			t.Fatalf("%s died_reason = %q, want host-restart", r.Session, r.DiedReason)
		}
		if r.DiedAt != seen {
			t.Fatalf("%s died_at = %q, want 最后一次看见 %q", r.Session, r.DiedAt, seen)
		}
	}
	if got := s.Dormant(); len(got) != 2 {
		t.Fatalf("host 没了之后休眠列表就该有它们，got %+v", got)
	}
	s.ReconcileHostGone("native", "host-1", "boot-1")
	if len(s.History(0)) != 2 || len(s.Dormant()) != 2 {
		t.Fatalf("重复收敛不该改变结果: %+v", s.History(0))
	}

	// Killing a live native session whose ledger row was already marked host-restart must also
	// clear its dormancy instead of leaving it in Dormant().
	if err := s.OnKill("a"); err != nil {
		t.Fatalf("OnKill(a): %v", err)
	}
	got, ok := s.Get("a")
	if !ok || got.Status != "dead" || got.DiedReason != "killed" || got.DiedAt != seen {
		t.Fatalf("OnKill on dormant row = %+v (ok=%v), want dead/killed preserving died_at=%q", got, ok, seen)
	}
	if dormant := s.Dormant(); len(dormant) != 1 || dormant[0].Session != "b" {
		t.Fatalf("killed dormant row stayed in Dormant(): %+v", dormant)
	}
}

func TestReconcileHostRestartAliveHealsOnlyMatchingHostRestartRows(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()
	for _, r := range []Row{
		{Session: "alive-healed", Backend: "native", HostInstanceID: "host-1", InitialCwd: dir},
		{Session: "killed-stays-dead", Backend: "native", HostInstanceID: "host-1", InitialCwd: dir},
		{Session: "other-host", Backend: "native", HostInstanceID: "host-2", InitialCwd: dir},
	} {
		if err := s.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.OnKill("killed-stays-dead"); err != nil {
		t.Fatal(err)
	}
	s.ReconcileHostGone("native", "host-1", "boot-1")
	s.ReconcileHostGone("native", "host-2", "boot-1")

	s.ReconcileHostRestartAlive("native", "host-1", []string{"alive-healed", "killed-stays-dead", "other-host"})

	healed, err := s.Lookup("alive-healed")
	if err != nil || healed.Status != "live" || healed.DiedReason != "" || healed.DiedAt != "" {
		t.Fatalf("alive-healed = %+v (err=%v), want live", healed, err)
	}
	killed, err := s.Lookup("killed-stays-dead")
	if err != nil || killed.Status != "dead" || killed.DiedReason != "killed" {
		t.Fatalf("killed-stays-dead = %+v (err=%v), want dead/killed", killed, err)
	}
	other, err := s.Lookup("other-host")
	if err != nil || other.Status != "dead" || other.DiedReason != "host-restart" {
		t.Fatalf("other-host = %+v (err=%v), want dead/host-restart", other, err)
	}
}

func TestSessionProjectPersistence(t *testing.T) {
	s := newTestStore(t)
	db, err := s.db()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects(id,dir,origin) VALUES ('proj-a','/repos/a','user')`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHome("s1", "/repos/a/.worktrees/feat", "/repos/a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Row{Session: "s1", CreatedBy: "test", InitialCwd: "/repos/a/.worktrees/feat"}); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get("s1")
	if !ok || got.ProjectID != "proj-a" {
		t.Fatalf("SetHome should auto-fill project_id and Put should preserve it, got %+v", got)
	}
	if err := s.SetProject("s2", "proj-a"); err != nil {
		t.Fatal(err)
	}
	lineage := s.Lineage()
	if lineage["s1"].ProjectID != "proj-a" || lineage["s2"].ProjectID != "proj-a" {
		t.Fatalf("Lineage should expose project_id, got %+v", lineage)
	}
}
