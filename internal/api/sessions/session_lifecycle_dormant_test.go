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
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/id"
	"github.com/ybz21/Roami/internal/revive"

	runtime "github.com/ybz21/Roami/internal/runtime"

	life "github.com/ybz21/Roami/internal/session/lifecycle"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	sessionhost "github.com/ybz21/Roami/internal/session/host"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"

	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/worktree"
)

func TestDormantSessionClose(t *testing.T) {
	t.Parallel()
	if apitest.RunInLifecycleInstance(t) {
		return
	}
	ctx := context.Background()
	rt := runtime.New()
	h := newSessionFixture(rt.DataDir)
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	h.NativeBackend = host
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = gitcontext.ForDirectory(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	git("-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "initial")

	router := gin.New()
	router.GET("/sessions/:name/worktree-status", h.SessionWorktreeStatus)
	router.POST("/operations", h.LifecycleAccept)
	router.POST("/operations/:operation/:action", h.LifecycleAction)
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, path, bytes.NewReader(payload)))
		return response
	}
	worker := life.Worker{Store: h.Lifecycle, Steps: h.lifecycleSteps}
	for _, mode := range []string{"keep", "discard", "changed", "shared", "restored"} {
		t.Run(mode, func(t *testing.T) {
			name := id.New()
			workspace, err := h.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "close-" + mode, Base: "main"})
			if err != nil {
				t.Fatal(err)
			}
			if err := meta.Put(sessmeta.Row{Session: name, InitialCwd: workspace.Path, Backend: string(sessionbackend.BackendNative), HostInstanceID: "previous-host"}); err != nil {
				t.Fatal(err)
			}
			meta.ReconcileHostGone("native", "previous-host", "close-test-boot")
			before, exists := meta.Get(name)
			if !exists || before.DiedReason != "host-restart" || before.DiedAt == "" {
				t.Fatalf("fixture did not enter dormancy: %+v", before)
			}

			preflight := call("GET", "/sessions/"+name+"/worktree-status", nil)
			var status struct {
				Data struct {
					Path            string `json:"path"`
					Snapshot        string `json:"snapshot"`
					SessionIdentity string `json:"sessionIdentity"`
				}
			}
			if err := json.Unmarshal(preflight.Body.Bytes(), &status); err != nil || preflight.Code != http.StatusOK ||
				status.Data.Path != workspace.Path || status.Data.Snapshot == "" {
				t.Fatalf("close preflight: %s", preflight.Body.String())
			}
			action := "discard"
			switch mode {
			case "keep":
				action = "keep"
			case "changed":
				if err := os.WriteFile(filepath.Join(workspace.Path, "late-file"), []byte("keep this"), 0600); err != nil {
					t.Fatal(err)
				}
			case "shared":
				if err := meta.Put(sessmeta.Row{Session: id.New(), InitialCwd: workspace.Path, Backend: string(sessionbackend.BackendNative), HostInstanceID: "previous-host"}); err != nil {
					t.Fatal(err)
				}
				meta.ReconcileHostGone("native", "previous-host", "close-test-boot")
			case "restored":
				if _, err := revive.ReviveDormantWithBackend(rt, meta, name, host); err != nil {
					t.Fatal(err)
				}
			}
			accepted := call("POST", "/operations", map[string]any{"kind": "close", "resourceId": name, "requestKey": "close-" + name,
				"intent": life.Intent{Mode: action, Path: status.Data.Path, Snapshot: status.Data.Snapshot, SessionIdentity: status.Data.SessionIdentity}})
			if accepted.Code != http.StatusAccepted {
				t.Fatalf("close %s: HTTP %d %s", mode, accepted.Code, accepted.Body.String())
			}
			var response struct{ Data life.Operation }
			if err := json.Unmarshal(accepted.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if err := worker.RunOne(ctx, response.Data.ID); err != nil {
				t.Fatal(err)
			}
			closed, err := h.Lifecycle.Get(response.Data.ID)
			if err != nil {
				t.Fatal(err)
			}
			blocked := map[string]string{
				"changed":  "LIFECYCLE_WORKSPACE_CHANGED",
				"shared":   "LIFECYCLE_WORKSPACE_PROTECTED",
				"restored": "LIFECYCLE_IDENTITY_CHANGED",
			}[mode]
			if blocked != "" {
				if closed.State != "attention" || closed.ErrorCode != blocked || closed.Has("remove") {
					t.Fatalf("stale confirmation reached cleanup: %+v", closed)
				}
				if _, err := os.Stat(workspace.Path); err != nil {
					t.Fatal(err)
				}
				t.Logf("Cleanup blocked after %s: %s", mode, blocked)
				return
			}
			if closed.State != "succeeded" || !closed.Has("stop") {
				t.Fatalf("close did not complete: %s %s", closed.State, closed.ErrorDetail)
			}
			row, ok := meta.Get(name)
			if !ok || row.DiedReason != "killed" || row.DiedAt != before.DiedAt {
				t.Fatalf("close did not preserve session history: %+v", row)
			}
			for _, dormant := range meta.Dormant() {
				if dormant.Session == name {
					t.Fatal("closed session remained in the dormant list")
				}
			}
			if _, err := revive.ReviveDormantWithBackend(rt, meta, name, host); err == nil {
				t.Fatal("closed session was still eligible for automatic restore")
			}
			_, statErr := os.Stat(workspace.Path)
			branch := exec.Command("git", "-C", repo, "show-ref", "--verify", "--quiet", "refs/heads/"+workspace.Branch)
			branch.Env = gitcontext.ForDirectory(os.Environ())
			branchErr := branch.Run()
			if mode == "discard" && (!os.IsNotExist(statErr) || branchErr == nil) {
				t.Fatalf("discard left the worktree or branch: %v, %v", statErr, branchErr)
			}
			if mode == "keep" && (statErr != nil || branchErr != nil) {
				t.Fatalf("keep removed the worktree or branch: %v, %v", statErr, branchErr)
			}
			t.Logf("Dormant session closed with %s; original history preserved", mode)
		})
	}

	t.Run("transcript-fallback", func(t *testing.T) {
		name := id.New()
		workspace, err := h.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "transcript-worktree", Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		recorded := filepath.Join(t.TempDir(), "removed-worktree")
		agent.Register(dormantTranscriptAgent{Agent: agent.Get("claude"), dir: workspace.Path})
		if err := meta.Put(sessmeta.Row{Session: name, InitialCwd: recorded, Backend: string(sessionbackend.BackendNative), HostInstanceID: "previous-host"}); err != nil {
			t.Fatal(err)
		}
		if err := meta.SetAgentKind(name, "dormant-transcript-fixture"); err != nil {
			t.Fatal(err)
		}
		if err := meta.SetAgentSession(name, "transcript-fixture"); err != nil {
			t.Fatal(err)
		}
		meta.ReconcileHostGone("native", "previous-host", "close-test-boot")
		row, ok := meta.Get(name)
		if !ok || row.Dir() != recorded || row.RecoveryDir() != workspace.Path {
			t.Fatalf("fixture did not have distinct attribution and recovery paths: %+v", row)
		}
		preflight := call("GET", "/sessions/"+name+"/worktree-status", nil)
		var status struct {
			Data struct {
				InWorktree      bool   `json:"inWorktree"`
				Path            string `json:"path"`
				SessionIdentity string `json:"sessionIdentity"`
			}
		}
		if err := json.Unmarshal(preflight.Body.Bytes(), &status); err != nil || preflight.Code != http.StatusOK ||
			status.Data.SessionIdentity == "" || status.Data.InWorktree || status.Data.Path != "" {
			t.Fatalf("transcript directory was published as a worktree target: %s", preflight.Body.String())
		}

		snapshot, err := h.WT.Snapshot(ctx, workspace.Path)
		if err != nil {
			t.Fatal(err)
		}
		accepted := call("POST", "/operations", map[string]any{"kind": "close", "resourceId": name, "requestKey": "close-" + name,
			"intent": life.Intent{Mode: "discard", Path: workspace.Path, Snapshot: snapshot, SessionIdentity: status.Data.SessionIdentity}})
		if accepted.Code != http.StatusAccepted {
			t.Fatalf("close transcript fixture: HTTP %d %s", accepted.Code, accepted.Body.String())
		}
		var response struct{ Data life.Operation }
		if err := json.Unmarshal(accepted.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if err := worker.RunOne(ctx, response.Data.ID); err != nil {
			t.Fatal(err)
		}
		closed, err := h.Lifecycle.Get(response.Data.ID)
		if err != nil || closed.State != "attention" || closed.ErrorCode != "LIFECYCLE_WORKSPACE_PROTECTED" || closed.Has("stop") || closed.Has("remove") {
			t.Fatalf("unattributed worktree reached cleanup: %+v, %v", closed, err)
		}
		if _, err := os.Stat(workspace.Path); err != nil {
			t.Fatal(err)
		}
		git("show-ref", "--verify", "refs/heads/"+workspace.Branch)
		t.Log("Transcript fallback remains recoverable and cannot authorize worktree discard")
	})

	t.Run("ipc-router-cached-owner", func(t *testing.T) {
		ipcRoot := t.TempDir()
		srv, err := sessionipc.NewServer(host, ipcRoot)
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		defer srv.Close()
		serveCtx, cancelServe := context.WithCancel(ctx)
		defer cancelServe()
		go func() { _ = srv.Serve(serveCtx) }()

		client, err := sessionipc.Dial(ctx, srv.Descriptor())
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer client.CloseConn()

		ipcRouter := sessionbackend.NewRouter("native", map[string]sessionbackend.SessionBackend{"native": client})
		prevBackend := h.NativeBackend
		h.NativeBackend = ipcRouter
		defer func() { h.NativeBackend = prevBackend }()

		name := id.New()
		workspace, err := h.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "close-ipc-cached", Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		if err := meta.Put(sessmeta.Row{Session: name, InitialCwd: workspace.Path, Backend: string(sessionbackend.BackendNative), HostInstanceID: "previous-host"}); err != nil {
			t.Fatal(err)
		}
		meta.ReconcileHostGone("native", "previous-host", "close-test-boot")
		// Simulate a stale owner cached in Router from when the session was previously live.
		ipcRouter.BindSession(name, "native")

		preflight := call("GET", "/sessions/"+name+"/worktree-status", nil)
		var status struct {
			Data struct {
				Path            string `json:"path"`
				Snapshot        string `json:"snapshot"`
				SessionIdentity string `json:"sessionIdentity"`
			}
		}
		if err := json.Unmarshal(preflight.Body.Bytes(), &status); err != nil || preflight.Code != http.StatusOK ||
			status.Data.Path != workspace.Path || status.Data.SessionIdentity == "" {
			t.Fatalf("dormant preflight via IPC router failed: HTTP %d %s", preflight.Code, preflight.Body.String())
		}
		accepted := call("POST", "/operations", map[string]any{"kind": "close", "resourceId": name, "requestKey": "close-" + name,
			"intent": life.Intent{Mode: "keep", Path: status.Data.Path, Snapshot: status.Data.Snapshot, SessionIdentity: status.Data.SessionIdentity}})
		if accepted.Code != http.StatusAccepted {
			t.Fatalf("close via IPC router: HTTP %d %s", accepted.Code, accepted.Body.String())
		}
		var response struct{ Data life.Operation }
		if err := json.Unmarshal(accepted.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if err := worker.RunOne(ctx, response.Data.ID); err != nil {
			t.Fatal(err)
		}
		closed, err := h.Lifecycle.Get(response.Data.ID)
		if err != nil || closed.State != "succeeded" || !closed.Has("stop") {
			t.Fatalf("dormant close via IPC router did not succeed: %+v %v", closed, err)
		}
	})

	t.Run("discard-without-snapshot-and-merge-still-requires-snapshot", func(t *testing.T) {
		name := id.New()
		workspace, err := h.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "close-no-snapshot", Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		if err := meta.Put(sessmeta.Row{Session: name, InitialCwd: workspace.Path, Backend: string(sessionbackend.BackendNative), HostInstanceID: "previous-host"}); err != nil {
			t.Fatal(err)
		}
		meta.ReconcileHostGone("native", "previous-host", "close-test-boot")
		preflight := call("GET", "/sessions/"+name+"/worktree-status", nil)
		var status struct {
			Data struct {
				Path            string `json:"path"`
				SessionIdentity string `json:"sessionIdentity"`
			}
		}
		if err := json.Unmarshal(preflight.Body.Bytes(), &status); err != nil || preflight.Code != http.StatusOK || status.Data.SessionIdentity == "" {
			t.Fatalf("preflight: HTTP %d %s", preflight.Code, preflight.Body.String())
		}
		mergeRejected := call("POST", "/operations", map[string]any{"kind": "close", "resourceId": name, "requestKey": "merge-nosnap-" + name,
			"intent": life.Intent{Mode: "merge", Path: status.Data.Path, SessionIdentity: status.Data.SessionIdentity}})
		if mergeRejected.Code != http.StatusConflict {
			t.Fatalf("expected merge without snapshot to be rejected: HTTP %d %s", mergeRejected.Code, mergeRejected.Body.String())
		}
		accepted := call("POST", "/operations", map[string]any{"kind": "close", "resourceId": name, "requestKey": "discard-nosnap-" + name,
			"intent": life.Intent{Mode: "discard", Path: status.Data.Path, SessionIdentity: status.Data.SessionIdentity}})
		if accepted.Code != http.StatusAccepted {
			t.Fatalf("discard without snapshot rejected: HTTP %d %s", accepted.Code, accepted.Body.String())
		}
		var response struct{ Data life.Operation }
		if err := json.Unmarshal(accepted.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if err := worker.RunOne(ctx, response.Data.ID); err != nil {
			t.Fatal(err)
		}
		closed, err := h.Lifecycle.Get(response.Data.ID)
		if err != nil || closed.State != "succeeded" || !closed.Has("remove") || !closed.Has("branch") {
			t.Fatalf("discard without snapshot did not finish: %+v %v", closed, err)
		}
		if _, err := os.Lstat(workspace.Path); !os.IsNotExist(err) {
			t.Fatalf("worktree survived discard without snapshot: %v", err)
		}
	})

	t.Run("discard-retry-clears-stale-snapshot", func(t *testing.T) {
		name := id.New()
		workspace, err := h.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "close-retry-discard", Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		if err := meta.Put(sessmeta.Row{Session: name, InitialCwd: workspace.Path, Backend: string(sessionbackend.BackendNative), HostInstanceID: "previous-host"}); err != nil {
			t.Fatal(err)
		}
		meta.ReconcileHostGone("native", "previous-host", "close-test-boot")
		preflight := call("GET", "/sessions/"+name+"/worktree-status", nil)
		var status struct {
			Data struct {
				Path            string `json:"path"`
				Snapshot        string `json:"snapshot"`
				SessionIdentity string `json:"sessionIdentity"`
			}
		}
		if err := json.Unmarshal(preflight.Body.Bytes(), &status); err != nil || preflight.Code != http.StatusOK || status.Data.Snapshot == "" {
			t.Fatalf("preflight: HTTP %d %s", preflight.Code, preflight.Body.String())
		}
		if err := os.WriteFile(filepath.Join(workspace.Path, "late.txt"), []byte("late"), 0600); err != nil {
			t.Fatal(err)
		}
		accepted := call("POST", "/operations", map[string]any{"kind": "close", "resourceId": name, "requestKey": "discard-retry-" + name,
			"intent": life.Intent{Mode: "discard", Path: status.Data.Path, Snapshot: status.Data.Snapshot, SessionIdentity: status.Data.SessionIdentity}})
		if accepted.Code != http.StatusAccepted {
			t.Fatalf("accept: HTTP %d %s", accepted.Code, accepted.Body.String())
		}
		var response struct{ Data life.Operation }
		if err := json.Unmarshal(accepted.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if err := worker.RunOne(ctx, response.Data.ID); err != nil {
			t.Fatal(err)
		}
		paused, err := h.Lifecycle.Get(response.Data.ID)
		if err != nil || paused.State != "attention" || paused.ErrorCode != "LIFECYCLE_WORKSPACE_CHANGED" {
			t.Fatalf("expected workspace changed pause: %+v %v", paused, err)
		}
		retried := call("POST", "/operations/"+paused.ID+"/retry", map[string]any{"revision": paused.Revision, "requestKey": "retry-key-" + name})
		if retried.Code != http.StatusAccepted {
			t.Fatalf("retry: HTTP %d %s", retried.Code, retried.Body.String())
		}
		if err := worker.RunOne(ctx, paused.ID); err != nil {
			t.Fatal(err)
		}
		closed, err := h.Lifecycle.Get(paused.ID)
		if err != nil || closed.State != "succeeded" || !closed.Has("remove") {
			t.Fatalf("retry discard did not finish: %+v %v", closed, err)
		}
		if _, err := os.Lstat(workspace.Path); !os.IsNotExist(err) {
			t.Fatalf("worktree survived retry discard: %v", err)
		}
	})

	t.Run("discard-retry-prunes-manually-removed-dir", func(t *testing.T) {
		name := id.New()
		workspace, err := h.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "close-retry-prune", Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		if err := meta.Put(sessmeta.Row{Session: name, InitialCwd: workspace.Path, Backend: string(sessionbackend.BackendNative), HostInstanceID: "previous-host"}); err != nil {
			t.Fatal(err)
		}
		meta.ReconcileHostGone("native", "previous-host", "close-test-boot")
		preflight := call("GET", "/sessions/"+name+"/worktree-status", nil)
		var status struct {
			Data struct {
				Path            string `json:"path"`
				Snapshot        string `json:"snapshot"`
				SessionIdentity string `json:"sessionIdentity"`
			}
		}
		if err := json.Unmarshal(preflight.Body.Bytes(), &status); err != nil || preflight.Code != http.StatusOK || status.Data.Snapshot == "" {
			t.Fatalf("preflight: HTTP %d %s", preflight.Code, preflight.Body.String())
		}
		op, err := h.Lifecycle.Accept(lifecycleID(), name, "discard-prune-"+name, "close",
			life.Intent{Mode: "discard", Path: status.Data.Path, Snapshot: status.Data.Snapshot, SessionIdentity: status.Data.SessionIdentity})
		if err != nil {
			t.Fatal(err)
		}
		// Run inspect, then simulate a partial failure at remove followed by manual rm -rf.
		planAny, err := h.lifecycleInspectClose(ctx, op)
		if err != nil {
			t.Fatal(err)
		}
		closePlan := planAny.(lifecycleClosePlan)
		wrap := func(v any) json.RawMessage {
			b, _ := json.Marshal(map[string]any{"result": v})
			return b
		}
		op, err = h.Lifecycle.Mutate(op.ID, op.Revision, func(o *life.Operation) error {
			o.Receipts["inspect"] = wrap(closePlan)
			o.Receipts["stop"] = wrap(true)
			o.Receipts["seal"] = wrap(lifecycleSeal{Snapshot: status.Data.Snapshot, Head: closePlan.Workspace.Head, Branch: closePlan.Workspace.Branch})
			o.Receipts["remove-intent"] = json.RawMessage(`true`)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(workspace.Path); err != nil {
			t.Fatal(err)
		}
		if _, err := h.lifecycleRemove(ctx, op); err != nil {
			t.Fatalf("retry remove after manual delete failed: %v", err)
		}
		if complete, err := h.WT.RemovalComplete(ctx, repo, workspace.Path); err != nil || !complete {
			t.Fatalf("worktree still registered after prune retry: %v %v", complete, err)
		}
	})
}

type dormantTranscriptAgent struct {
	agent.Agent
	dir string
}

func (dormantTranscriptAgent) Kind() string                    { return "dormant-transcript-fixture" }
func (a dormantTranscriptAgent) ConversationDir(string) string { return a.dir }
