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
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessionhost"
	life "github.com/ybz21/Roami/internal/sessionlifecycle"
	"github.com/ybz21/Roami/internal/sessionreview"
	"github.com/ybz21/Roami/internal/tmuxruntime"
)

func TestCancelledWorkspacePreparationCanBeDeleted(t *testing.T) {
	if isolatedSessionLifecycleFixture(t) {
		return
	}
	rt := runtime.New()
	a := New(ttmux.New("roami"), "", rt.DataDir, "")
	router := gin.New()
	router.POST("/operations/:operation/:action", a.LifecycleAction)
	for _, tc := range []struct {
		name     string
		retained bool
	}{
		{"absent", false},
		{"partial", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "partial-worktree")
			file := filepath.Join(path, "user-file")
			if tc.retained {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte("preserve this"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			o, err := a.Lifecycle.Accept(tc.name, tc.name, "create-"+tc.name, "create", life.Intent{Dir: dir, Worktree: true})
			if err != nil {
				t.Fatal(err)
			}
			planned, _ := json.Marshal(lifecycleWorkspaceIntent{Path: path})
			o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error {
				o.State, o.Stage, o.ErrorCode = "attention", "workspace", "LIFECYCLE_RESULT_UNKNOWN"
				o.CancelRequested = true
				o.Receipts["workspace-intent"] = planned
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			body, _ := json.Marshal(map[string]any{"revision": o.Revision, "requestKey": "delete-" + tc.name})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/operations/"+o.ID+"/cancel", bytes.NewReader(body)))
			if response.Code != http.StatusAccepted {
				t.Fatalf("delete: %s", response.Body.String())
			}
			worker := life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
			if err := worker.RunOne(context.Background(), o.ID); err != nil {
				t.Fatal(err)
			}
			o, err = a.Lifecycle.Get(o.ID)
			if err != nil || o.State != "cancelled" || o.Has("session-intent") || o.Has("launch-intent") {
				t.Fatalf("cancellation did not finish safely: %s/%s %v", o.State, o.ErrorCode, err)
			}
			receipt, err := life.Result[any](o, "compensate")
			result, _ := receipt.(map[string]any)
			if err != nil || (result["retained"] == true) != tc.retained {
				t.Fatalf("unexpected compensation receipt: %v %v", receipt, err)
			}
			if tc.retained {
				if contents, err := os.ReadFile(file); err != nil || string(contents) != "preserve this" {
					t.Fatalf("partial checkout was changed: %s %v", contents, err)
				}
			} else if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("cancellation replayed workspace creation: %v", err)
			}
		})
	}
}

func TestPeerReviewCreatesNativePair(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("peer review process verification requires procfs")
	}
	if isolatedSessionLifecycleFixture(t) {
		return
	}
	rt := runtime.New()
	a := New(ttmux.New("roami"), "", rt.DataDir, "")
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
	a.NativeBackend = host
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "main"}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "initial"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = repo, gitcontext.ForDirectory(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	intent := life.Intent{
		Dir:    repo,
		Launch: &life.Launch{Agent: "codex", Command: "/bin/true", Task: "Review fixture"},
		Review: &life.Review{Agent: "codex", Command: "bash -c 'printf \"%s\\n\" ROAMI_REVIEW_READY; exec -a codex /bin/sleep 50'", Trigger: "submit"},
	}
	router := gin.New()
	router.POST("/operations", a.LifecycleAccept)
	body, _ := json.Marshal(map[string]any{"kind": "create", "requestKey": "create-review", "intent": intent})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/operations", bytes.NewReader(body)))
	var accepted struct{ Data life.Operation }
	if err := json.Unmarshal(response.Body.Bytes(), &accepted); response.Code != http.StatusAccepted || err != nil {
		t.Fatalf("create: %s %v", response.Body.String(), err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	worker := life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
	if err := worker.RunOne(ctx, accepted.Data.ID); err != nil {
		t.Fatal(err)
	}
	o, err := a.Lifecycle.Get(accepted.Data.ID)
	if err != nil || o.State != "succeeded" || !o.Has("launch-intent") {
		t.Fatalf("review creation: %s at %s: %s %v", o.State, o.Stage, o.ErrorDetail, err)
	}
	pair, err := sessionreview.Open(rt).Load(o.ResourceID)
	if err != nil || pair.Author.Session != o.ResourceID || pair.Reviewer.Session == "" {
		t.Fatalf("review pair was not bound: %+v %v", pair, err)
	}
	for _, endpoint := range []sessionreview.Endpoint{pair.Author, pair.Reviewer} {
		if identity, err := a.resolveSessionIdentity(ctx, endpoint.Session); err != nil || !isNativeIdentity(identity) || identity != endpoint.Identity {
			t.Fatalf("mismatched native review endpoint: %+v %q %v", endpoint, identity, err)
		}
		if rt.HasSession(endpoint.Session) {
			t.Fatalf("created tmux session %s", endpoint.Session)
		}
	}
	if rows, err := host.List(ctx); err != nil || len(rows) != 2 || host.Kind() != sessionbackend.BackendNative {
		t.Fatalf("unexpected native sessions: %v %v", rows, err)
	}
}
