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
	for _, remote := range []string{"origin", "denied"} {
		_, err := gitRemote(ctx, ".", remote, "main", 2, time.Second, "fetch", remote)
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
	_, _, err := runGitRemote(context.Background(), ".", 50*time.Millisecond, "fetch")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 900*time.Millisecond {
		t.Fatalf("remote command elapsed=%s err=%v", time.Since(started), err)
	}
}

func TestRemoteTimeoutBudgetsAndTransientTLSRetry(t *testing.T) {
	budget := DefaultRemoteBudget()
	remote := budget.HeadAttemptTimeout*time.Duration(budget.HeadAttempts) +
		budget.FetchAttemptTimeout*time.Duration(budget.FetchAttempts)
	for name, timeout := range map[string]time.Duration{"workspace": budget.WorkspaceTimeout(), "HTTP": budget.HTTPTimeout()} {
		if timeout < remote+budget.LocalOverhead {
			t.Fatalf("%s timeout %v does not cover %v of Git I/O and %v of local work", name, timeout, remote, budget.LocalOverhead)
		}
	}
	if budget.HTTPTimeout() < budget.SyncRequestTimeout() || budget.SyncRequestTimeout() < budget.SyncTimeout+budget.LocalOverhead {
		t.Fatal("HTTP timeout does not cover the sync budget")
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

func TestConcurrentRemoteCreateLeavesRepositoryLockFree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	repo := mkRepo(t)
	run := func(args ...string) {
		t.Helper()
		if out, err := git(ctx, repo, args...); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	remote := filepath.Join(t.TempDir(), "remote.git")
	run("clone", "--bare", repo, remote)
	run("remote", "set-url", "origin", remote)
	run("branch", "local-task")
	barrier := t.TempDir()
	t.Setenv("ROAMI_TEST_BARRIER", barrier)
	fakeRemoteGit(t, `
if [ "$5" = fetch ]; then
  printf 'fetch\n' >> "$ROAMI_TEST_BARRIER/fetch"
  while [ ! -e "$ROAMI_TEST_BARRIER/release" ]; do sleep 0.01; done
fi
exec "$ROAMI_TEST_REAL_GIT" "$@"
`)
	release := func() {
		if err := os.WriteFile(filepath.Join(barrier, "release"), nil, 0600); err != nil {
			t.Error(err)
		}
	}
	defer release()

	s := New("", nil)
	type outcome struct {
		result CreateResp
		err    error
	}
	creates := make(chan outcome, 2)
	start := func(name string) {
		go func() {
			result, err := s.Create(ctx, CreateReq{Dir: repo, Branch: name, Base: "main"})
			creates <- outcome{result, err}
		}()
	}
	start("first")
	for !pathExists(filepath.Join(barrier, "fetch")) {
		select {
		case <-ctx.Done():
			t.Fatal("fetch did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}

	// A local write must finish while the remote transport is still blocked.
	start("second")
	localCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	local, err := s.Create(localCtx, CreateReq{Dir: repo, Branch: "local-task", Base: "main", Existing: true})
	if err != nil {
		t.Fatalf("slow fetch blocked independent local checkout: %v", err)
	}
	// Join the fetch flight directly as a barrier before releasing the transport.
	// The second create must return the same commit and run no extra fetch.
	key := remoteHeadKey{commonDir: filepath.Join(repo, ".git"), remote: "origin", url: remote}
	observer := s.remoteFetches.DoChan(key.flightKey()+"\x00main", func() (any, error) {
		return nil, errors.New("the running fetch was not joined")
	})
	release()
	if shared := <-observer; !shared.Shared || shared.Err != nil {
		t.Fatalf("shared fetch: %+v", shared)
	}
	for range 2 {
		got := <-creates
		if got.err != nil || got.result.StartOid != local.StartOid {
			t.Fatalf("remote checkout: %+v", got)
		}
	}
	if got, err := os.ReadFile(filepath.Join(barrier, "fetch")); err != nil || string(got) != "fetch\n" {
		t.Fatalf("transport calls=%q: %v", got, err)
	}
}

func TestRemoteHeadCacheSuccessExpiryAndRefresh(t *testing.T) {
	ctx := context.Background()
	repoPath := mkRepo(t)
	barrier := t.TempDir()
	t.Setenv("ROAMI_TEST_BARRIER", barrier)
	fakeRemoteGit(t, `
if [ "$5" = ls-remote ]; then
  printf 'head\n' >> "$ROAMI_TEST_BARRIER/calls"
  if [ ! -e "$ROAMI_TEST_BARRIER/branch" ]; then
    printf 'fatal: Could not resolve host: fixture.invalid\n' >&2
    exit 128
  fi
  printf 'ref: refs/heads/%s\tHEAD\n' "$(cat "$ROAMI_TEST_BARRIER/branch")"
  exit 0
fi
exec "$ROAMI_TEST_REAL_GIT" "$@"
`)
	s := New("", nil)
	repo, err := s.ResolveRepo(ctx, repoPath)
	if err != nil {
		t.Fatal(err)
	}
	key := remoteHeadKey{commonDir: repo.CommonDir, remote: "origin", url: "fixture"}
	if _, err := s.remoteHead(ctx, repo, key, false); err == nil {
		t.Fatal("expected DNS failure")
	}
	setBranch := func(branch string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(barrier, "branch"), []byte(branch), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(refresh bool, want string) {
		t.Helper()
		if got, err := s.remoteHead(ctx, repo, key, refresh); err != nil || got != want {
			t.Fatalf("remote HEAD = %q, %v; want %q", got, err, want)
		}
	}
	setBranch("main")
	expect(false, "main")
	setBranch("new-default")
	expect(false, "main")
	expect(true, "new-default")
	s.mu.Lock()
	s.remoteHeads[key].expires = time.Now().Add(-time.Second)
	s.mu.Unlock()
	setBranch("after-expiry")
	expect(false, "after-expiry")
	if got, err := os.ReadFile(filepath.Join(barrier, "calls")); err != nil || string(got) != strings.Repeat("head\n", 4) {
		t.Fatalf("HEAD observations=%q: %v", got, err)
	}
}

func TestGitRemoteDiagnosticKinds(t *testing.T) {
	for _, tc := range []struct{ stderr, kind string }{
		{"fatal: unable to access 'https://repo.invalid/': Could not resolve proxy: proxy.invalid", "proxy"},
		{"fatal: unable to access 'https://proxy.example/': Could not resolve host: proxy.example", "dns"},
		{"fatal: unable to access 'https://repo.invalid/': gnutls_handshake() failed", "tls"},
		{"ssh: connect to host repo.invalid port 22: Connection timed out", "ssh"},
		{"git@repo.invalid: Permission denied (publickey).", "auth"},
		{"fatal: couldn't find remote ref refs/heads/main", "remote_ref"},
		{"fatal: unable to access 'https://repo.invalid/': Operation timed out", "timeout"},
		{"fatal: unexpected disconnect", "unknown"},
	} {
		if got := gitRemoteKind(tc.stderr, errors.New("exit 128")); got != tc.kind {
			t.Errorf("kind=%s want=%s for %q", got, tc.kind, tc.stderr)
		}
	}
	if got := gitRemoteKind("", context.DeadlineExceeded); got != "timeout" {
		t.Fatalf("context timeout classified as %q", got)
	}
}

func TestRunGitRemoteSetsDefaultTransportEnv(t *testing.T) {
	fakeRemoteGit(t, `printf '%s|%s|%s\n' "$GIT_HTTP_LOW_SPEED_LIMIT" "$GIT_HTTP_LOW_SPEED_TIME" "$SSH_ASKPASS_REQUIRE"`)
	out, _, err := runGitRemote(context.Background(), ".", time.Second, "ls-remote")
	if err != nil {
		t.Fatalf("runGitRemote: %v", err)
	}
	if strings.TrimSpace(out) != "1000|20|never" {
		t.Fatalf("default env = %q, want 1000|20|never", strings.TrimSpace(out))
	}
	t.Setenv("GIT_HTTP_LOW_SPEED_TIME", "7")
	t.Setenv("SSH_ASKPASS_REQUIRE", "prefer")
	out, _, err = runGitRemote(context.Background(), ".", time.Second, "ls-remote")
	if err != nil {
		t.Fatalf("runGitRemote with override: %v", err)
	}
	if strings.TrimSpace(out) != "1000|7|prefer" {
		t.Fatalf("override env = %q, want 1000|7|prefer", strings.TrimSpace(out))
	}
}
