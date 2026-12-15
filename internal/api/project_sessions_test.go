package api

import (
	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/api/internal/apitest"

	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/race"
	sessionhost "github.com/ybz21/Roami/internal/session/host"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/worktree"
)

func TestProjectMembershipIncludesSessionsBeyondTopThree(t *testing.T) {
	if apitest.RunInLifecycleInstance(t) {
		return
	}
	tmp := t.TempDir()
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	repo := apitest.InitGitRepo(t, tmp)
	h := New("", os.Getenv("ROAMI_DATA"))
	h.NativeBackend = host
	id := h.Projects.Touch(repo)
	for i := 0; i < 6; i++ {
		if _, err := host.Create(context.Background(), sessionbackend.CreateSpec{SessionID: fmt.Sprintf("member-%d", i), Dir: repo}); err != nil {
			t.Fatal(err)
		}
	}
	r := gin.New()
	r.GET("/projects", h.ProjectsList)
	req := httptest.NewRequest("GET", "/projects?sessionProject="+id, nil)
	response := httptest.NewRecorder()
	r.ServeHTTP(response, req)
	if response.Code != 200 {
		t.Fatalf("membership: %d %s", response.Code, response.Body)
	}
	var result struct {
		Data struct {
			Sessions []observedSession `json:"sessions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Data.Sessions) != 6 {
		t.Fatalf("full membership lost rows: %+v", result.Data.Sessions)
	}
	if result.Data.Sessions[5].Name != "member-5" {
		t.Fatalf("sixth session not discoverable: %+v", result.Data.Sessions)
	}
}

type renderedNativeSession struct {
	sessionbackend.SessionBackend
	state sessionbackend.SessionState
}

func (b renderedNativeSession) List(context.Context) ([]sessionbackend.SessionSummary, error) {
	st := b.state
	return []sessionbackend.SessionSummary{{
		ID: st.SessionID, Label: st.Label, Backend: st.Backend, HostInstanceID: st.HostInstanceID, Status: st.Status,
		Dir: st.Cwd, HomeDir: st.HomeDir, PID: st.PID, CreatedAt: st.CreatedAt, LastActivityAt: st.LastActivityAt,
	}}, nil
}

func (b renderedNativeSession) Observe(_ context.Context, id string) (sessionbackend.SessionState, error) {
	if id != b.state.SessionID {
		return sessionbackend.SessionState{}, fmt.Errorf("missing native session %q", id)
	}
	return b.state, nil
}

func (b renderedNativeSession) Capture(context.Context, sessionbackend.Target, sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	return sessionbackend.CaptureResult{}, nil
}

type legacyNativeSessionList struct{ sessionbackend.SessionBackend }

func (b legacyNativeSessionList) List(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
	rows, err := b.SessionBackend.List(ctx)
	for i := range rows {
		rows[i].HomeDir, rows[i].PID = "", 0
	}
	return rows, err
}

func TestNativeTerminalTaskMembershipAndRenderedChat(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep is unavailable")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	apitest.IsolateStorage(t, tmp)
	a, router, _ := projectFacadeFixture(t)
	bin := filepath.Join(tmp, "session-list")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$*\" = 'ls --json' ] && printf '[]\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_BIN", bin)
	a.CLI = apitest.Command{Bin: bin}
	a.WT = worktree.New(tmp, a.Meta)
	a.WT.SetNativeSessionSource(func(ctx context.Context) []sessionbackend.SessionSummary {
		return a.sessionsRoutes().ListNativeSummaries(ctx)
	})
	a.Races = race.NewStore(tmp, a.Meta)
	repo := apitest.InitGitRepo(t, tmp)
	project := a.Projects.Touch(repo)
	wt, err := a.WT.Create(ctx, worktree.CreateReq{Dir: repo, Base: "main", Branch: "rendered-task"})
	if err != nil {
		t.Fatal(err)
	}
	otherDir := t.TempDir()
	process := exec.Command(sleep, "30")
	process.Args[0] = "codex"
	process.Dir = otherDir
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = process.Process.Kill()
		_ = process.Wait()
	})
	deadline := time.Now().Add(3 * time.Second)
	for {
		kind, _ := conversations.FindRunningAgent(process.Process.Pid)
		if kind == "codex" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child process %d identifies as %q, want Codex", process.Process.Pid, kind)
		}
		time.Sleep(10 * time.Millisecond)
	}
	now := time.Now()
	ref := sessionbackend.SessionState{
		SessionID: "2026-1129-2015-aaaa", Label: "Rendered task", Backend: sessionbackend.BackendNative,
		HostInstanceID: "native-terminal-test", Status: sessionbackend.StatusAlive, PID: process.Process.Pid,
		Cwd: otherDir, HomeDir: wt.Path, CreatedAt: now, LastActivityAt: now,
	}
	host := renderedNativeSession{state: ref}
	a.NativeBackend = host
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	rollout := filepath.Join(codexHome, "sessions", now.Format("2006/01/02"), "rollout-"+now.Format("2006-01-02T15-04-05")+"-f7330902-ec20-4357-84d2-d5bca18ede9b.jsonl")
	if err := os.MkdirAll(filepath.Dir(rollout), 0700); err != nil {
		t.Fatal(err)
	}
	transcript := fmt.Sprintf("{\"timestamp\":%q,\"type\":\"session_meta\",\"payload\":{\"cwd\":%q}}\n", now.UTC().Format(time.RFC3339Nano), otherDir) +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Native conversation"}]}}` + "\n"
	if err := os.WriteFile(rollout, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	router.GET("/projects", a.ProjectsList)
	router.GET("/git/worktrees", a.WorktreeList)
	router.GET("/sessions/overview", a.SessionsOverview)
	router.GET("/sessions/agents", a.SessionAgents)
	router.GET("/sessions/:name/codex", a.CodexStatus)
	router.GET("/sessions/:name/codex-transcript", a.CodexTranscript)
	verify := func() {
		t.Helper()
		for _, tc := range []struct{ path, want string }{
			{"/projects?sessionProject=" + project, `"name":"` + ref.SessionID + `"`},
			{"/git/worktrees?dir=" + url.QueryEscape(repo), `"session":"` + ref.SessionID + `"`},
			{"/sessions/overview", `"worktree":"` + wt.Path + `"`},
			{"/sessions/agents", `"` + ref.SessionID + `":"codex"`},
			{"/sessions/" + ref.SessionID + "/codex", `"file":"` + rollout + `"`},
			{"/sessions/" + ref.SessionID + "/codex-transcript", "Native conversation"},
		} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
			if w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) {
				t.Errorf("%s: want %s, got %d %s", tc.path, tc.want, w.Code, w.Body.String())
			}
		}
	}
	verify()
	if _, err := a.Meta.SQL().Exec(`INSERT INTO sessions(id,status,backend,host_instance_id,home_dir)
		VALUES(?,'live','native',?,?)`, ref.SessionID, ref.HostInstanceID, wt.Path); err != nil {
		t.Fatal(err)
	}
	a.NativeBackend = legacyNativeSessionList{host}
	verify()
}
