package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCombinedSquashDetection(t *testing.T) {
	for _, kind := range []string{"text", "binary", "rename"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			s := New("", nil)
			repo := mkRepo(t)
			run := func(dir string, args ...string) string {
				t.Helper()
				out, err := gitID(ctx, dir, args...)
				if err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
				return strings.TrimSpace(out)
			}
			wt, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "feature", Base: "main"})
			if err != nil {
				t.Fatal(err)
			}
			commitFile(t, wt.Path, "feature", "first\n", "first")
			partial := run(wt.Path, "rev-parse", "HEAD")
			commitFile(t, wt.Path, "feature", "revised\n", "revise")
			switch kind {
			case "text":
				commitFile(t, wt.Path, "another", "another\n", "another")
			case "binary":
				commitFile(t, wt.Path, "binary", "\x00\x01\x02\xff", "binary")
			case "rename":
				run(wt.Path, "mv", "a.txt", "renamed.txt")
				run(wt.Path, "commit", "-m", "rename")
			}
			head := run(wt.Path, "rev-parse", "HEAD")
			run(repo, "remote", "remove", "origin")
			inspect := func() Worktree {
				t.Helper()
				w, err := s.ClosePreflight(ctx, wt.Path)
				if err != nil {
					t.Fatal(err)
				}
				return w
			}
			// A partial landing and unrelated target commits must not authorize cleanup.
			commitFile(t, repo, "before", "unrelated\n", "before")
			run(repo, "cherry-pick", partial)
			if w := inspect(); w.MergedInto != "" || w.AheadUnique == 0 {
				t.Fatalf("partial squash reported merged: %+v", w)
			}
			// Remove only the disposable fixture's partial landing before the full squash.
			run(repo, "revert", "--no-edit", "HEAD")
			run(repo, "merge", "--squash", "feature")
			run(repo, "commit", "-m", "squash feature")
			commitFile(t, repo, "after", "unrelated\n", "after")
			if w := inspect(); w.MergedInto != "main" || w.MergedKind != "squash" || w.AheadUnique != 0 || w.CommittedAhead != 3 {
				t.Fatalf("combined squash missing after target advanced: %+v", w)
			}
			commitFile(t, wt.Path, "followup", "unmerged\n", "followup")
			if w := inspect(); w.MergedInto != "" || w.AheadUnique == 0 {
				t.Fatalf("followup commit reported merged: %+v", w)
			}
			if run(wt.Path, "rev-parse", "HEAD^") != head || run(wt.Path, "status", "--porcelain") != "" {
				t.Fatal("merge detection changed the source worktree")
			}
		})
	}
}

func TestListSkipsHeavyGitSquashCommandsAndReusesProofCache(t *testing.T) {
	ctx := context.Background()
	s := New("", nil)
	repo := mkRepo(t)
	run := func(dir string, args ...string) {
		t.Helper()
		if out, err := gitID(ctx, dir, args...); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run(repo, "remote", "remove", "origin")
	ancestryWt, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "ff-branch", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, ancestryWt.Path, "ff.txt", "ff\n", "ff")
	run(repo, "merge", "--ff-only", "ff-branch")

	squashWt, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "squash-branch", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, squashWt.Path, "s1.txt", "1\n", "s1")
	commitFile(t, squashWt.Path, "s2.txt", "2\n", "s2")
	head, err := s.Head(ctx, squashWt.Path)
	if err != nil {
		t.Fatal(err)
	}
	run(repo, "merge", "--squash", "squash-branch")
	run(repo, "commit", "-m", "squash branch")

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapDir := t.TempDir()
	logPath := filepath.Join(wrapDir, "git-invocations.log")
	t.Setenv("ROAMI_TEST_REAL_GIT", realGit)
	t.Setenv("ROAMI_TEST_GIT_LOG", logPath)
	t.Setenv("PATH", wrapDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(wrapDir, "git"), []byte(`#!/bin/sh
printf '%s\n' "$*" >> "$ROAMI_TEST_GIT_LOG"
exec "$ROAMI_TEST_REAL_GIT" "$@"
`), 0o700); err != nil {
		t.Fatal(err)
	}

	assertNoHeavy := func(stage string) {
		t.Helper()
		logged, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{" cherry ", " patch-id ", " -p "} {
			if strings.Contains(string(logged), forbidden) {
				t.Fatalf("%s invoked forbidden heavy git command %q:\n%s", stage, forbidden, string(logged))
			}
		}
	}

	s.invalidate(Repo{CommonDir: filepath.Join(repo, ".git")})
	list, err := s.List(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var gotAncestry, gotSquash Worktree
	for _, w := range list {
		switch w.Path {
		case ancestryWt.Path:
			gotAncestry = w
		case squashWt.Path:
			gotSquash = w
		}
	}
	if gotAncestry.MergedInto != "main" || gotAncestry.MergedKind != "ancestry" {
		t.Fatalf("list lost ancestry detection: %+v", gotAncestry)
	}
	if gotSquash.MergedInto != "" || gotSquash.CommittedAhead != 2 {
		t.Fatalf("list unexpectedly ran squash detection: %+v", gotSquash)
	}
	assertNoHeavy("initial List")

	verified, err := s.VerifyMerged(ctx, squashWt.Path)
	if err != nil || verified.MergedInto != "main" || verified.MergedKind != "squash" {
		t.Fatalf("explicit VerifyMerged failed for multi-commit squash: %+v %v", verified, err)
	}

	// Clear git log and prove both subsequent List and RemoveMerged reuse the immutable OID proof
	// with zero repeated heavy git commands.
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.invalidate(Repo{CommonDir: filepath.Join(repo, ".git")})
	list, err = s.List(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list {
		if w.Path == squashWt.Path && (w.MergedInto != "main" || w.MergedKind != "squash") {
			t.Fatalf("list did not surface cached OID proof: %+v", w)
		}
	}
	assertNoHeavy("cached List")

	cleaned, err := s.RemoveMerged(ctx, squashWt.Path, squashWt.Branch, head)
	if err != nil || cleaned.MergedKind != "squash" {
		t.Fatalf("RemoveMerged failed after VerifyMerged: %+v %v", cleaned, err)
	}
	assertNoHeavy("RemoveMerged after VerifyMerged")
}

func TestHeavyMergeSlotProcessWideCancelableAndPanicSafe(t *testing.T) {
	ctx := context.Background()
	s1 := New("", nil)
	s2 := New("", nil)
	repo := mkRepo(t)
	if out, err := gitID(ctx, repo, "remote", "remove", "origin"); err != nil {
		t.Fatalf("remove origin: %v %s", err, out)
	}
	wt, err := s1.Create(ctx, CreateReq{Dir: repo, Branch: "slot-test", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wt.Path, "f.txt", "1\n", "c1")
	commitFile(t, repo, "other.txt", "other\n", "other")

	// Verify panic inside withHeavyMergeSlot always releases the process-wide slot.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		_ = withHeavyMergeSlot(ctx, func() error {
			panic("boom")
		})
	}()

	release, err := acquireHeavyMergeSlot(ctx)
	if err != nil {
		t.Fatalf("slot leaked after panic: %v", err)
	}
	defer release()

	waitCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, callErr := s2.ClosePreflight(waitCtx, wt.Path)
		done <- callErr
	}()
	select {
	case callErr := <-done:
		t.Fatalf("second Service bypassed held process-wide slot: %v", callErr)
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case callErr := <-done:
		if !errors.Is(callErr, context.Canceled) {
			t.Fatalf("expected context.Canceled from second Service waiting on slot, got %v", callErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second Service did not unblock on context cancellation")
	}
}

func TestVerifyMergedPropagatesPatchSignalGitErrors(t *testing.T) {
	ctx := context.Background()
	s := New("", nil)
	repo := mkRepo(t)
	if out, err := gitID(ctx, repo, "remote", "remove", "origin"); err != nil {
		t.Fatalf("remove origin: %v %s", err, out)
	}
	wt, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "err-branch", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wt.Path, "e.txt", "1\n", "e1")
	commitFile(t, repo, "other.txt", "other\n", "other")

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapDir := t.TempDir()
	t.Setenv("ROAMI_TEST_REAL_GIT", realGit)
	t.Setenv("PATH", wrapDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(wrapDir, "git"), []byte(`#!/bin/sh
if [ "$5" = cherry ]; then
  printf '%s\n' 'simulated cherry failure' >&2
  exit 2
fi
exec "$ROAMI_TEST_REAL_GIT" "$@"
`), 0o700); err != nil {
		t.Fatal(err)
	}

	if w, err := s.VerifyMerged(ctx, wt.Path); err == nil {
		t.Fatalf("expected git cherry error to propagate instead of returning unmerged: %+v", w)
	}
}

func TestCombinedSquashEmptyPatch(t *testing.T) {
	ctx := context.Background()
	s := New("", nil)
	repo := mkRepo(t)
	wt, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "empty-patch", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wt.Path, "a.txt", "changed\n", "change")
	commitFile(t, wt.Path, "a.txt", "hello\n", "undo")
	commitFile(t, repo, "unrelated", "unrelated\n", "unrelated")
	w, err := s.ClosePreflight(ctx, wt.Path)
	if err != nil || w.MergedInto != "" || w.CommittedAhead != 2 {
		t.Fatalf("empty combined patch is not merge evidence: %+v %v", w, err)
	}
}

func TestPatchIDsFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ids, err := patchIDs(ctx, mkRepo(t), "log", "-p"); err == nil || len(ids) != 0 {
		t.Fatalf("canceled patch comparison succeeded: %v %v", ids, err)
	}
	if ids, err := patchIDs(context.Background(), t.TempDir(), "log", "-p"); err == nil || len(ids) != 0 {
		t.Fatalf("failed git producer succeeded: %v %v", ids, err)
	}
}
