package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveMergedRechecksConfirmedCheckout(t *testing.T) {
	ctx := context.Background()
	repo := mkRepo(t)
	service := New(t.TempDir(), nil)
	run := func(dir string, args ...string) {
		t.Helper()
		if out, err := gitID(ctx, dir, args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	create := func(branch string, adopted bool) (CreateResp, string) {
		t.Helper()
		if adopted {
			run(repo, "branch", branch)
		}
		wt, err := service.Create(ctx, CreateReq{Dir: repo, Branch: branch, Base: "main", Existing: adopted})
		if err != nil {
			t.Fatal(err)
		}
		commitFile(t, wt.Path, branch+".txt", branch+"\n", branch)
		head, err := service.Head(ctx, wt.Path)
		if err != nil {
			t.Fatal(err)
		}
		return wt, head
	}
	reject := func(wt CreateResp, branch, head, code string) {
		t.Helper()
		_, err := service.RemoveMerged(ctx, wt.Path, branch, head)
		var failure *Err
		if !errors.As(err, &failure) || failure.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
		if _, err := os.Stat(wt.Path); err != nil {
			t.Fatalf("protected worktree did not survive: %v", err)
		}
	}

	wt, head := create("landed", false)
	reject(wt, wt.Branch, head, "WORKTREE_NOT_MERGED")
	run(repo, "merge", "--squash", wt.Branch)
	run(repo, "commit", "-m", "squash landed")
	run(repo, "fetch", "origin")
	reject(wt, wt.Branch, wt.StartOid, "WORKTREE_CHANGED")
	reject(wt, "old-name", head, "WORKTREE_CHANGED")

	pending := filepath.Join(wt.Path, "pending.txt")
	if err := os.WriteFile(pending, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	reject(wt, wt.Branch, head, "WORKTREE_DIRTY")
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	cleaned, err := service.RemoveMerged(ctx, wt.Path, wt.Branch, head)
	if err != nil || cleaned.MergedKind != "squash" {
		t.Fatalf("squash cleanup = %+v, %v", cleaned, err)
	}
	if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree removal: %v", err)
	}
	if branchExists(ctx, Repo{Root: repo}, wt.Branch) {
		t.Fatal("cleaned branch survived")
	}

	adopted, head := create("adopted", true)
	run(repo, "merge", "--ff-only", adopted.Branch)
	run(repo, "fetch", "origin")
	if _, err := service.RemoveMerged(ctx, adopted.Path, adopted.Branch, head); err != nil {
		t.Fatal(err)
	}
	if !branchExists(ctx, Repo{Root: repo}, adopted.Branch) {
		t.Fatal("adopted branch was removed")
	}

	// Target rollback (force-push dropping squash) between pre-lock verification and lock acquisition
	// must invalidate the pre-lock proof and refuse cleanup deterministically.
	rolled, rolledHead := create("rolled-back", false)
	beforeSquash, err := git(ctx, repo, "rev-parse", "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	run(repo, "merge", "--squash", rolled.Branch)
	run(repo, "commit", "-m", "squash rolled-back")
	run(repo, "fetch", "origin")
	service.beforeRemoveLockHook = func() {
		run(repo, "reset", "--hard", beforeSquash)
		run(repo, "update-ref", "refs/remotes/origin/main", beforeSquash)
	}
	reject(rolled, rolled.Branch, rolledHead, "WORKTREE_CHANGED")
	service.beforeRemoveLockHook = nil
	// Retrying after target rollback re-checks outside the lock and rejects as WORKTREE_NOT_MERGED.
	reject(rolled, rolled.Branch, rolledHead, "WORKTREE_NOT_MERGED")

	// Normal fast-forward advance on target between pre-lock verification and lock acquisition
	// preserves ancestry of preTargetOID and still allows safe cleanup.
	ff, ffHead := create("fast-forward-target", false)
	run(repo, "merge", "--squash", ff.Branch)
	run(repo, "commit", "-m", "squash fast-forward-target")
	run(repo, "fetch", "origin")
	service.beforeRemoveLockHook = func() {
		commitFile(t, repo, "unrelated-ff.txt", "advance\n", "advance main")
		run(repo, "fetch", "origin")
	}
	cleanedFF, err := service.RemoveMerged(ctx, ff.Path, ff.Branch, ffHead)
	service.beforeRemoveLockHook = nil
	if err != nil || cleanedFF.MergedKind != "squash" {
		t.Fatalf("expected fast-forward target advance to allow cleanup, got %+v %v", cleanedFF, err)
	}
	if _, err := os.Stat(ff.Path); !os.IsNotExist(err) {
		t.Fatalf("fast-forward worktree still exists after cleanup: %v", err)
	}
}
