package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/api/race"
	"github.com/ybz21/Roami/internal/api/sessions"
	"github.com/ybz21/Roami/internal/metadb"
	"github.com/ybz21/Roami/internal/project"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/worktree"
)

type persistCall struct {
	session   string
	projectID string
}

type recordingSessionReader struct {
	sessionReader
	mu    sync.Mutex
	calls []persistCall
}

func (r *recordingSessionReader) PersistSessionProject(session, projectID string) {
	r.mu.Lock()
	r.calls = append(r.calls, persistCall{session: session, projectID: projectID})
	r.mu.Unlock()
	r.sessionReader.PersistSessionProject(session, projectID)
}

func (r *recordingSessionReader) recorded() []persistCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]persistCall, len(r.calls))
	copy(out, r.calls)
	return out
}

func canonicalTestPath(t *testing.T, p string) string {
	t.Helper()
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(p)
}

func projectAttributionFixture(t *testing.T) (*Handler, *sessions.Handler, *recordingSessionReader, *gin.Engine, string) {
	t.Helper()
	root := canonicalTestPath(t, t.TempDir())
	apitest.IsolateStorage(t, root)
	cli := filepath.Join(root, "sessions")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nprintf '[]\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := metadb.NewLocal(nil)
	wt := worktree.New(root, meta)
	sessionRoutes := &sessions.Handler{WT: wt, Live: &sessions.LiveState{}}
	recorder := &recordingSessionReader{sessionReader: sessionRoutes}
	h := &Handler{
		CLI:      apitest.Command{Bin: cli},
		WT:       wt,
		Projects: project.NewStore(root, meta),
		Races:    race.NewStore(root, meta),
		Cache:    &ListCache{},
		Sessions: recorder,
	}
	sessionRoutes.Projects = h.Projects
	wt.SetNativeSessionSource(sessionRoutes.ListNativeSummaries)
	wt.SetListInvalidation(h.Cache.Invalidate)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/projects", h.ProjectsList)
	return h, sessionRoutes, recorder, router, root
}

func decodeProjectList(t *testing.T, router *gin.Engine) (map[string]projectSummary, []projectSession) {
	t.Helper()
	w := projectRead(t, router, "/projects")
	var result struct {
		Data struct {
			Projects []projectSummary `json:"projects"`
			Loose    []projectSession `json:"loose"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != http.StatusOK || err != nil {
		t.Fatalf("GET /projects: %d %s (%v)", w.Code, w.Body, err)
	}
	byKey := make(map[string]projectSummary, len(result.Data.Projects))
	for _, p := range result.Data.Projects {
		byKey[p.Key] = p
	}
	return byKey, result.Data.Loose
}

func decodeProjectDetailSessions(t *testing.T, router *gin.Engine, projectKey string) []projectSession {
	t.Helper()
	w := projectRead(t, router, "/projects?sessionProject="+projectKey)
	var result struct {
		Data struct {
			ProjectID string           `json:"projectId"`
			Sessions  []projectSession `json:"sessions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != http.StatusOK || err != nil {
		t.Fatalf("GET /projects?sessionProject=%s: %d %s (%v)", projectKey, w.Code, w.Body, err)
	}
	if result.Data.ProjectID != projectKey {
		t.Fatalf("projectId = %q, want %q", result.Data.ProjectID, projectKey)
	}
	return result.Data.Sessions
}

func TestMatchLongestProjectDir(t *testing.T) {
	candidates := []projectDirCandidate{
		{Key: "codes", Dir: "/workspace/codes"},
		{Key: "ttmux", Dir: "/workspace/codes/ttmux"},
		{Key: "sub", Dir: "/workspace/codes/sub/"},
		{Key: "root", Dir: "/"},
	}

	tests := []struct {
		name string
		home string
		want string
	}{
		{
			name: "removed worktree inside child git repo prefers git repo over parent non-git dir",
			home: "/workspace/codes/ttmux/.worktrees/removed-wt",
			want: "ttmux",
		},
		{
			name: "sibling dir sharing prefix string stays in parent project",
			home: "/workspace/codes/ttmux-other/work",
			want: "codes",
		},
		{
			name: "nested non-git dir picks deepest match",
			home: "/workspace/codes/sub/notes",
			want: "sub",
		},
		{
			name: "exact match with trailing slash",
			home: "/workspace/codes/ttmux/",
			want: "ttmux",
		},
		{
			name: "root fallback works cleanly",
			home: "/other/place",
			want: "root",
		},
		{
			name: "empty home matches nothing",
			home: "",
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			idx := matchLongestProjectDir(candidates, tc.home)
			got := ""
			if idx >= 0 {
				got = candidates[idx].Key
			}
			if got != tc.want {
				t.Fatalf("matchLongestProjectDir(%q) = %q, want %q", tc.home, got, tc.want)
			}
		})
	}
}

func TestProjectSessionAttributionDeletedWorktreeNotHijackedByParentNonGit(t *testing.T) {
	h, sessionRoutes, recorder, router, root := projectAttributionFixture(t)

	codesDir := filepath.Join(root, "codes")
	if err := os.MkdirAll(codesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoDir := canonicalTestPath(t, apitest.InitGitRepo(t, codesDir))
	siblingDir := filepath.Join(codesDir, "repo-other")
	if err := os.MkdirAll(siblingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	removedWorktreeDir := filepath.Join(repoDir, ".worktrees", "removed-wt")

	parentKey, _ := h.Projects.Add(codesDir, "codes")
	gitKey, _ := h.Projects.Add(repoDir, "Roami")

	sessionRoutes.NativeBackend = apitest.SessionObserver{
		ListSessions: func(context.Context) ([]sessionbackend.SessionSummary, error) {
			return []sessionbackend.SessionSummary{
				{
					ID:      "deleted-wt-session",
					HomeDir: removedWorktreeDir,
					Backend: sessionbackend.BackendNative,
					Status:  sessionbackend.StatusAlive,
				},
			}, nil
		},
	}

	// Verify list view attribution.
	summaries, loose := decodeProjectList(t, router)
	if len(loose) != 0 {
		t.Fatalf("expected no loose sessions, got %+v", loose)
	}
	gitProj := summaries[gitKey]
	parentProj := summaries[parentKey]
	if !gitProj.Git || gitProj.Sessions != 1 || len(gitProj.Top) != 1 || gitProj.Top[0].Name != "deleted-wt-session" || gitProj.Archived {
		t.Fatalf("expected deleted-wt-session under child git project %s, got %+v", gitKey, gitProj)
	}
	if parentProj.Git || parentProj.Sessions != 0 || len(parentProj.Top) != 0 {
		t.Fatalf("parent non-git project hijacked child git session: %+v", parentProj)
	}

	// Verify detail view (?sessionProject=) matches list view for both projects.
	gitDetail := decodeProjectDetailSessions(t, router, gitKey)
	if len(gitDetail) != 1 || gitDetail[0].Name != "deleted-wt-session" {
		t.Fatalf("git project detail sessions = %+v, want [deleted-wt-session]", gitDetail)
	}
	parentDetail := decodeProjectDetailSessions(t, router, parentKey)
	if len(parentDetail) != 0 {
		t.Fatalf("parent non-git project detail sessions = %+v, want []", parentDetail)
	}

	// Verify PersistSessionProject only targeted gitKey, never parentKey.
	calls := recorder.recorded()
	if len(calls) == 0 {
		t.Fatal("expected PersistSessionProject to be called for deleted-wt-session")
	}
	for _, call := range calls {
		if call.session == "deleted-wt-session" && call.projectID != gitKey {
			t.Fatalf("PersistSessionProject overwrote deleted-wt-session to %q, want %q", call.projectID, gitKey)
		}
	}

	// Also ensure a sibling path (/codes/repo-other) outside the git repo still belongs to parent non-git project.
	h.Cache.Invalidate()
	sessionRoutes.NativeBackend = apitest.SessionObserver{
		ListSessions: func(context.Context) ([]sessionbackend.SessionSummary, error) {
			return []sessionbackend.SessionSummary{
				{
					ID:      "deleted-wt-session",
					HomeDir: removedWorktreeDir,
					Backend: sessionbackend.BackendNative,
					Status:  sessionbackend.StatusAlive,
				},
				{
					ID:      "sibling-session",
					HomeDir: siblingDir,
					Backend: sessionbackend.BackendNative,
					Status:  sessionbackend.StatusAlive,
				},
			}, nil
		},
	}

	summaries, loose = decodeProjectList(t, router)
	if len(loose) != 0 {
		t.Fatalf("expected no loose sessions, got %+v", loose)
	}
	if summaries[gitKey].Sessions != 1 || summaries[gitKey].Top[0].Name != "deleted-wt-session" {
		t.Fatalf("git project sessions mismatch: %+v", summaries[gitKey])
	}
	if summaries[parentKey].Sessions != 1 || summaries[parentKey].Top[0].Name != "sibling-session" {
		t.Fatalf("parent non-git project should only own sibling-session: %+v", summaries[parentKey])
	}
	if got := decodeProjectDetailSessions(t, router, parentKey); len(got) != 1 || got[0].Name != "sibling-session" {
		t.Fatalf("parent detail sessions = %+v, want [sibling-session]", got)
	}
	if got := decodeProjectDetailSessions(t, router, gitKey); len(got) != 1 || got[0].Name != "deleted-wt-session" {
		t.Fatalf("git detail sessions = %+v, want [deleted-wt-session]", got)
	}
}

func TestProjectSessionAttributionNestedNonGitLongestPrefix(t *testing.T) {
	h, sessionRoutes, recorder, router, root := projectAttributionFixture(t)

	codesDir := filepath.Join(root, "codes")
	subDir := filepath.Join(codesDir, "sub")
	workDir := filepath.Join(subDir, "notes")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	parentKey, _ := h.Projects.Add(codesDir, "codes")
	subKey, _ := h.Projects.Add(subDir, "sub")

	sessionRoutes.NativeBackend = apitest.SessionObserver{
		ListSessions: func(context.Context) ([]sessionbackend.SessionSummary, error) {
			return []sessionbackend.SessionSummary{
				{
					ID:      "nested-session",
					HomeDir: workDir,
					Backend: sessionbackend.BackendNative,
					Status:  sessionbackend.StatusAlive,
				},
			}, nil
		},
	}

	summaries, loose := decodeProjectList(t, router)
	if len(loose) != 0 {
		t.Fatalf("expected no loose sessions, got %+v", loose)
	}
	if summaries[subKey].Sessions != 1 || len(summaries[subKey].Top) != 1 || summaries[subKey].Top[0].Name != "nested-session" {
		t.Fatalf("nested non-git project %s did not claim nested-session: %+v", subKey, summaries[subKey])
	}
	if summaries[parentKey].Sessions != 0 {
		t.Fatalf("parent non-git project %s should have 0 sessions, got %+v", parentKey, summaries[parentKey])
	}

	if got := decodeProjectDetailSessions(t, router, subKey); len(got) != 1 || got[0].Name != "nested-session" {
		t.Fatalf("sub detail sessions = %+v, want [nested-session]", got)
	}
	if got := decodeProjectDetailSessions(t, router, parentKey); len(got) != 0 {
		t.Fatalf("parent detail sessions = %+v, want []", got)
	}

	for _, call := range recorder.recorded() {
		if call.session == "nested-session" && call.projectID != subKey {
			t.Fatalf("nested-session persisted to %q, want %q", call.projectID, subKey)
		}
	}
}

func TestProjectSessionAttributionExternalWorktreePrefersLiveGitRepo(t *testing.T) {
	h, sessionRoutes, recorder, router, root := projectAttributionFixture(t)

	codesDir := filepath.Join(root, "codes")
	extParentDir := filepath.Join(root, "ext-parent")
	if err := os.MkdirAll(codesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extParentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoDir := canonicalTestPath(t, apitest.InitGitRepo(t, codesDir))
	extWtDir := filepath.Join(extParentDir, "ext-wt")
	cmd := exec.Command("git", "-C", repoDir, "worktree", "add", "-b", "feat-external", extWtDir)
	cmd.Env = apitest.ScrubGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	extWtDir = canonicalTestPath(t, extWtDir)

	codesKey, _ := h.Projects.Add(codesDir, "codes")
	extParentKey, _ := h.Projects.Add(extParentDir, "ext-parent")
	gitKey, _ := h.Projects.Add(repoDir, "Roami")

	sessionRoutes.NativeBackend = apitest.SessionObserver{
		ListSessions: func(context.Context) ([]sessionbackend.SessionSummary, error) {
			return []sessionbackend.SessionSummary{
				{
					ID:      "ext-wt-session",
					HomeDir: extWtDir,
					Backend: sessionbackend.BackendNative,
					Status:  sessionbackend.StatusAlive,
				},
			}, nil
		},
	}

	summaries, loose := decodeProjectList(t, router)
	if len(loose) != 0 {
		t.Fatalf("expected no loose sessions, got %+v", loose)
	}
	gitProj := summaries[gitKey]
	if gitProj.Sessions != 1 || len(gitProj.Top) != 1 || gitProj.Top[0].Name != "ext-wt-session" || !gitProj.Top[0].Linked || gitProj.Top[0].Branch != "feat-external" {
		t.Fatalf("external worktree session was not attributed to git repo with branch metadata: %+v", gitProj)
	}
	if summaries[extParentKey].Sessions != 0 || summaries[codesKey].Sessions != 0 {
		t.Fatalf("non-git projects should have 0 sessions: extParent=%+v codes=%+v", summaries[extParentKey], summaries[codesKey])
	}

	gitDetail := decodeProjectDetailSessions(t, router, gitKey)
	if len(gitDetail) != 1 || gitDetail[0].Name != "ext-wt-session" || !gitDetail[0].Linked || gitDetail[0].Branch != "feat-external" {
		t.Fatalf("git detail sessions = %+v, want [ext-wt-session]", gitDetail)
	}
	if got := decodeProjectDetailSessions(t, router, extParentKey); len(got) != 0 {
		t.Fatalf("extParent detail sessions = %+v, want []", got)
	}
	if got := decodeProjectDetailSessions(t, router, codesKey); len(got) != 0 {
		t.Fatalf("codes detail sessions = %+v, want []", got)
	}

	for _, call := range recorder.recorded() {
		if call.session == "ext-wt-session" && call.projectID != gitKey {
			t.Fatalf("ext-wt-session persisted to %q, want %q", call.projectID, gitKey)
		}
	}
}
