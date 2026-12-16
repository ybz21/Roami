package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureExcludePropagatesReadError(t *testing.T) {
	root := t.TempDir()
	commonDir := filepath.Join(root, "common")
	if err := os.MkdirAll(filepath.Join(commonDir, "info", "exclude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (&Service{}).ensureExclude(Repo{CommonDir: commonDir}); err == nil {
		t.Fatal("expected read error")
	}
}

func TestEnsureExcludePropagatesDirectoryError(t *testing.T) {
	root := t.TempDir()
	commonDir := filepath.Join(root, "common")
	if err := os.WriteFile(commonDir, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (&Service{}).ensureExclude(Repo{CommonDir: commonDir}); err == nil {
		t.Fatal("expected mkdir error")
	}
}

func TestEnsureExcludeAppendsIdempotentlyWithoutTrailingNewline(t *testing.T) {
	root := t.TempDir()
	commonDir := filepath.Join(root, "common")
	excludePath := filepath.Join(commonDir, "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(excludePath, []byte("*.tmp"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &Service{}
	if err := svc.ensureExclude(Repo{CommonDir: commonDir}); err != nil {
		t.Fatalf("first ensureExclude: %v", err)
	}
	if err := svc.ensureExclude(Repo{CommonDir: commonDir}); err != nil {
		t.Fatalf("second ensureExclude: %v", err)
	}
	got, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "*.tmp\n/.worktrees/\n" {
		t.Fatalf("exclude content = %q, want %q", string(got), "*.tmp\n/.worktrees/\n")
	}
}

func TestCreateRollsBackWhenExcludeWriteFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores read-only file permissions")
	}
	ctx := context.Background()
	s := New("", nil)
	repo := mkRepo(t)

	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.Chmod(excludePath, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(excludePath, 0o644) })

	_, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "roam/exclude-fail", Base: "main"})
	we, ok := err.(*Err)
	if !ok || we.Code != "EXCLUDE_WRITE_FAILED" {
		t.Fatalf("want EXCLUDE_WRITE_FAILED, got %v", err)
	}
	if pathExists(filepath.Join(repo, ".worktrees", "roam-exclude-fail")) {
		t.Fatal("worktree directory was not rolled back after exclude failure")
	}
	out, gitErr := git(ctx, repo, "branch", "--list", "roam/exclude-fail")
	if gitErr != nil {
		t.Fatal(gitErr)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("branch was not rolled back after exclude failure: %q", out)
	}
}
