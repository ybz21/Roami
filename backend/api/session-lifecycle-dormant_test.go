package api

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
	"github.com/ybz21/Roami/backend/ttmux"
	"github.com/ybz21/Roami/backend/worktree"
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/id"
	"github.com/ybz21/Roami/internal/revive"
	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessionhost"
	life "github.com/ybz21/Roami/internal/sessionlifecycle"
	"github.com/ybz21/Roami/internal/sessionstore"
	"github.com/ybz21/Roami/internal/tmuxruntime"
)

func TestDormantSessionClose(t *testing.T) {
	if isolatedSessionLifecycleFixture(t) {
		return
	}
	ctx := context.Background()
	rt := runtime.New()
	h := New(ttmux.New("roami"), "", rt.DataDir, "")
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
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

}

type dormantTranscriptAgent struct {
	agent.Agent
	dir string
}

func (dormantTranscriptAgent) Kind() string                    { return "dormant-transcript-fixture" }
func (a dormantTranscriptAgent) ConversationDir(string) string { return a.dir }

func isolatedSessionLifecycleFixture(t *testing.T) bool {
	t.Helper()
	if os.Getenv("ROAMI_LIFECYCLE_TEST_CHILD") == "1" {
		return false
	}
	directory := t.TempDir()
	const launcher = "../../scripts/dev/isolated-roami.sh"
	t.Cleanup(func() {
		if out, err := exec.Command(launcher, directory, "--stop").CombinedOutput(); err != nil {
			t.Errorf("isolated cleanup: %v %s", err, out)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, launcher, directory, "env", "ROAMI_LIFECYCLE_TEST_CHILD=1", os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("isolated fixture: %v\n%s", err, out)
	} else {
		t.Log(string(out))
	}
	return true
}
