package sessmeta

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	metadb "github.com/ybz21/Roami/internal/storage"
)

type dormantTestAgent struct {
	agent.Agent
	dir string
}

func (dormantTestAgent) Kind() string                    { return "dormant-test" }
func (a dormantTestAgent) ConversationDir(string) string { return a.dir }

func TestDormantIncludesAllRestartEpochs(t *testing.T) {
	s, _ := newTestStore(t, nil)
	db, err := s.db()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	agent.Register(dormantTestAgent{dir: dir})

	_, err = db.Exec(`INSERT INTO sessions (id,status,died_reason,died_at,tmux_epoch,boot_id,home_dir,initial_cwd)
		VALUES ('old','dead','host-restart','2026-07-10','old',NULL,'',?),
		       ('legacy','dead','host-restart','2026-07-11',NULL,NULL,?,NULL),
		       ('booted','dead','host-restart','2026-07-12',NULL,'boot-2',?,NULL),
		       ('fallback','dead','host-restart','2026-07-13','old',NULL,?,NULL),
		       ('killed','dead','killed','2026-07-14','old',NULL,?,NULL),
		       ('superseded','dead','host-restart','2026-07-15','old',NULL,?,NULL)`,
		dir, dir, dir, filepath.Join(dir, "deleted"), dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET agent_kind='dormant-test', agent_session_uuid='sample' WHERE id='fallback';
		UPDATE sessions SET restored_from='superseded' WHERE id='booted';`); err != nil {
		t.Fatal(err)
	}
	// Newer rows already missing their directories cannot crowd older recoverable rows out of the list.
	_, err = db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<5100)
		INSERT INTO sessions (id,status,died_reason,died_at,tmux_epoch,home_dir)
		SELECT 'missing-'||i,'dead','host-restart','2026-07-25','new',? FROM n`, filepath.Join(dir, "deleted"))
	if err != nil {
		t.Fatal(err)
	}

	s.ReconcileServerGone()
	got := s.Dormant()
	if len(got) != 4 {
		t.Fatalf("expected four recoverable sessions across epochs, got %+v", got)
	}
	for i, id := range []string{"fallback", "booted", "legacy", "old"} {
		if got[i].Session != id || got[i].RecoveryPath != dir {
			t.Fatalf("dormant row %d = %+v, want %s in %s", i, got[i], id, dir)
		}
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&count); err != nil || count != 5106 {
		t.Fatalf("reconcile/list changed ledger size: %d, %v", count, err)
	}
}

func TestDormantPruneFailsClosedAndRevalidates(t *testing.T) {
	s, _ := newTestStore(t, nil)
	db, err := s.db()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	stale := filepath.Join(dir, "stale")
	loop := filepath.Join(dir, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO sessions (id,status,died_reason,died_at,tmux_epoch,home_dir)
		VALUES ('stale','dead','host-restart','2026-07-01T12:00:00Z','first',?),
		       ('reachable','dead','host-restart','2026-07-01T12:00:00Z','first',?),
		       ('linked','dead','host-restart','2026-07-01T12:00:00Z','first',?),
		       ('plugin-owned','dead','host-restart','2026-07-01T12:00:00Z','first',?),
		       ('agent','dead','host-restart','2026-07-01T12:00:00Z','first',?),
		       ('hosted','dead','host-restart','2026-07-01T12:00:00Z','first',?),
		       ('seen','dead','host-restart','2026-07-01T12:00:00Z','second',?),
		       ('unavailable','dead','host-restart','2026-07-01T12:00:00Z','second',?),
		       ('probe-error','dead','host-restart','2026-07-01T12:00:00Z','second',?),
		       ('boundary','dead','host-restart','2026-07-22T08:00:00+08:00','second',?),
		       ('legacy','dead','host-restart','unknown',NULL,?),
		       ('live','live',NULL,NULL,NULL,?),
		       ('killed','dead','killed','2026-07-01T12:00:00Z','first',?)`,
		stale, dir, stale, stale, stale, stale, stale, filepath.Join(loop, "child"),
		filepath.Join(dir, "file", "child"), stale, stale, stale, stale)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET agent_session_uuid='unknown' WHERE id='agent';
		UPDATE sessions SET restored_from='linked' WHERE id='live';
		INSERT INTO plugin_sessions (session,plugin,status) VALUES ('plugin-owned','fixture','running');
		UPDATE sessions SET backend='native',boot_id='boot-1' WHERE id='hosted'`); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 7, 22, 0, 0, 0, 0, time.UTC)
	observe := func() (DormantObservations, error) {
		return DormantObservations{Live: map[string]bool{"seen": true}}, nil
	}
	preview, err := s.PruneDormant(cutoff, "", observe)
	if err != nil || len(preview.Candidates) != 1 || preview.Candidates[0].ID != "stale" || len(preview.Batches) != 4 {
		t.Fatalf("unexpected preview: %+v, %v", preview, err)
	}
	release, err := s.LockRecovery(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.PruneDormant(cutoff, preview.Token, observe)
	release()
	if err == nil {
		t.Fatal("apply succeeded while a recovery held the lease")
	}
	if err := os.Mkdir(stale, 0700); err != nil {
		t.Fatal(err)
	}
	recheck, err := s.PruneDormant(cutoff, preview.Token, observe)
	if err != nil || recheck.Removed != 0 {
		t.Fatalf("directory came back before apply: %+v, %v", recheck, err)
	}
	if err := os.Remove(stale); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(dir, "also-missing")
	if _, err := db.Exec("UPDATE sessions SET home_dir=? WHERE id='stale'", second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PruneDormant(cutoff, preview.Token, observe); err == nil {
		t.Fatal("changed candidate accepted with a stale preview")
	}
	preview, err = s.PruneDormant(cutoff, "", observe)
	if err != nil {
		t.Fatal(err)
	}
	migration := filepath.Join(s.HomeDir, "storage-migration.json")
	if err := os.WriteFile(migration, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = s.PruneDormant(cutoff, preview.Token, observe)
	if err == nil {
		t.Fatal("apply succeeded during an interrupted storage migration")
	}
	if err := os.Remove(migration); err != nil {
		t.Fatal(err)
	}
	var probes int
	offline := errors.New("tmux probe failed")
	_, err = s.PruneDormant(cutoff, preview.Token, func() (DormantObservations, error) {
		probes++
		if probes > 1 {
			return DormantObservations{}, offline
		}
		return observe()
	})
	if !errors.Is(err, offline) {
		t.Fatalf("expected apply to surface runtime observation failure: %v", err)
	}
	if _, ok := s.Get("stale"); !ok {
		t.Fatal("row deleted after migration or observation failure")
	}
	probes = 0
	_, err = s.PruneDormant(cutoff, preview.Token, func() (DormantObservations, error) {
		probes++
		observed, _ := observe()
		if probes > 1 {
			observed.Managed = map[string]bool{"stale": true}
		}
		return observed, nil
	})
	if err == nil || probes != 2 {
		t.Fatalf("apply accepted ownership added after preview: %d probes, %v", probes, err)
	}
	if _, ok := s.Get("stale"); !ok {
		t.Fatal("row was deleted after a managed receipt appeared")
	}
	applied, err := s.PruneDormant(cutoff, preview.Token, observe)
	if err != nil || applied.Removed != 1 || applied.Backup == "" {
		t.Fatalf("apply result: %+v, %v", applied, err)
	}
	if _, ok := s.Get("stale"); ok {
		t.Fatal("stale candidate still present after apply")
	}
	for _, id := range []string{"reachable", "linked", "plugin-owned", "agent", "hosted", "seen", "unavailable", "probe-error", "boundary", "legacy", "live", "killed"} {
		if _, ok := s.Get(id); !ok {
			t.Errorf("protected %s was deleted", id)
		}
	}
	snapshot, err := sql.Open("sqlite", "file:"+applied.Backup+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var copied string
	if err := snapshot.QueryRow("SELECT home_dir FROM sessions WHERE id='stale'").Scan(&copied); err != nil || copied != second {
		t.Fatalf("backup lacks pruned row: %q, %v", copied, err)
	}
	again, err := s.PruneDormant(cutoff, preview.Token, observe)
	if err != nil || again.Removed != 0 || again.Backup != "" {
		t.Fatalf("repeat apply changed the ledger: %+v, %v", again, err)
	}
}

func TestDormantPruneOnUnmigratedDatabase(t *testing.T) {
	s, _ := newTestStore(t, nil)
	path := s.path()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	_, err = raw.Exec(`CREATE TABLE sessions(id TEXT PRIMARY KEY, status TEXT, died_reason TEXT);
		INSERT INTO sessions VALUES('legacy','dead','host-restart')`)
	if err != nil {
		t.Fatal(err)
	}
	observe := func() (DormantObservations, error) { return DormantObservations{}, nil }
	if _, err := s.PruneDormant(s.Now(), "", observe); err == nil {
		t.Fatal("expected preview to report the incompatible schema")
	}
	if _, err := s.PruneDormant(s.Now(), "stale-token", observe); err == nil {
		t.Fatal("expected apply to report the incompatible schema")
	}
	var count int
	if err := raw.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&count); err != nil || count != 1 {
		t.Fatalf("unmigrated data changed: %d, %v", count, err)
	}
	if err := raw.QueryRow("SELECT COUNT(*) FROM sqlite_master").Scan(&count); err != nil || count != 2 {
		t.Fatalf("preview altered schema: %d, %v", count, err)
	}
}

func TestDormantPruneRejectsChangesAfterBackup(t *testing.T) {
	s, _ := newTestStore(t, nil)
	db, err := s.db()
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	_, err = db.Exec(`INSERT INTO sessions(id,status,died_reason,died_at,home_dir,label)
		VALUES ('a','dead','host-restart','2026-07-01T00:00:00Z',?,'same'),
		       ('b','dead','host-restart','2026-07-01T00:00:00Z',?,'before')`, missing, missing)
	if err != nil {
		t.Fatal(err)
	}
	observe := func() (DormantObservations, error) { return DormantObservations{}, nil }
	preview, err := s.PruneDormant(s.Now(), "", observe)
	if err != nil || len(preview.Candidates) != 2 {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	probes := 0
	_, err = s.PruneDormant(s.Now(), preview.Token, func() (DormantObservations, error) {
		probes++
		if probes == 2 {
			// The post-backup observation must run before SQLite takes its writer lock.
			independent, err := sql.Open("sqlite", db.Path())
			if err != nil {
				return DormantObservations{}, err
			}
			defer independent.Close()
			if _, err := independent.Exec("UPDATE sessions SET label='after' WHERE id='b'"); err != nil {
				return DormantObservations{}, err
			}
		}
		return observe()
	})
	if err == nil || !strings.Contains(err.Error(), "的台账在备份后发生变化") || probes != 2 {
		t.Fatalf("expected a post-backup row conflict outside the writer lock, got %d probes, %v", probes, err)
	}
	if _, ok := s.Get("a"); !ok {
		t.Fatal("deletion before the conflict was not rolled back")
	}
	if row, ok := s.Get("b"); !ok || row.Label != "after" {
		t.Fatalf("current label lost: %+v", row)
	}
	snapshots, err := filepath.Glob(db.Path() + ".bak-*")
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("backup files: %v, %v", snapshots, err)
	}
	snapshot, err := metadb.OpenReadOnly(snapshots[0])
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var saved string
	if err := snapshot.QueryRow("SELECT label FROM sessions WHERE id='b'").Scan(&saved); err != nil || saved != "before" {
		t.Fatalf("backup changed: %q, %v", saved, err)
	}

}

func TestRecordRevivalPreservesExistingSessionIdentity(t *testing.T) {
	s, _ := newTestStore(t, map[string]string{"existing": "$1"})
	s.Epoch = func() string { return "77" }
	dir := t.TempDir()
	if err := s.Put(Row{Session: "existing", CreatedBy: "new", InitialCwd: dir}); err != nil {
		t.Fatal(err)
	}
	err := s.RecordRevival(Row{Session: "older"}, "existing", dir, "restored", s.Now())
	if err == nil {
		t.Fatal("unrelated live session was accepted as an adoption placeholder")
	}
	row, ok := s.Get("existing")
	if !ok || row.CreatedBy != "new" || row.InitialCwd != dir {
		t.Fatalf("existing session changed: %+v", row)
	}
}

func TestDormantPruneUsesLiteralPercentPath(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, "missing")
	cutoff := time.Date(2026, 7, 22, 0, 0, 0, 0, time.UTC)
	observe := func() (DormantObservations, error) { return DormantObservations{}, nil }
	for _, name := range []string{"instance with space", "instance%20with%20space"} {
		s := New(filepath.Join(root, name))
		db, err := s.db()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = metadb.Discard(db.Path()) })
		_, err = db.Exec(`INSERT INTO sessions(id,status,died_reason,died_at,home_dir,label)
			VALUES ('same-id','dead','host-restart','2026-07-01T00:00:00Z',?,?)`, stale, name)
		if err != nil {
			t.Fatal(err)
		}
	}
	store := New(filepath.Join(root, "instance%20with%20space"))
	preview, err := store.PruneDormant(cutoff, "", observe)
	if err != nil || len(preview.Candidates) != 1 || preview.Database != store.path() {
		t.Fatalf("preview resolved another database: %+v, %v", preview, err)
	}
	applied, err := store.PruneDormant(cutoff, preview.Token, observe)
	if err != nil || applied.Removed != 1 {
		t.Fatalf("apply: %+v, %v", applied, err)
	}
	if _, ok := store.Get("same-id"); ok {
		t.Fatal("literal database still contains candidate")
	}
	decoy := New(filepath.Join(root, "instance with space"))
	if row, ok := decoy.Get("same-id"); !ok || row.Label != "instance with space" {
		t.Fatalf("decoded path was changed: %+v", row)
	}
	snapshot, err := metadb.OpenReadOnly(applied.Backup)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var label string
	if err := snapshot.QueryRow("SELECT label FROM sessions WHERE id='same-id'").Scan(&label); err != nil || label != "instance%20with%20space" {
		t.Fatalf("backup came from another database: %q, %v", label, err)
	}
}

func TestRecordRevivalPreservesParentLineage(t *testing.T) {
	s, _ := newTestStore(t, map[string]string{"child-new": "$1", "parent-new": "$2", "child2-new": "$3"})
	s.Epoch = func() string { return "2000" }
	dir := t.TempDir()
	db, err := s.db()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sessions(id,parent_id,status,died_reason,died_at,home_dir,project_id,label) VALUES
		('parent-old',NULL,'dead','host-restart','2026-07-01T00:00:00Z',?,'proj-1','Parent'),
		('child-old','parent-old','dead','host-restart','2026-07-01T00:00:01Z',?,'proj-1','Child'),
		('child2-old','parent-old','dead','host-restart','2026-07-01T00:00:02Z',?,'proj-1','Child2')`,
		dir, dir, dir); err != nil {
		t.Fatal(err)
	}
	// Revive child first while parent is still dormant.
	childRow, ok := s.Get("child-old")
	if !ok || childRow.Parent != "parent-old" {
		t.Fatalf("child-old lookup = %+v", childRow)
	}
	started := time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC)
	if err := s.RecordRevival(childRow, "child-new", dir, "Child", started); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("child-new"); got.Parent != "parent-old" || got.ProjectID != "proj-1" {
		t.Fatalf("child-new should keep parent-old and project_id, got %+v", got)
	}
	// Now revive parent: already-revived live child should re-parent to parent-new.
	parentRow, _ := s.Get("parent-old")
	if err := s.RecordRevival(parentRow, "parent-new", dir, "Parent", started.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("child-new"); got.Parent != "parent-new" {
		t.Fatalf("child-new should re-parent to parent-new after parent revives, got %+v", got)
	}
	// Reviving second child after parent already revived should point directly to parent-new.
	child2Row, _ := s.Get("child2-old")
	if err := s.RecordRevival(child2Row, "child2-new", dir, "Child2", started.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("child2-new"); got.Parent != "parent-new" || got.ProjectID != "proj-1" {
		t.Fatalf("child2-new should follow restored parent-new, got %+v", got)
	}
}

func TestDormantPruneProtectsRuntimeOnlyTeamSessions(t *testing.T) {
	s, _ := newTestStore(t, nil)
	meta, err := s.db()
	if err != nil {
		t.Fatal(err)
	}
	paths, err := metadb.ResolvePaths(s.HomeDir, s.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(paths.Database, "agents", "runtime.db")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	runtime, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	if _, err := runtime.Exec(`CREATE TABLE schema_meta(version INTEGER);
		INSERT INTO schema_meta VALUES(41);
		CREATE TABLE swarm_member_instances(id TEXT,conversation_id TEXT);
		CREATE TABLE native_sessions(id TEXT,conversation_id TEXT);
		CREATE TABLE swarm_member_provider_generations(session_id TEXT);
		INSERT INTO swarm_member_instances VALUES('member-instance','conversation');
		INSERT INTO native_sessions VALUES('native-session','conversation');
		INSERT INTO swarm_member_provider_generations VALUES('provider-session');`); err != nil {
		t.Fatal(err)
	}
	if err := paths.Register(metadb.DatabaseDescriptor{
		ID: "agent-runtime", Kind: "agent", Owner: "python-agent", Path: path, State: "ready",
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"member-instance", "native-session", "provider-session", "later", "orphan"} {
		if _, err := meta.Exec(`INSERT INTO sessions(id,status,died_reason,died_at,home_dir)
			VALUES(?,'dead','host-restart','2026-01-01T00:00:00Z',?)`, id, filepath.Join(t.TempDir(), "missing")); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	observe := func() (DormantObservations, error) { return DormantObservations{}, nil }
	plan, err := s.PruneDormant(cutoff, "", observe)
	if err != nil || len(plan.Candidates) != 2 || plan.Candidates[0].ID != "later" || plan.Candidates[1].ID != "orphan" {
		t.Fatalf("runtime-only IDs were not protected: %+v (%v)", plan.Candidates, err)
	}
	probes := 0
	_, err = s.PruneDormant(cutoff, plan.Token, func() (DormantObservations, error) {
		probes++
		if probes == 2 {
			_, err := runtime.Exec("INSERT INTO swarm_member_provider_generations VALUES('later')")
			return DormantObservations{}, err
		}
		return observe()
	})
	if err == nil {
		t.Fatal("apply accepted a newly bound session against a stale preview")
	}
	plan, err = s.PruneDormant(cutoff, "", observe)
	if err != nil || len(plan.Candidates) != 1 || plan.Candidates[0].ID != "orphan" {
		t.Fatalf("rechecked candidates: %v (%v)", plan.Candidates, err)
	}
	applied, err := s.PruneDormant(cutoff, plan.Token, observe)
	if err != nil || applied.Removed != 1 {
		t.Fatalf("apply failed: %+v (%v)", applied, err)
	}
}
