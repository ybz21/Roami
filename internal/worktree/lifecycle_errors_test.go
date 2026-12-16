package worktree

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoverCreationRejectsMissingProvenance(t *testing.T) {
	ctx := context.Background()
	s := New("", nil)
	repo := mkRepo(t)

	resp, err := s.Create(ctx, CreateReq{
		Dir:         repo,
		Branch:      "roam/recover-incomplete",
		Base:        "main",
		Dirname:     "recover-incomplete",
		OperationID: "op-1",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if out, err := git(ctx, resp.Path, "config", "--worktree", "--unset", "roam.startoid"); err != nil {
		t.Fatalf("unset startoid: %v (%s)", err, out)
	}

	_, err = recoverCreation(ctx, resp.Path, "op-1")
	we, ok := err.(*Err)
	if !ok || we.Code != "LIFECYCLE_RESULT_UNKNOWN" {
		t.Fatalf("want LIFECYCLE_RESULT_UNKNOWN, got %v", err)
	}
}

func TestRemoveDeleteBranchFailsWhenBranchUnresolvable(t *testing.T) {
	ctx := context.Background()
	s := New("", nil)
	repo := mkRepo(t)

	wt, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "roam/half-dead-branch", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt.Path, ".git")); err != nil {
		t.Fatal(err)
	}

	err = s.Remove(ctx, RemoveReq{
		Path:              wt.Path,
		ForceWorktree:     true,
		ForceDeleteBranch: true,
		IgnoreSessions:    true,
	})
	we, ok := err.(*Err)
	if !ok || we.Code != "GIT_ERROR" {
		t.Fatalf("want GIT_ERROR when branch cannot be resolved, got %v", err)
	}
}

func TestConflictFilesReturnsNilOnGitError(t *testing.T) {
	if files := conflictFiles(context.Background(), t.TempDir()); files != nil {
		t.Fatalf("want nil conflictFiles on non-git dir, got %v", files)
	}
}

func TestParseNumstatSkipsMalformedCounts(t *testing.T) {
	part := parseNumstat("3\t1\ta.go\nbad\t2\tbroken.go\n-\t-\timg.png\n")
	if len(part.Files) != 2 {
		t.Fatalf("want 2 parsed files, got %+v", part.Files)
	}
	if part.Adds != 3 || part.Dels != 1 {
		t.Fatalf("want adds=3 dels=1, got adds=%d dels=%d", part.Adds, part.Dels)
	}
	if !part.Files[1].Binary || part.Files[1].Path != "img.png" {
		t.Fatalf("want binary img.png, got %+v", part.Files[1])
	}
}

func TestMergeSquashAndRebaseConflictRecover(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	ctx := context.Background()
	s := New("", nil)
	repo := mkRepo(t)

	for _, strategy := range []string{"squash", "rebase"} {
		t.Run(strategy, func(t *testing.T) {
			wt, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "roam/conflict-" + strategy, Base: "main"})
			if err != nil {
				t.Fatal(err)
			}
			commitFile(t, wt.Path, "shared.txt", strategy+" branch\n", strategy+" branch change")
			commitFile(t, repo, "shared.txt", strategy+" main\n", strategy+" main change")

			_, err = s.Merge(ctx, MergeReq{Path: wt.Path, Strategy: strategy})
			we, ok := err.(*Err)
			if !ok || we.Code != "MERGE_CONFLICT" {
				t.Fatalf("want MERGE_CONFLICT, got %v", err)
			}
			if recovered, _ := we.Extra["recovered"].(bool); !recovered {
				t.Fatalf("want recovered=true, got %+v", we.Extra)
			}
			files, _ := we.Extra["conflictFiles"].([]string)
			if len(files) != 1 || files[0] != "shared.txt" {
				t.Fatalf("want conflictFiles=[shared.txt], got %+v", we.Extra)
			}
			if !isClean(ctx, repo) || !isClean(ctx, wt.Path) {
				t.Fatal("worktrees left dirty after conflict recovery")
			}
			if p := inProgress(ctx, repo); p != "" {
				t.Fatalf("base operation left in progress: %s", p)
			}
			if p := inProgress(ctx, wt.Path); p != "" {
				t.Fatalf("source operation left in progress: %s", p)
			}
		})
	}
}
