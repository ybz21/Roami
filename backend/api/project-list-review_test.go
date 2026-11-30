package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/backend/project"
	"github.com/ybz21/Roami/backend/worktree"
	"github.com/ybz21/Roami/internal/metadb"
	"github.com/ybz21/Roami/internal/sessionbackend"
	storage "github.com/ybz21/Roami/internal/storage"
)

func projectGitFixture(t *testing.T, repo, behavior string) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("ROAMI_FIXTURE_GIT", git)
	t.Setenv("ROAMI_FIXTURE_REPO", repo)
	t.Setenv("ROAMI_FIXTURE_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+behavior+"\nexec \"$ROAMI_FIXTURE_GIT\" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func projectWaitFor(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func projectRefreshDone(t *testing.T, a *API) {
	t.Helper()
	projectWaitFor(t, "project refresh", func() bool {
		a.projectList.mu.Lock()
		defer a.projectList.mu.Unlock()
		return a.projectList.refresh == nil
	})
}

func projectRead(t *testing.T, router *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	return waitProjectListTest(t, projectListHTTP(router, context.Background(), path))
}

func projectSummaries(t *testing.T, w *httptest.ResponseRecorder) map[string]projectSummary {
	t.Helper()
	var result struct {
		Data struct{ Projects []projectSummary }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != http.StatusOK || err != nil {
		t.Fatalf("project list: %d %s (%v)", w.Code, w.Body, err)
	}
	out := make(map[string]projectSummary, len(result.Data.Projects))
	for _, row := range result.Data.Projects {
		out[row.Key] = row
	}
	return out
}

func projectExternalWorktree(t *testing.T, repo string) {
	t.Helper()
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "external", filepath.Join(t.TempDir(), "linked"))
	cmd.Env = scrubGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("external Git change: %v %s", err, out)
	}
}

func projectSQLFixture(t *testing.T, a *API) *storage.DB {
	t.Helper()
	root := t.TempDir()
	isolateTestStorage(t, root)
	db, err := storage.Open(root, storage.Options{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a.Projects = project.NewStore(root, metadb.NewLocal(db))
	return db
}

func TestProjectListReviewCanceledAttribution(t *testing.T) {
	a, router, repo, key := projectListFixture(t)
	dir := projectGitFixture(t, repo, `
if [ "$2" = "$ROAMI_FIXTURE_REPO" ] && [ "$5" = rev-parse ] && [ "$6" = --show-toplevel ] &&
   mkdir "$ROAMI_FIXTURE_DIR/blocked" 2>/dev/null; then
    exec sleep 20
fi`)
	var active atomic.Bool
	a.NativeBackend = projectSessionObserver{list: func(context.Context) ([]sessionbackend.SessionSummary, error) {
		if !active.Load() {
			return nil, nil
		}
		return []sessionbackend.SessionSummary{{ID: "fixture-session", HomeDir: repo, Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive}}, nil
	}}
	projectSummaries(t, projectRead(t, router, "/projects"))
	active.Store(true)
	expireProjectList(a)
	projectRead(t, router, "/projects")
	projectWaitFor(t, "Git cwd observation", func() bool {
		_, err := os.Stat(filepath.Join(dir, "blocked"))
		return err == nil
	})
	a.projectList.mu.Lock()
	old := a.projectList.refresh
	a.projectList.mu.Unlock()
	projectOKRRequest(t, router, "PATCH", "/projects/"+key+"/prefs", `{"pinned":true}`, http.StatusOK)
	waitProjectListTest(t, old.done)
	row := projectSummaries(t, projectRead(t, router, "/projects"))[key]
	if row.Sessions != 1 || len(row.Top) != 1 || row.Top[0].Name != "fixture-session" {
		t.Fatalf("canceled refresh polluted session ownership: %+v", row)
	}
	t.Log("a canceled git cwd observation did not move the project session to loose")
}

func TestProjectListReviewConfigFailurePreservesCatalog(t *testing.T) {
	a, router, repo, _ := projectListFixture(t)
	db := projectSQLFixture(t, a)
	key := a.Projects.Touch(repo)
	externalRepo := e2eRepo(t, t.TempDir())
	projectExternalWorktree(t, externalRepo)
	externalKey := a.Projects.Touch(externalRepo)
	created, err := a.WT.Create(context.Background(), worktree.CreateReq{Dir: repo, Base: "main", Branch: "fixture-owned"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROAMI_FIXTURE_LINKED", created.Path)
	projectGitFixture(t, repo, `
if [ "$2" = "$ROAMI_FIXTURE_LINKED" ] && [ "$5" = config ] && [ "$7" = --get-regexp ]; then
    printf '%s\n' 'fixture transient config failure' >&2
    exit 42
fi`)
	row := projectSummaries(t, projectRead(t, router, "/projects"))[key]
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM projects WHERE id = ?", key).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if row.Key != key || row.Worktrees != 1 || row.Archived || count != 1 {
		t.Fatalf("failed config changed discovered project: worktrees=%d archived=%t catalog rows=%d", row.Worktrees, row.Archived, count)
	}
	if _, ok := a.Projects.Entry(externalKey); ok {
		t.Fatal("a successful observation of an external worktree should still retire its unused project")
	}
	t.Log("git config exit 42 retained the SQLite row; a real external worktree did not keep an unused project")
}

func TestProjectListReviewStatusFailureIsLocal(t *testing.T) {
	a, router, repo, key := projectListFixture(t)
	other := e2eRepo(t, t.TempDir())
	otherKey, _ := a.Projects.Add(other, "Healthy")
	created, err := a.WT.Create(context.Background(), worktree.CreateReq{Dir: repo, Base: "main", Branch: "fixture-owned"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(created.Path, "dirty.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROAMI_FIXTURE_LINKED", created.Path)
	dir := projectGitFixture(t, repo, `
if [ "$2" = "$ROAMI_FIXTURE_LINKED" ] && [ "$5" = status ] && [ -f "$ROAMI_FIXTURE_DIR/fail" ]; then
    printf '%s\n' 'fixture transient status failure' >&2
    exit 42
fi`)
	warm := projectSummaries(t, projectRead(t, router, "/projects"))
	if warm[key].Unfinished != 1 || warm[otherKey].Worktrees != 0 {
		t.Fatalf("unexpected initial summaries: %+v", warm)
	}
	mode := filepath.Join(dir, "fail")
	if err := os.WriteFile(mode, nil, 0600); err != nil {
		t.Fatal(err)
	}
	projectExternalWorktree(t, other)

	time.Sleep(3 * time.Second)
	expireProjectList(a)
	projectRead(t, router, "/projects")
	projectRefreshDone(t, a)
	hot := projectSummaries(t, projectRead(t, router, "/projects"))
	projectOKRRequest(t, router, "PATCH", "/projects/"+key+"/prefs", `{"displayName":"Renamed"}`, http.StatusOK)
	cold := projectSummaries(t, projectRead(t, router, "/projects"))
	member := projectRead(t, router, "/projects?sessionProject="+key)
	direct := projectRead(t, router, "/git/worktrees?dir="+url.QueryEscape(repo))
	if hot[key].Unfinished != 1 || hot[otherKey].Worktrees != 1 || cold[key].Name != "Renamed" ||
		cold[key].Worktrees != 1 || member.Code != 200 || direct.Code != 200 {
		t.Fatalf("status failure spread beyond its worktree: hot[A]=%+v hot[B].worktrees=%d cold[A]=%+v membership=%d direct=%d",
			hot[key], hot[otherKey].Worktrees, cold[key], member.Code, direct.Code)
	}
	var listing struct {
		Data []worktree.Worktree
	}
	if err := json.Unmarshal(direct.Body.Bytes(), &listing); err != nil || len(listing.Data) != 2 ||
		listing.Data[1].Path != created.Path || listing.Data[1].Untracked != 0 {
		t.Fatalf("direct worktree response lost its best-effort rows: %s (%v)", direct.Body, err)
	}
	projectRefreshDone(t, a)
	t.Log("one status failure retained A's dirty count, published B's update and kept membership and direct listing usable")

	for _, path := range []string{mode, filepath.Join(created.Path, "dirty.txt")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(3 * time.Second)
	expireProjectList(a)
	projectRead(t, router, "/projects")
	projectRefreshDone(t, a)
	if row := projectSummaries(t, projectRead(t, router, "/projects"))[key]; row.Unfinished != 0 {
		t.Fatalf("recovered status did not replace the retained dirty count: %+v", row)
	}
	t.Log("a successful status retry replaced A's retained dirty count")
}

func TestProjectListReviewCachedReadDuringSQLiteWrite(t *testing.T) {
	a, router, repo, _ := projectListFixture(t)
	db := projectSQLFixture(t, a)
	key, _ := a.Projects.Add(repo, "SQLite")
	var active atomic.Bool
	a.NativeBackend = projectSessionObserver{list: func(context.Context) ([]sessionbackend.SessionSummary, error) {
		if !active.Load() {
			return nil, nil
		}
		return []sessionbackend.SessionSummary{{ID: "fixture-session", HomeDir: repo, Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive}}, nil
	}}
	warm := projectRead(t, router, "/projects").Body.String()
	db.SetMaxOpenConns(1)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = tx.Rollback()
		projectRefreshDone(t, a)
	}()
	waiting := db.Stats().WaitCount
	active.Store(true)
	expireProjectList(a)
	projectRead(t, router, "/projects")
	projectWaitFor(t, "a blocked catalog transaction", func() bool { return db.Stats().WaitCount > waiting })
	started := time.Now()
	select {
	case w := <-projectListHTTP(router, context.Background(), "/projects"):
		if w.Code != 200 || w.Body.String() != warm {
			t.Fatalf("read during catalog write: %d %s", w.Code, w.Body)
		}
	case <-time.After(400 * time.Millisecond):
		t.Fatal("cached GET blocked behind the SQLite catalog write")
	}
	t.Logf("cached GET returned in %s while the SQLite writer was blocked", time.Since(started).Round(time.Microsecond))
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	projectRefreshDone(t, a)
	if got := projectSummaries(t, projectRead(t, router, "/projects"))[key]; got.Sessions != 1 {
		t.Fatalf("background SQLite write did not finish: %+v", got)
	}
}
