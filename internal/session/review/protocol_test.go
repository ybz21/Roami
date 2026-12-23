package sessionreview

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/session/store"
)

func initTestRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gitcontext.ForDirectory(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "main.go")
	run("commit", "-m", "init")
	base, err := Baseline(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, base
}

func TestSubmitRequestAndVerdictFlow(t *testing.T) {
	ctx := context.Background()
	dir, base := initTestRepo(t)
	rt := runtime.Runtime{HomeDir: t.TempDir(), DataDir: t.TempDir()}
	s := Open(rt)

	author := "2026-1223-1000-auth"
	reviewer := "2026-1223-1000-revw"
	pair := Pair{
		Author:    Endpoint{Session: author, Agent: "claude"},
		Reviewer:  Endpoint{Session: reviewer, Agent: "codex"},
		Directory: dir,
		Base:      base,
	}
	if err := s.Bind(ctx, pair); err != nil {
		t.Fatal(err)
	}

	// No changes yet -> ErrNoChanges.
	if _, err := s.SubmitRequest(ctx, author, nil, "check", false, func(to, body string) error {
		t.Fatal("should not send when workspace is clean")
		return nil
	}); err != ErrNoChanges {
		t.Fatalf("expected ErrNoChanges, got %v", err)
	}

	// Make a change and submit request.
	if err := os.WriteFile(filepath.Join(dir, "feature.go"), []byte("package main\nfunc hi() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var deliveredTo, deliveredBody string
	round, err := s.SubmitRequest(ctx, author, nil, "added hi", false, func(to, body string) error {
		deliveredTo, deliveredBody = to, body
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if deliveredTo != reviewer || !strings.Contains(deliveredBody, "[review.request] r1") || !strings.Contains(deliveredBody, "round-1.diff") {
		t.Fatalf("unexpected delivery: to=%s body=%s", deliveredTo, deliveredBody)
	}
	if round.Version == "" {
		t.Fatal("expected non-empty snapshot version")
	}

	// Reviewer replies without 64-char hash -> accepted and forwarded to author.
	var verdictTo, verdictBody string
	if err := s.SubmitVerdict(ctx, author, "changes_requested", "feature.go:2 add doc comment", func(to, body string) error {
		verdictTo, verdictBody = to, body
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if verdictTo != author || !strings.Contains(verdictBody, "[review.changes_requested] r1") {
		t.Fatalf("unexpected verdict delivery: to=%s body=%s", verdictTo, verdictBody)
	}

	// Same unchanged version is skipped for auto-review (allowReviewed=false).
	if _, err := s.SubmitRequest(ctx, author, nil, "retry", false, func(to, body string) error {
		t.Fatal("should not re-send already reviewed version on auto request")
		return nil
	}); err != ErrAlreadyReviewed {
		t.Fatalf("expected ErrAlreadyReviewed, got %v", err)
	}

	// Manual request (allowReviewed=true) succeeds even on same version, and legacy rN rev=... verdict prefix is stripped.
	if _, err := s.SubmitRequest(ctx, author, nil, "manual retry", true, func(to, body string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	legacyBody := "r2 rev=" + round.Version + " Looks good after check."
	if err := s.SubmitVerdict(ctx, author, "approved", legacyBody, func(to, body string) error {
		verdictBody = body
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.Load(author)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Phase != "approved" || len(loaded.Rounds) != 2 || loaded.Rounds[1].Result != "Looks good after check." {
		t.Fatalf("unexpected final pair state: %+v", loaded)
	}
}

func TestHandleCLIMessageAndLegacyPairCompatibility(t *testing.T) {
	ctx := context.Background()
	dir, base := initTestRepo(t)
	rt := runtime.Runtime{HomeDir: t.TempDir(), DataDir: t.TempDir()}
	s := Open(rt)

	author := "2026-1223-1001-auth"
	reviewer := "2026-1223-1001-revw"

	// Write a legacy review.json containing old fields (trigger=submit, identity, pane, limit phase).
	legacy := `{"author":{"session":"` + author + `","identity":"native:h:a","pane":"p-1","agent":"antigravity","verifyPane":true},"reviewer":{"session":"` + reviewer + `","identity":"native:h:r","pane":"p-2","agent":"mcode","verifyPane":true},"directory":"` + dir + `","base":"` + base + `","trigger":"submit","phase":"limit"}`
	if err := os.MkdirAll(s.ownerDir(author), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.ownerDir(author), "review.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.Put(sessmeta.Row{Session: reviewer, Parent: author, CreatedBy: "review"}); err != nil {
		t.Fatal(err)
	}

	loaded, err := s.Load(author)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Phase != "changes" || !loaded.CanAutoRequest() {
		t.Fatalf("legacy pair should normalize to actionable state, got %+v", loaded)
	}

	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Non-review message is not intercepted.
	if handled, err := s.HandleCLIMessage(ctx, rt, author, reviewer, "plain hello", nil); handled || err != nil {
		t.Fatalf("plain message should pass through: handled=%v err=%v", handled, err)
	}

	// Author sends [review.request].
	var sent []string
	if handled, err := s.HandleCLIMessage(ctx, rt, author, reviewer, "[review.request] ready", func(to, body string) error {
		sent = append(sent, to+":"+body)
		return nil
	}); !handled || err != nil {
		t.Fatalf("author request failed: handled=%v err=%v", handled, err)
	}

	// Wrong sender rejected.
	if handled, err := s.HandleCLIMessage(ctx, rt, author, reviewer, "[review.approved] self-approve", func(to, body string) error {
		return nil
	}); !handled || err == nil {
		t.Fatalf("expected error on author self-approve: handled=%v err=%v", handled, err)
	}

	// Reviewer approves via CLI.
	if handled, err := s.HandleCLIMessage(ctx, rt, reviewer, author, "[review.approved] all tests pass", func(to, body string) error {
		sent = append(sent, to+":"+body)
		return nil
	}); !handled || err != nil {
		t.Fatalf("reviewer approval failed: handled=%v err=%v", handled, err)
	}
	if len(sent) != 2 {
		t.Fatalf("expected 2 direct deliveries, got %d", len(sent))
	}
}

func TestChildWorktreeCommitsIncludedInSnapshot(t *testing.T) {
	ctx := context.Background()
	parentDir, base := initTestRepo(t)
	childDir := filepath.Join(t.TempDir(), "pr1-child")
	cmd := exec.Command("git", "worktree", "add", "-b", "feat/pr1", childDir, base)
	cmd.Dir = parentDir
	cmd.Env = gitcontext.ForDirectory(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(childDir, "child.go"), []byte("package main\nfunc child() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "child.go"}, {"commit", "-m", "child PR commit"}} {
		c := exec.Command("git", args...)
		c.Dir = childDir
		c.Env = gitcontext.ForDirectory(os.Environ())
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	rt := runtime.Runtime{HomeDir: t.TempDir(), DataDir: t.TempDir()}
	author := "2026-1223-1002-auth"
	reviewer := "2026-1223-1002-revw"
	childSess := "2026-1223-1002-pr01"
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.Put(sessmeta.Row{Session: childSess, Parent: author, CreatedBy: "fork", InitialCwd: childDir}); err != nil {
		t.Fatal(err)
	}

	s := Open(rt)
	if err := s.Bind(ctx, Pair{
		Author:    Endpoint{Session: author, Agent: "antigravity"},
		Reviewer:  Endpoint{Session: reviewer, Agent: "mcode"},
		Directory: parentDir,
		Base:      base,
	}); err != nil {
		t.Fatal(err)
	}

	// Parent worktree itself has zero changes, but child worktree committed child.go.
	childDirs := ChildWorktrees(rt, author, parentDir)
	if len(childDirs) != 1 || childDirs[0] != childDir {
		t.Fatalf("unexpected childDirs: %v", childDirs)
	}
	round, err := s.SubmitRequest(ctx, author, childDirs, "auto child check", false, func(to, body string) error { return nil })
	if err != nil {
		t.Fatalf("expected child worktree commit to produce snapshot: %v", err)
	}
	patch, err := os.ReadFile(s.SnapshotPath(author, 1))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(patch), "child.go") || round.Version == "" {
		t.Fatalf("expected child.go in snapshot patch, got:\n%s", patch)
	}
}
