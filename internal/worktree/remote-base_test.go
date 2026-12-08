package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestImplicitBaseUsesRemoteHEAD(t *testing.T) {
	ctx := context.Background()
	repo := mkRepo(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := git(ctx, repo, args...)
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return out
	}
	remote := filepath.Join(t.TempDir(), "remote.git")
	run("clone", "--bare", repo, remote)
	run("remote", "set-url", "origin", remote)
	initial := run("rev-parse", "HEAD")
	commitFile(t, repo, "latest", "new", "advance remote")
	latest := run("rev-parse", "HEAD")
	run("push", "origin", "main")
	run("branch", "-m", "main", "master")
	run("reset", "--hard", initial)
	run("update-ref", "refs/remotes/origin/master", initial)
	run("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")

	s := New("", nil)
	created, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "task"})
	if err != nil || created.Base != "main" || created.StartOid != latest {
		t.Fatalf("implicit base: %+v, %v; want main at %s", created, err, latest)
	}
	prepared, err := s.PrepareBase(ctx, repo, "", "")
	if err != nil || prepared.remoteBranch != "main" || prepared.oid != latest {
		t.Fatalf("prepared base: %+v, %v; want main at %s", prepared, err, latest)
	}
	_, err = s.Create(ctx, CreateReq{Dir: repo, Branch: "explicit-task", Base: "master"})
	var problem *Err
	if !errors.As(err, &problem) || problem.Code != "FETCH_FAILED" || !strings.Contains(problem.Message, "origin/master") {
		t.Fatalf("explicit missing branch should fail without changing the base: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".worktrees", "explicit-task")); !os.IsNotExist(err) {
		t.Fatalf("explicit failure created a worktree: %v", err)
	}
	if _, err := git(ctx, repo, "show-ref", "--verify", "refs/heads/main"); err == nil {
		t.Fatal("implicit preparation created a local main branch")
	}
	t.Logf("Remote HEAD selected origin/main at %s with stale origin/HEAD and local master", latest)
}

func TestExplicitBaseFetchesNewRemoteCommit(t *testing.T) {
	repo := mkRepo(t)
	run := func(dir string, args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		c.Env = scrubGitEnv()
		out, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("git %v: %s %v", args, out, e)
		}
		return strings.TrimSpace(string(out))
	}
	remote := filepath.Join(t.TempDir(), "remote.git")
	run(repo, "clone", "--bare", repo, remote)
	run(repo, "remote", "set-url", "origin", remote)
	clone := filepath.Join(t.TempDir(), "clone")
	run(repo, "clone", remote, clone)
	commitFile(t, clone, "remote.txt", "new", "remote advance")
	want := run(clone, "rev-parse", "HEAD")
	run(clone, "push", "origin", "main")
	old := run(repo, "rev-parse", "HEAD")
	s := New("", nil)
	wt, e := s.Create(context.Background(), CreateReq{Dir: repo, Branch: "fresh", Base: "main"})
	if e != nil {
		t.Fatal(e)
	}
	if got := run(wt.Path, "rev-parse", "HEAD"); got != want {
		t.Fatalf("HEAD=%s want remote=%s", got, want)
	}
	if run(repo, "rev-parse", "main") != old {
		t.Fatal("local main moved")
	}
	if refs := run(repo, "for-each-ref", "--format=%(refname)", "refs/roami/prepares"); refs != "" {
		t.Fatalf("temporary refs leaked: %s", refs)
	}
}
func TestFetchFailureDoesNotCreateStaleWorktree(t *testing.T) {
	repo := mkRepo(t)
	cmd := exec.Command("git", "-C", repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "absent.git"))
	cmd.Env = scrubGitEnv()
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("setup: %v %s", e, b)
	}
	s := New("", nil)
	_, e := s.Create(context.Background(), CreateReq{Dir: repo, Branch: "should-not-exist", Base: "main"})
	if e == nil || !strings.Contains(e.Error(), "FETCH_FAILED") {
		t.Fatalf("expected FETCH_FAILED, got %v", e)
	}
	if files, _ := os.ReadDir(filepath.Join(repo, ".worktrees")); len(files) > 0 {
		t.Fatal("failed fetch created a worktree")
	}
	cmd = exec.Command("git", "-C", repo, "show-ref", "--verify", "refs/heads/should-not-exist")
	cmd.Env = scrubGitEnv()
	if cmd.Run() == nil {
		t.Fatal("failed fetch created a branch")
	}
}

func TestTransientFetchRetriesBeforeCreatingWorktree(t *testing.T) {
	repo := mkRepo(t)
	ctx := context.Background()
	remote := filepath.Join(t.TempDir(), "remote.git")
	if out, err := git(ctx, repo, "clone", "--bare", repo, remote); err != nil {
		t.Fatalf("clone: %v %s", err, out)
	}
	if out, err := git(ctx, repo, "remote", "set-url", "origin", remote); err != nil {
		t.Fatalf("set remote: %v %s", err, out)
	}
	base, _ := git(ctx, repo, "rev-parse", "HEAD")
	commitFile(t, repo, "latest", "new", "advance remote")
	latest, _ := git(ctx, repo, "rev-parse", "HEAD")
	if out, err := git(ctx, repo, "push", "origin", "main"); err != nil {
		t.Fatalf("push: %v %s", err, out)
	}
	if out, err := git(ctx, repo, "reset", "--hard", base); err != nil {
		t.Fatalf("reset: %v %s", err, out)
	}
	if out, err := git(ctx, repo, "update-ref", "refs/remotes/origin/main", base); err != nil {
		t.Fatalf("set stale tracking ref: %v %s", err, out)
	}
	attempts := filepath.Join(t.TempDir(), "attempts")
	t.Setenv("ROAMI_TEST_FETCH_ATTEMPTS", attempts)
	fakeRemoteGit(t, `
if [ "$5" = fetch ]; then
  printf '%s\n' fetch >> "$ROAMI_TEST_FETCH_ATTEMPTS"
  if [ "$(wc -l < "$ROAMI_TEST_FETCH_ATTEMPTS")" -eq 1 ]; then
    printf '%s\n' 'fatal: early EOF' >&2
    exit 128
  fi
fi
exec "$ROAMI_TEST_REAL_GIT" "$@"
`)
	s := New("", nil)
	wt, err := s.Create(ctx, CreateReq{Dir: repo, Branch: "retry-task", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := git(ctx, wt.Path, "rev-parse", "HEAD"); err != nil || got != latest {
		t.Fatalf("worktree HEAD=%s want=%s: %v", got, latest, err)
	}
	if got, err := os.ReadFile(attempts); err != nil || string(got) != "fetch\nfetch\n" {
		t.Fatalf("attempts=%q: %v", got, err)
	}
}

func TestGitRemoteReportsAttemptsAndRedactsCredentials(t *testing.T) {
	fakeRemoteGit(t, `
case "$6" in
  origin) reason='early EOF' ;;
  *) reason='Authentication failed' ;;
esac
printf "fatal: %s for 'https://user:private-pass@example.invalid/repo?credential=private-value'\n" "$reason" >&2
exit 128
`)
	ctx := context.Background()
	timeouts := [2]time.Duration{time.Second, time.Second}
	for _, remote := range []string{"origin", "denied"} {
		_, err := gitRemote(ctx, ".", remote+"/main", timeouts, "fetch", remote)
		if err == nil || !strings.Contains(err.Error(), "attempt 1") || strings.Contains(err.Error(), "private-") {
			t.Fatalf("expected redacted first attempt, got %v", err)
		}
		if got := strings.Contains(err.Error(), "attempt 2"); got != (remote == "origin") {
			t.Fatalf("%s retry=%t: %v", remote, got, err)
		}
	}
}

func TestGitRemoteTimeoutStopsTransportChildren(t *testing.T) {
	fakeRemoteGit(t, "sleep 10 &\nwait\n")
	started := time.Now()
	_, err := runGitRemote(context.Background(), ".", 50*time.Millisecond, "fetch")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 900*time.Millisecond {
		t.Fatalf("remote command elapsed=%s err=%v", time.Since(started), err)
	}
}

func TestRemoteTimeoutBudgetsAndTransientTLSRetry(t *testing.T) {
	if remoteHeadTimeouts[0] < 45*time.Second || remoteHeadTimeouts[1] < 45*time.Second {
		t.Fatalf("remoteHeadTimeouts=%v want >=45s per attempt", remoteHeadTimeouts)
	}
	if remoteFetchTimeouts[0] < 120*time.Second || remoteFetchTimeouts[1] < 120*time.Second {
		t.Fatalf("remoteFetchTimeouts=%v want >=120s per attempt", remoteFetchTimeouts)
	}
	if syncTimeout < 45*time.Second {
		t.Fatalf("syncTimeout=%v want >=45s", syncTimeout)
	}
	total := remoteHeadTimeouts[0] + remoteHeadTimeouts[1] + remoteFetchTimeouts[0] + remoteFetchTimeouts[1]
	if total >= 6*time.Minute {
		t.Fatalf("total remote timeout=%v must fit inside 6m workspace step", total)
	}
	if !transientGitRemoteError("fatal: unable to access '<remote URL>': gnutls_handshake() failed", errors.New("exit 128")) {
		t.Fatal("expected gnutls_handshake failure to be classified as transient")
	}
}

func fakeRemoteGit(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Git transport fixture requires a POSIX shell")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROAMI_TEST_REAL_GIT", git)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
