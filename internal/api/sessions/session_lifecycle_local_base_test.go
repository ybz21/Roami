package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/gitcontext"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
	"github.com/ybz21/Roami/internal/worktree"
)

func TestLifecycleContinuesWithLocalBase(t *testing.T) {
	if apitest.RunInLifecycleInstance(t) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	h := newSessionFixture(runtime.New().DataDir)
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	h.NativeBackend = host
	worker := life.Worker{Store: h.Lifecycle, Steps: h.lifecycleSteps}

	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = repo, gitcontext.ForDirectory(os.Environ())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	commit := func(message string) string {
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", message)
		return git("rev-parse", "HEAD")
	}
	cached := commit("cached remote")
	newer := commit("local commit")
	git("remote", "add", "origin", filepath.Join(t.TempDir(), "offline.git"))
	git("update-ref", "refs/remotes/origin/main", cached)
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	router := gin.New()
	router.POST("/api/session-lifecycle/operations/:operation/:action", h.LifecycleAction)
	action := func(o life.Operation, key, action string) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"revision": o.Revision, "requestKey": key})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/session-lifecycle/operations/"+o.ID+"/"+action, bytes.NewReader(body)))
		return response
	}
	create := func(base, key, phase string) life.Operation {
		t.Helper()
		o, err := h.Lifecycle.Accept(lifecycleID(), "local-"+key, key, "create", life.Intent{Dir: repo, Worktree: true, Base: base})
		if err != nil {
			t.Fatal(err)
		}
		if r := action(o, "early-"+key, "continue-with-local-base"); r.Code != http.StatusConflict {
			t.Fatalf("accepted fallback outside the workspace failure: %s", r.Body.String())
		}
		if err := worker.RunOne(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		o, err = h.Lifecycle.Get(o.ID)
		if err != nil || o.State != "attention" || o.Stage != "workspace" || o.ErrorCode != life.WorkspaceFetchFailed {
			t.Fatalf("strict create should pause: %+v, %v", o, err)
		}
		var failure lifecycleWorkspaceFailure
		if err = o.Receipt(workspaceFailureReceipt, &failure); err != nil || failure.Remote.Phase != phase || failure.Remote.Kind != "remote_ref" {
			t.Fatalf("remote failure: %+v, %v", failure, err)
		}
		if _, err = os.Stat(filepath.Join(repo, ".worktrees", o.ResourceID)); !os.IsNotExist(err) {
			t.Fatal("strict failure created a worktree")
		}
		return o
	}

	missing := create("nonexistent", "missing-base", "fetch")
	if r := action(missing, "no-local-base", "continue-with-local-base"); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), worktree.LocalBaseUnavailable) {
		t.Fatalf("missing snapshot: %s", r.Body.String())
	}
	o := create("", "with-base", "ls-remote")
	git("update-ref", "refs/remotes/origin/main", newer)
	if r := action(o, "changed-local-base", "continue-with-local-base"); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), localBaseChanged) {
		t.Fatalf("changed snapshot: %s", r.Body.String())
	}
	git("update-ref", "refs/remotes/origin/main", cached)
	if r := action(o, "approve-local-base", "continue-with-local-base"); r.Code != http.StatusAccepted {
		t.Fatalf("local recovery: %s", r.Body.String())
	}
	// Changes after approval must not silently change the selected commit.
	git("update-ref", "refs/remotes/origin/main", newer)
	if err := worker.RunOne(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	result, err := h.Lifecycle.Get(o.ID)
	if err != nil || result.State != "succeeded" {
		t.Fatalf("recovered create: %+v, %v", result, err)
	}
	base, err := life.Result[lifecycleWorkspace](result, "workspace")
	if err != nil || base.BaseSource != "local-cache" || !base.StaleRemote || base.BaseRef != "refs/remotes/origin/main" || base.StartOid != cached {
		t.Fatalf("workspace provenance: %+v, %v", base, err)
	}
	if _, ok := h.NativeSession(ctx, o.ResourceID); !ok {
		t.Fatal("native session did not start")
	}
	if got := git("-C", base.Path, "rev-parse", "HEAD"); got != cached {
		t.Fatalf("checkout is %s, want %s", got, cached)
	}
	if r := action(o, "approve-local-base", "continue-with-local-base"); r.Code != http.StatusAccepted {
		t.Fatalf("request replay: %s", r.Body.String())
	}
}

func TestLifecycleAutoFallsBackToLocalBaseOnTransientRemoteFailure(t *testing.T) {
	if apitest.RunInLifecycleInstance(t) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	h := newSessionFixture(runtime.New().DataDir)
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	h.NativeBackend = host
	worker := life.Worker{Store: h.Lifecycle, Steps: h.lifecycleSteps}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, realGit, args...)
		cmd.Dir, cmd.Env = repo, gitcontext.ForDirectory(os.Environ())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "cached remote")
	cached := git("rev-parse", "HEAD")
	git("remote", "add", "origin", "git@example.invalid:org/repo.git")
	git("update-ref", "refs/remotes/origin/main", cached)
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	fakeBin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$5\" = ls-remote ] || [ \"$5\" = fetch ]; then\n  printf 'ssh: connect to host example.invalid port 22: Connection timed out\\n' >&2\n  exit 128\nfi\nexec \"$ROAMI_TEST_REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROAMI_TEST_REAL_GIT", realGit)
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	o, err := h.Lifecycle.Accept(lifecycleID(), "auto-fallback", "auto-fallback-key", "create", life.Intent{Dir: repo, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.RunOne(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	result, err := h.Lifecycle.Get(o.ID)
	if err != nil || result.State != "succeeded" {
		t.Fatalf("transient network failure should auto-fallback to local snapshot: %+v, %v", result, err)
	}
	ws, err := life.Result[lifecycleWorkspace](result, "workspace")
	if err != nil || ws.BaseSource != "local-cache" || !ws.StaleRemote || ws.BaseRef != "refs/remotes/origin/main" || ws.StartOid != cached {
		t.Fatalf("unexpected fallback workspace receipt: %+v, %v", ws, err)
	}
	if got := git("-C", ws.Path, "rev-parse", "HEAD"); got != cached {
		t.Fatalf("checkout is %s, want %s", got, cached)
	}
	if _, ok := h.NativeSession(ctx, o.ResourceID); !ok {
		t.Fatal("native session did not start after fallback")
	}

	// Without a matching local snapshot, even a transient failure must pause in attention.
	missing, err := h.Lifecycle.Accept(lifecycleID(), "auto-fallback-missing", "auto-fallback-missing-key", "create", life.Intent{Dir: repo, Worktree: true, Base: "nonexistent"})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.RunOne(ctx, missing.ID); err != nil {
		t.Fatal(err)
	}
	missingResult, err := h.Lifecycle.Get(missing.ID)
	if err != nil || missingResult.State != "attention" || missingResult.ErrorCode != life.WorkspaceFetchFailed {
		t.Fatalf("missing snapshot should pause in attention: %+v, %v", missingResult, err)
	}
}
