package projects

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/api/race"
	"github.com/ybz21/Roami/internal/api/sessions"
	"github.com/ybz21/Roami/internal/metadb"
	"github.com/ybz21/Roami/internal/project"
	"github.com/ybz21/Roami/internal/worktree"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type projectListTestHandler struct {
	*Handler
	sessionRoutes *sessions.Handler
}

func projectListFixture(t *testing.T) (*projectListTestHandler, *gin.Engine, string, string) {
	t.Helper()
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	cli := filepath.Join(root, "sessions")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nprintf '[]\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := metadb.NewLocal(nil)
	wt := worktree.New(root, meta)
	sessionRoutes := &sessions.Handler{WT: wt, Live: &sessions.LiveState{}}
	h := &Handler{CLI: apitest.Command{Bin: cli}, WT: wt, Projects: project.NewStore(root, meta),
		Races: race.NewStore(root, meta), Cache: &ListCache{}, Sessions: sessionRoutes}
	a := &projectListTestHandler{Handler: h, sessionRoutes: sessionRoutes}
	sessionRoutes.Projects = h.Projects
	wt.SetNativeSessionSource(sessionRoutes.ListNativeSummaries)
	wt.SetListInvalidation(a.Cache.Invalidate)
	key, _ := a.Projects.Add(repo, "Fixture")
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/projects", a.ProjectsList)
	router.POST("/projects", a.ProjectCreate)
	router.PATCH("/projects/:key/prefs", a.ProjectPrefs)
	router.DELETE("/projects/:key", a.ProjectDelete)
	router.POST("/git/worktrees", sessionRoutes.WorktreeCreate)
	router.GET("/git/worktrees", sessionRoutes.WorktreeList)
	return a, router, repo, key
}

func expireProjectList(a *projectListTestHandler) {
	a.Cache.mu.Lock()
	a.Cache.freshUntil = time.Time{}
	a.Cache.mu.Unlock()
}

func waitProjectListTest[T any](t *testing.T, value <-chan T) T {
	t.Helper()
	select {
	case result := <-value:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for project list")
		var zero T
		return zero
	}
}

func projectListHTTP(router *gin.Engine, ctx context.Context, path string) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path, nil).WithContext(ctx))
		done <- w
	}()
	return done
}

func TestProjectListSWRCoalescesColdAndExpiredReads(t *testing.T) {
	a, router, _, key := projectListFixture(t)
	started := make(chan int, 16)
	cold, refresh := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		for _, gate := range []chan struct{}{cold, refresh} {
			select {
			case <-gate:
			default:
				close(gate)
			}
		}
	})
	var calls atomic.Int32
	a.sessionRoutes.NativeBackend = apitest.SessionObserver{ListSessions: func(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
		n := int(calls.Add(1))
		started <- n
		switch n {
		case 1:
			<-cold
			return nil, nil
		case 2:
			<-refresh
		}
		return []sessionbackend.SessionSummary{{ID: "new-session", Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive}}, nil
	}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := projectListHTTP(router, ctx, "/projects")
	waitProjectListTest(t, started)
	requests := make([]<-chan *httptest.ResponseRecorder, 8)
	for i := range requests {
		requests[i] = projectListHTTP(router, context.Background(), "/projects")
	}
	select {
	case <-first:
		t.Fatal("cold request returned before collecting data")
	case n := <-started:
		t.Fatalf("cold request started duplicate refresh %d", n)
	case <-time.After(40 * time.Millisecond):
	}
	cancel()
	waitProjectListTest(t, first)
	close(cold)
	var snapshot string
	for _, req := range requests {
		w := waitProjectListTest(t, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), key) {
			t.Fatalf("cold request: %d %s", w.Code, w.Body)
		}
		snapshot = w.Body.String()
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("cold requests ran %d refreshes", n)
	}

	expireProjectList(a)
	start := time.Now()
	w := waitProjectListTest(t, projectListHTTP(router, context.Background(), "/projects"))
	if w.Code != 200 || w.Body.String() != snapshot {
		t.Fatalf("expired snapshot: %d %s", w.Code, w.Body)
	}
	t.Logf("expired GET returned in %s while refresh was held", time.Since(start).Round(time.Microsecond))
	waitProjectListTest(t, started)
	a.Cache.mu.Lock()
	pending := a.Cache.refresh
	a.Cache.mu.Unlock()
	for range requests {
		w = waitProjectListTest(t, projectListHTTP(router, context.Background(), "/projects"))
		if w.Code != 200 || w.Body.String() != snapshot {
			t.Fatalf("concurrent expired GET: %d %s", w.Code, w.Body)
		}
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("expired requests ran %d total refreshes", n)
	}
	close(refresh)
	waitProjectListTest(t, pending.done)
	w = waitProjectListTest(t, projectListHTTP(router, context.Background(), "/projects"))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "new-session") {
		t.Fatalf("background result: %d %s", w.Code, w.Body)
	}
	t.Log("cold callers shared one refresh; expired callers shared one refresh; the next GET saw the updated session")
}

func TestProjectListSWRWriteFencesOldRefresh(t *testing.T) {
	a, router, repo, key := projectListFixture(t)
	untouched := filepath.Join(t.TempDir(), "untouched")
	if err := os.Mkdir(untouched, 0700); err != nil {
		t.Fatal(err)
	}
	otherKey, _ := a.Projects.Add(untouched, "Will delete")
	started, release := make(chan struct{}), make(chan struct{})
	released := false
	var calls atomic.Int32
	a.sessionRoutes.NativeBackend = apitest.SessionObserver{ListSessions: func(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
		if calls.Add(1) == 2 {
			close(started)
			<-release // Simulate an old observation that finishes after the new snapshot.
			return []sessionbackend.SessionSummary{{ID: "obsolete-session", Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive}}, nil
		}
		return nil, nil
	}}
	ctx := context.Background()
	w := waitProjectListTest(t, projectListHTTP(router, ctx, "/projects"))
	if w.Code != 200 || !strings.Contains(w.Body.String(), otherKey) {
		t.Fatalf("initial list: %d %s", w.Code, w.Body)
	}
	expireProjectList(a)
	waitProjectListTest(t, projectListHTTP(router, ctx, "/projects"))
	waitProjectListTest(t, started)
	a.Cache.mu.Lock()
	old := a.Cache.refresh
	a.Cache.mu.Unlock()
	t.Cleanup(func() {
		if !released {
			close(release)
		}
		<-old.done
	})
	projectOKRRequest(t, router, "PATCH", "/projects/"+key+"/prefs", `{"displayName":"Updated","pinned":true}`, http.StatusOK)
	projectOKRRequest(t, router, "DELETE", "/projects/"+otherKey, "", http.StatusOK)
	w = waitProjectListTest(t, projectListHTTP(router, ctx, "/projects"))
	want := w.Body.String()
	if w.Code != 200 || !strings.Contains(want, `"name":"Updated"`) || !strings.Contains(want, `"pinned":true`) ||
		!strings.Contains(want, `"worktrees":0`) || strings.Contains(want, otherKey) {
		t.Fatalf("post-write list: %d %s", w.Code, w.Body)
	}
	projectOKRRequest(t, router, "POST", "/git/worktrees", `{"dir":`+strconv.Quote(repo)+`,"base":"main","branch":"new-worktree"}`, http.StatusOK)
	w = waitProjectListTest(t, projectListHTTP(router, ctx, "/projects"))
	want = w.Body.String()
	if w.Code != 200 || !strings.Contains(want, `"worktrees":1`) {
		t.Fatalf("post-worktree-write list: %d %s", w.Code, w.Body)
	}
	// The old refresh must still be pending when the new result is published.
	select {
	case <-old.done:
		t.Fatal("old refresh completed before the post-write read")
	default:
	}
	close(release)
	released = true
	waitProjectListTest(t, old.done)
	w = waitProjectListTest(t, projectListHTTP(router, ctx, "/projects"))
	if w.Code != 200 || w.Body.String() != want {
		t.Fatalf("old refresh republished: %d %s", w.Code, w.Body)
	}
	t.Log("rename, pin, delete and worktree creation were visible before the obsolete refresh finished")
}

func TestProjectListSWRKeepsSnapshotOnSessionFailure(t *testing.T) {
	a, router, _, _ := projectListFixture(t)
	var mode atomic.Int32
	a.sessionRoutes.NativeBackend = apitest.SessionObserver{ListSessions: func(context.Context) ([]sessionbackend.SessionSummary, error) {
		switch mode.Load() {
		case 1:
			return nil, errors.New("fixture session observation failure")
		case 2:
			return []sessionbackend.SessionSummary{{ID: "recovered-session", Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive}}, nil
		default:
			return nil, nil
		}
	}}
	first := projectRead(t, router, "/projects")
	if first.Code != 200 || !strings.Contains(first.Body.String(), "Fixture") {
		t.Fatalf("cold list: %d %s", first.Code, first.Body)
	}
	mode.Store(1)
	expireProjectList(a)
	projectRead(t, router, "/projects")
	projectRefreshDone(t, a)
	a.Cache.mu.Lock()
	retryScheduled := !a.Cache.retryAfter.IsZero()
	a.Cache.mu.Unlock()
	if !retryScheduled {
		t.Fatal("failed session refresh did not set a retry time")
	}
	if failed := projectRead(t, router, "/projects"); failed.Code != 200 || failed.Body.String() != first.Body.String() {
		t.Fatalf("failed refresh replaced the snapshot: %d %s", failed.Code, failed.Body)
	}
	mode.Store(2)
	projectWaitFor(t, "session retry", func() bool {
		w := projectRead(t, router, "/projects")
		return w.Code == 200 && strings.Contains(w.Body.String(), "recovered-session")
	})
	t.Log("session failure preserved the whole snapshot; the next attempt published the recovered session")
}

func TestProjectListThrottlesArchivedColdRepoRescan(t *testing.T) {
	a, router, repo, key := projectListFixture(t)
	a.Projects.SetArchived(key, time.Now().Add(-24*time.Hour).Unix())
	dir := projectGitFixture(t, repo, `
if [ "$2" = "$ROAMI_FIXTURE_REPO" ] && [ "$5" = worktree ] && [ "$6" = list ]; then
	printf 'list\n' >> "$ROAMI_FIXTURE_DIR/list.log"
fi`)
	logPath := filepath.Join(dir, "list.log")

	// First read warms the worktree cache.
	if w := projectRead(t, router, "/projects"); w.Code != http.StatusOK {
		t.Fatalf("first read: %d %s", w.Code, w.Body)
	}
	count := func() int {
		b, err := os.ReadFile(logPath)
		if err != nil {
			return 0
		}
		return strings.Count(string(b), "list\n")
	}
	before := count()
	if before == 0 {
		t.Fatal("expected initial worktree list scan")
	}

	// Expire /projects SWR cache and refresh again: archived cold repo must reuse its cached worktree inventory
	// instead of spawning another worktree list + status scan immediately.
	expireProjectList(a)
	projectRead(t, router, "/projects")
	projectRefreshDone(t, a)
	if after := count(); after != before {
		t.Fatalf("archived cold project was rescanned on /projects refresh: before=%d after=%d", before, after)
	}
}
