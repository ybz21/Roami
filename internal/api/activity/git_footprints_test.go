package activity

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/storage"

	"github.com/ybz21/Roami/internal/worktree"
)

func TestGitFootprintsBackfillIsDurableAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Now().Unix()
	commits := []worktree.ActivityCommit{{OID: "recent", At: now}, {OID: "old", At: time.Now().AddDate(0, 0, -500).Unix()}}
	s := NewGitFootprintStore(dir)
	if err := s.Import(ctx, commits); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, commits); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM git_commits`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("archive count=%d err=%v", n, err)
	}
	s.db.Close()
	s = NewGitFootprintStore(dir)
	defer s.db.Close()
	recent, err := s.Recent(ctx)
	if err != nil || len(recent) != 1 || recent[0].OID != "recent" {
		t.Fatalf("reopened history=%v err=%v", recent, err)
	}
	if err := s.Import(ctx, nil); err != nil {
		t.Fatal(err)
	}
	recent, err = s.Recent(ctx)
	if err != nil || len(recent) != 1 {
		t.Fatalf("history lost after empty scan: %v %v", recent, err)
	}
}

func TestGitFootprintsImportRollsBackOnCancellation(t *testing.T) {
	s := NewGitFootprintStore(t.TempDir())
	defer s.db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Import(ctx, []worktree.ActivityCommit{{OID: "cancelled", At: time.Now().Unix()}}); err == nil {
		t.Fatal("expected cancellation error")
	}
	recent, err := s.Recent(context.Background())
	if err != nil || len(recent) != 0 {
		t.Fatalf("cancelled import wrote history: %v %v", recent, err)
	}
}

func TestGitFootprintsReportsUnwritableArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewGitFootprintStore(path)
	if err := s.Import(context.Background(), nil); err == nil {
		t.Fatal("expected archive error")
	}
}

func TestGitFootprintsUpgradesLegacyArchiveWithoutChangingCounts(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "ai-footprints.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE git_commits(oid TEXT PRIMARY KEY, at INTEGER NOT NULL); INSERT INTO git_commits VALUES ('existing', 12345)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	p, _ := storage.ResolvePaths(dir, dir)
	if err := p.MigrateLayout(true); err != nil {
		t.Fatal(err)
	}
	s := NewGitFootprintStore(dir)
	defer s.db.Close()
	commit := worktree.ActivityCommit{OID: "existing", At: 12345, Repo: "/projects/app", Subject: "Fix login"}
	for i := 0; i < 2; i++ {
		if err := s.Import(context.Background(), []worktree.ActivityCommit{commit}); err != nil {
			t.Fatal(err)
		}
	}
	records, err := s.Day(context.Background(), 12345, 12346)
	if err != nil || len(records) != 1 || records[0].Subject != "Fix login" || records[0].Repo != "/projects/app" {
		t.Fatalf("upgraded day=%v err=%v", records, err)
	}
	next, err := s.Day(context.Background(), 12346, 12347)
	if err != nil || len(next) != 0 {
		t.Fatalf("day boundary=%v err=%v", next, err)
	}
}

func TestGitFootprintsMigratesStep1LegacyDBToAddIsMergeAndDetectsMergeCommits(t *testing.T) {
	dir := t.TempDir()
	paths, err := storage.ResolvePaths(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	// Simulate an existing DB that already ran Step 1 (no is_merge column yet).
	oldDB, err := storage.OpenManaged(paths, storage.DatabaseDescriptor{
		ID: "git-archive", Kind: "archive", Path: paths.ArchivePath(), Owner: "git-archive",
	}, []storage.Step{{
		Version: 1,
		Name:    "git-archive",
		SQL:     `CREATE TABLE IF NOT EXISTS git_commits (oid TEXT PRIMARY KEY, at INTEGER NOT NULL, repo TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '')`,
	}}, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oldDB.DB.Exec(`INSERT INTO git_commits (oid, at, repo, subject) VALUES ('legacy-oid', 1700000000, '/old', 'Legacy commit')`); err != nil {
		t.Fatal(err)
	}
	_ = oldDB.DB.Close()

	// Re-open with NewGitFootprintStore: Step 2 must safely detect missing is_merge via PRAGMA table_info and ALTER TABLE.
	s := NewGitFootprintStore(dir)
	defer s.db.Close()
	if s.err != nil {
		t.Fatalf("NewGitFootprintStore migration failed: %v", s.err)
	}
	recs, err := s.CommitsSince(context.Background(), 0)
	if err != nil || len(recs) != 1 || recs[0].OID != "legacy-oid" || recs[0].IsMerge {
		t.Fatalf("migrated legacy record unexpected: %+v err=%v", recs, err)
	}

	// Build a real git repo with a merge commit (2 parents) and regular commits.
	repoDir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		env := make([]string, 0, len(os.Environ())+4)
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "GIT_") {
				continue
			}
			env = append(env, kv)
		}
		cmd.Env = append(env,
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "initial")

	runGit("checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repoDir, "b.txt"), []byte("2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "b.txt")
	runGit("commit", "-m", "feature work")

	runGit("checkout", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "c.txt"), []byte("3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "c.txt")
	runGit("commit", "-m", "main work")

	runGit("merge", "--no-ff", "feature", "-m", "Merge feature")
	mergeOID := runGit("rev-parse", "HEAD")

	collected, err := CollectRepoCommits(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("CollectRepoCommits: %v", err)
	}
	if len(collected) != 4 {
		t.Fatalf("expected 4 commits, got %d", len(collected))
	}
	// Also test Import() merge auto-detection on worktree.ActivityCommit.
	wtCommits := make([]worktree.ActivityCommit, 0, len(collected))
	for _, c := range collected {
		wtCommits = append(wtCommits, worktree.ActivityCommit{OID: c.OID, At: c.At, Repo: c.Repo, Subject: c.Subject})
	}
	if err := s.Import(context.Background(), wtCommits); err != nil {
		t.Fatalf("Import: %v", err)
	}
	stored, err := s.CommitsSince(context.Background(), 0)
	if err != nil {
		t.Fatalf("CommitsSince: %v", err)
	}
	mergeCount := 0
	for _, c := range stored {
		if c.OID == mergeOID {
			if !c.IsMerge {
				t.Fatalf("expected merge commit %s to have IsMerge=true", mergeOID)
			}
			mergeCount++
		} else if c.IsMerge {
			t.Fatalf("expected non-merge commit %s to have IsMerge=false", c.OID)
		}
	}
	if mergeCount != 1 {
		t.Fatalf("expected 1 merge commit marked, got %d", mergeCount)
	}
}
