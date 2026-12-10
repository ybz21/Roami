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

	"github.com/gin-gonic/gin"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/api/internal/apitest"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	life "github.com/ybz21/Roami/internal/session/lifecycle"

	sessionreview "github.com/ybz21/Roami/internal/session/review"

	metadb "github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/worktree"
)

func lifecycleAPI(t *testing.T) (*Handler, *gin.Engine) {
	t.Helper()
	directory := t.TempDir()
	db, err := metadb.Open(directory, metadb.Options{HomeDir: directory, DataDir: directory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metadb.Discard(db.Path()) })
	a := &Handler{State: &State{}, Lifecycle: life.New(db, db.Path())}
	router := gin.New()
	router.POST("/operations", a.LifecycleAccept)
	router.POST("/operations/:operation/:action", a.LifecycleAction)
	return a, router
}

func TestLifecycleAcceptanceSurvivesClientDisconnect(t *testing.T) {
	a, router := lifecycleAPI(t)
	payload := map[string]any{"kind": "create", "requestKey": "disconnect-request", "intent": life.Intent{Name: "saved task", Dir: t.TempDir(), Task: "Keep this original request"}}
	data, _ := json.Marshal(payload)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(http.MethodPost, "/operations", bytes.NewReader(data)).WithContext(ctx)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatal(response.Body.String())
	}
	stored, err := a.Lifecycle.ByKey("disconnect-request")
	if err != nil || stored.State != "queued" || stored.Intent.Task != "Keep this original request" {
		t.Fatalf("lost durable intent: %+v %v", stored, err)
	}
}

func TestLifecycleRetryUsesSessionIDForLegacyImplicitBranch(t *testing.T) {
	a, router := lifecycleAPI(t)
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	a.WT = worktree.New(root, nil)
	ctx := context.Background()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = apitest.ScrubGitEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	const existing = "docs/unified-sdk-design"
	git("branch", existing)
	head := git("rev-parse", existing)
	session := "2026-1125-1102-k6gw"
	path := filepath.Join(repo, ".worktrees", session)
	o, err := a.Lifecycle.Accept("legacy-operation", session, "legacy-create-request", "create", life.Intent{Name: "整理下docs目录", Dir: repo, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	_, legacyError := a.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "docs", Dirname: session, OperationID: o.ID, ExpectedPath: path})
	if legacyError == nil || !strings.Contains(legacyError.Error(), "refs/heads/"+existing) {
		t.Fatalf("fixture did not reproduce the name collision: %v", legacyError)
	}
	encoded, _ := json.Marshal(map[string]string{"path": path})
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(op *life.Operation) error {
		op.State, op.Stage, op.Epoch = "attention", "workspace", 3
		op.Receipts["workspace-intent"] = encoded
		op.ErrorCode, op.ErrorDetail = "LIFECYCLE_STEP_FAILED", legacyError.Error()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	code, response := apitest.PostJSON(t, router, "/operations/"+o.ID+"/retry", map[string]any{"requestKey": "retry-legacy-create", "revision": o.Revision})
	if code != http.StatusAccepted {
		t.Fatalf("retry status=%d: %v", code, response)
	}
	worker := life.Worker{Store: a.Lifecycle, Steps: func(life.Operation) []life.Step {
		return []life.Step{{Name: "workspace", Run: a.lifecyclePrepareWorkspace}}
	}}
	if err = worker.RunOne(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	ready, err := a.Lifecycle.Get(o.ID)
	if err != nil || ready.State != "succeeded" || ready.ResourceID != session || ready.Epoch != 4 {
		t.Fatalf("retry did not finish the original operation: state=%s detail=%s err=%v", ready.State, ready.ErrorDetail, err)
	}
	workspace, err := life.Result[lifecycleWorkspace](ready, "workspace")
	if err != nil || workspace.Path != path || workspace.Branch != session || git("rev-parse", existing) != head {
		t.Fatalf("retry workspace=%+v err=%v", workspace, err)
	}
	t.Logf("Retry reused %s, created branch %s, and preserved %s", session, workspace.Branch, existing)
}

func TestLifecycleRetryActionIsIdempotentAndKeepsMergeReceipt(t *testing.T) {
	a, router := lifecycleAPI(t)
	o, err := a.Lifecycle.Accept("close-operation", "2026-1108-0000-00aa", "original-request", "close", life.Intent{Mode: "merge", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error {
		o.State = "attention"
		o.Stage = "remove"
		o.Receipts["merge"] = json.RawMessage(`{"result":{"head":"confirmed"},"durationMs":1}`)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"revision": o.Revision, "requestKey": "retry-request-key"}
	code, _ := apitest.PostJSON(t, router, "/operations/"+o.ID+"/retry", body)
	if code != http.StatusAccepted {
		t.Fatalf("retry status=%d", code)
	}
	first, _ := a.Lifecycle.Get(o.ID)
	code, _ = apitest.PostJSON(t, router, "/operations/"+o.ID+"/retry", body)
	if code != http.StatusAccepted {
		t.Fatalf("lost ack replay status=%d", code)
	}
	again, _ := a.Lifecycle.Get(o.ID)
	if first.Revision != again.Revision || !again.Has("merge") || again.OriginalIntent.Mode != "merge" || again.State != "queued" {
		t.Fatalf("retry replayed or lost completed work: %+v", again)
	}
	code, _ = apitest.PostJSON(t, router, "/operations/"+o.ID+"/retain", body)
	if code != http.StatusConflict {
		t.Fatal("request key was reused for another action")
	}
}

func TestLifecycleRetentionCannotPretendRemovedWorkspaceStillExists(t *testing.T) {
	a, router := lifecycleAPI(t)
	o, err := a.Lifecycle.Accept("removed-operation", "2026-1108-0000-00bb", "removed-request", "close", life.Intent{Mode: "discard", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error {
		o.State = "attention"
		o.Stage = "branch"
		o.Receipts["remove"] = json.RawMessage(`{"result":true,"durationMs":1}`)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	code, _ := apitest.PostJSON(t, router, "/operations/"+o.ID+"/retain", map[string]any{"revision": o.Revision, "requestKey": "retain-directory"})
	if code != http.StatusConflict {
		t.Fatal("removed workspace was reported retained")
	}
	code, _ = apitest.PostJSON(t, router, "/operations/"+o.ID+"/retain-branch", map[string]any{"revision": o.Revision, "requestKey": "retain-local-branch"})
	if code != http.StatusAccepted {
		t.Fatal("branch could not be retained independently")
	}
	kept, _ := a.Lifecycle.Get(o.ID)
	if kept.Intent.Mode != "discard" || !kept.Intent.KeepBranch || !kept.Has("remove") {
		t.Fatal("branch retention changed directory outcome")
	}
}

func TestCloseWorktreeInspectionRejectsProtectedDirectories(t *testing.T) {
	directory := t.TempDir()
	repo := apitest.InitGitRepo(t, directory)
	service := worktree.New("", nil)
	for _, path := range []string{repo, filepath.Join(repo, "subdirectory"), filepath.Join(directory, "missing"), directory} {
		if path == filepath.Join(repo, "subdirectory") {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := service.LifecycleDetails(context.Background(), path); err == nil {
			t.Fatalf("protected directory accepted: %s", path)
		}
	}
}

func TestLifecycleCancelReconcilesAbsentWorkspaceIntent(t *testing.T) {
	a, router := lifecycleAPI(t)
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	a.WT = worktree.New(root, nil)
	session := "2026-1130-1630-a8kc"
	path := filepath.Join(repo, ".worktrees", session)
	o, err := a.Lifecycle.Accept("cancel-absent-wt", session, "cancel-absent-wt-req", "create", life.Intent{Name: "failed wt", Dir: repo, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(map[string]string{"path": path})
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(op *life.Operation) error {
		op.State, op.Stage, op.Epoch = "attention", "workspace", 1
		op.Receipts["workspace-intent"] = encoded
		op.ErrorCode, op.ErrorDetail = "LIFECYCLE_STEP_FAILED", "git worktree add failed"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	code, _ := apitest.PostJSON(t, router, "/operations/"+o.ID+"/cancel", map[string]any{"requestKey": "cancel-absent-wt-action", "revision": o.Revision})
	if code != http.StatusAccepted {
		t.Fatalf("cancel status=%d", code)
	}
	worker := life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
	if err = worker.RunOne(context.Background(), o.ID); err != nil {
		t.Fatal(err)
	}
	done, err := a.Lifecycle.Get(o.ID)
	if err != nil || done.State != "cancelled" || done.ErrorCode != "" {
		t.Fatalf("expected clean cancellation for absent worktree, got state=%s errCode=%s err=%v", done.State, done.ErrorCode, err)
	}
}

func TestLifecycleDismissAttentionOperation(t *testing.T) {
	a, router := lifecycleAPI(t)
	createOp, err := a.Lifecycle.Accept("stuck-create", "2026-1130-1630-dead", "stuck-create-req", "create", life.Intent{Name: "stuck", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// Queued operations cannot be dismissed directly.
	code, _ := apitest.PostJSON(t, router, "/operations/"+createOp.ID+"/dismiss", map[string]any{"requestKey": "dismiss-queued-req", "revision": createOp.Revision})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 for queued dismiss, got %d", code)
	}
	createOp, err = a.Lifecycle.Mutate(createOp.ID, createOp.Revision, func(op *life.Operation) error {
		op.State, op.Stage, op.CancelRequested = "attention", "workspace", true
		op.ErrorCode, op.ErrorDetail = "LIFECYCLE_RESULT_UNKNOWN", "LIFECYCLE_RESULT_UNKNOWN"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := a.Lifecycle.PendingCreation(createOp.ResourceID)
	if err != nil || !pending.Dismissable {
		t.Fatalf("expected dismissable pendingCreation, got %+v err=%v", pending, err)
	}
	code, _ = apitest.PostJSON(t, router, "/operations/"+createOp.ID+"/dismiss", map[string]any{"requestKey": "dismiss-attention-req", "revision": createOp.Revision})
	if code != http.StatusAccepted {
		t.Fatalf("dismiss status=%d", code)
	}
	dismissed, err := a.Lifecycle.Get(createOp.ID)
	if err != nil || dismissed.State != "cancelled" || dismissed.ErrorCode != "" {
		t.Fatalf("expected cancelled after dismiss, got %+v err=%v", dismissed, err)
	}
	if _, err := a.Lifecycle.PendingCreation(createOp.ResourceID); err == nil {
		t.Fatal("dismissed operation should no longer appear as pendingCreation")
	}

	closeOp, err := a.Lifecycle.Accept("stuck-close", "2026-0921-1418-0002", "stuck-close-req", "close", life.Intent{Mode: "keep", SessionIdentity: "old:1"})
	if err != nil {
		t.Fatal(err)
	}
	closeOp, err = a.Lifecycle.Mutate(closeOp.ID, closeOp.Revision, func(op *life.Operation) error {
		op.State, op.Stage = "attention", "inspect"
		op.ErrorCode = "LIFECYCLE_IDENTITY_CHANGED"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	code, _ = apitest.PostJSON(t, router, "/operations/"+closeOp.ID+"/dismiss", map[string]any{"requestKey": "dismiss-close-req", "revision": closeOp.Revision})
	if code != http.StatusAccepted {
		t.Fatalf("dismiss close status=%d", code)
	}
	closedOp, _ := a.Lifecycle.Get(closeOp.ID)
	if closedOp.State != "cancelled" || closedOp.ErrorCode != "" {
		t.Fatalf("expected cancelled close op, got %+v", closedOp)
	}
}

type fakeNativeReviewBackend struct {
	sessionbackend.SessionBackend
	hostID         string
	sessions       map[string]sessionbackend.SessionState
	closed         []string
	submitted      sessionbackend.Target
	completeLaunch func() error
}

func (f *fakeNativeReviewBackend) Kind() sessionbackend.BackendKind {
	return sessionbackend.BackendNative
}

func (f *fakeNativeReviewBackend) Create(_ context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	if f.sessions == nil {
		f.sessions = map[string]sessionbackend.SessionState{}
	}
	paneID := "p-" + spec.SessionID
	f.sessions[spec.SessionID] = sessionbackend.SessionState{
		SessionID:      spec.SessionID,
		Label:          spec.Label,
		Backend:        sessionbackend.BackendNative,
		HostInstanceID: f.hostID,
		Status:         sessionbackend.StatusAlive,
		ActiveWindowID: "w-1",
		ActivePaneID:   paneID,
		PID:            os.Getpid(),
		Cwd:            spec.Dir,
	}
	return sessionbackend.SessionRef{
		SessionID:      spec.SessionID,
		Label:          spec.Label,
		Backend:        sessionbackend.BackendNative,
		HostInstanceID: f.hostID,
		WindowID:       "w-1",
		PaneID:         paneID,
		PID:            os.Getpid(),
	}, nil
}

func (f *fakeNativeReviewBackend) Observe(_ context.Context, sessionID string) (sessionbackend.SessionState, error) {
	st, ok := f.sessions[sessionID]
	if !ok {
		return sessionbackend.SessionState{}, sessionbackend.ErrSessionNotFound
	}
	return st, nil
}

func (f *fakeNativeReviewBackend) Submit(_ context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	f.submitted = target
	if f.completeLaunch != nil {
		if err := f.completeLaunch(); err != nil {
			return sessionbackend.SubmitReceipt{}, err
		}
	}
	return sessionbackend.SubmitReceipt{RequestID: req.RequestID, Accepted: true}, nil
}

func (f *fakeNativeReviewBackend) Close(_ context.Context, sessionID string) error {
	delete(f.sessions, sessionID)
	f.closed = append(f.closed, sessionID)
	return nil
}

func TestLifecycleNativeReviewEndpointAndCancelCleanup(t *testing.T) {
	a, _ := lifecycleAPI(t)
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	a.WT = worktree.New(root, nil)
	fake := &fakeNativeReviewBackend{hostID: "host-test"}
	a.NativeBackend = fake
	ctx := context.Background()

	authorID := "2026-1130-1832-acav"
	reviewerID := "2026-1130-1832-rev1"
	o, err := a.Lifecycle.Accept("native-review-op", authorID, "native-review-req", "create", life.Intent{
		Name:     "native review",
		Dir:      repo,
		Worktree: true,
		Launch:   &life.Launch{Agent: "codex", Command: "/bin/true", Task: "implement feature"},
		Review:   &life.Review{Agent: "claude", Command: "claude", Trigger: "submit"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Step 1: workspace + native author session
	wsAny, err := a.lifecyclePrepareWorkspace(ctx, o)
	if err != nil {
		t.Fatalf("workspace failed: %v", err)
	}
	ws := wsAny.(lifecycleWorkspace)
	wsRaw, _ := json.Marshal(struct {
		Result lifecycleWorkspace `json:"result"`
	}{ws})
	o, err = a.Lifecycle.Get(o.ID)
	if err != nil {
		t.Fatal(err)
	}
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(op *life.Operation) error { op.Receipts["workspace"] = wsRaw; return nil })
	if err != nil {
		t.Fatal(err)
	}
	rt := lifecycleRuntime(ctx)
	sess, err := a.lifecyclePrepareNativeSession(ctx, o, rt, ws)
	if err != nil {
		t.Fatalf("native session failed: %v", err)
	}
	if !conversations.IsNativeIdentity(sess.Identity) {
		t.Fatalf("expected native identity, got %q", sess.Identity)
	}
	sessRaw, _ := json.Marshal(struct {
		Result lifecycleSession `json:"result"`
	}{sess})
	o, err = a.Lifecycle.Get(o.ID)
	if err != nil {
		t.Fatal(err)
	}
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(op *life.Operation) error { op.Receipts["session"] = sessRaw; return nil })
	if err != nil {
		t.Fatal(err)
	}

	if sess.Pane == nil || sess.Pane.PaneID == "" {
		t.Fatalf("creation did not record author pane: %+v", sess)
	}
	authorState := fake.sessions[authorID]
	authorState.ActivePaneID = "p-other"
	authorState.Windows = []sessionbackend.Window{{Layout: &sessionbackend.LayoutNode{
		Kind:   sessionbackend.NodeSplit,
		First:  &sessionbackend.LayoutNode{Kind: sessionbackend.NodePane, PaneID: sess.Pane.PaneID},
		Second: &sessionbackend.LayoutNode{Kind: sessionbackend.NodePane, PaneID: "p-other"},
	}}}
	authorState.PaneProcesses = []sessionbackend.PaneProcess{*sess.Pane, {PaneID: "p-other", PID: os.Getpid()}}
	fake.sessions[authorID] = authorState
	if _, err := a.reviewEndpoint(ctx, o.ResourceID, sess.Identity, "codex", nil); err == nil {
		t.Fatal("older unbound receipt guessed the author pane from focus")
	}
	authorEp, err := a.reviewEndpoint(ctx, o.ResourceID, sess.Identity, "codex", sess.Pane)
	if err != nil || authorEp.Session != authorID || authorEp.Identity != sess.Identity || authorEp.Pane != sess.Pane.PaneID {
		t.Fatalf("native reviewEndpoint failed: %+v err=%v", authorEp, err)
	}

	// Prepare native reviewer child.
	plan := reviewPlan{Session: reviewerID, Base: "HEAD"}
	o, err = a.lifecycleCheckpoint(o, "review-intent", plan)
	if err != nil {
		t.Fatal(err)
	}
	reviewerEp, o, err := a.prepareReviewChild(ctx, rt, o, plan, ws.Path, "claude")
	if err != nil {
		t.Fatalf("prepareReviewChild failed: %v", err)
	}
	if !conversations.IsNativeIdentity(reviewerEp.Identity) || reviewerEp.Session != reviewerID || reviewerEp.Pane == "" {
		t.Fatalf("unexpected native reviewer endpoint: %+v", reviewerEp)
	}
	if pairErr := sessionreview.Open(rt).Bind(ctx, sessionreview.Pair{Author: authorEp, Reviewer: reviewerEp, Directory: ws.Path, Base: plan.Base, Trigger: "submit"}); pairErr != nil {
		t.Fatalf("bind pair failed: %v", pairErr)
	}

	reviewRaw, _ := json.Marshal(struct {
		Result sessionreview.Endpoint `json:"result"`
	}{reviewerEp})
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(op *life.Operation) error { op.Receipts["review"] = reviewRaw; return nil })
	if err != nil {
		t.Fatal(err)
	}
	fake.completeLaunch = func() error {
		current, err := a.Lifecycle.Get(o.ID)
		if err != nil {
			return err
		}
		if attempt, ok := agentstartup.DecodeCLIAttempt(current.Receipts["launch-intent"]); ok {
			return os.WriteFile(attempt.OutcomePath(a.Lifecycle.LockDir), []byte(`{"state":"alive"}`), 0600)
		}
		return nil
	}
	if _, err := a.lifecycleLaunch(ctx, o); err != nil {
		t.Fatalf("launch review author: %v", err)
	}
	if fake.submitted.SessionID != authorID || fake.submitted.PaneID != sess.Pane.PaneID {
		t.Fatalf("launch followed active pane: %+v", fake.submitted)
	}
	o, err = a.Lifecycle.Get(o.ID)
	if err != nil {
		t.Fatal(err)
	}
	reviewerState := fake.sessions[reviewerID]
	reviewerState.ActivePaneID = "p-survivor"
	reviewerState.Windows = []sessionbackend.Window{{Layout: &sessionbackend.LayoutNode{
		Kind:   sessionbackend.NodeSplit,
		First:  &sessionbackend.LayoutNode{Kind: sessionbackend.NodePane, PaneID: reviewerEp.Pane},
		Second: &sessionbackend.LayoutNode{Kind: sessionbackend.NodePane, PaneID: "p-survivor"},
	}}}
	reviewerState.PaneProcesses = []sessionbackend.PaneProcess{{PaneID: "p-survivor", PID: os.Getpid()}}
	fake.sessions[reviewerID] = reviewerState
	if _, _, err := a.prepareReviewChild(ctx, rt, o, plan, ws.Path, "claude"); err == nil ||
		!strings.Contains(err.Error(), "LIFECYCLE_IDENTITY_CHANGED") {
		t.Fatalf("resumed review accepted dead bound pane: %v", err)
	}

	// Cancel and compensate must stop native reviewer, stop native author, AND clean up owned worktree.
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(op *life.Operation) error { op.CancelRequested = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.lifecycleCompensate(ctx, o); err != nil {
		t.Fatalf("compensate failed: %v", err)
	}
	if _, ok := fake.sessions[reviewerID]; ok {
		t.Fatal("native reviewer session was not closed")
	}
	if _, ok := fake.sessions[authorID]; ok {
		t.Fatal("native author session was not closed")
	}
	if _, statErr := os.Lstat(ws.Path); !os.IsNotExist(statErr) {
		t.Fatalf("owned worktree was leaked after native cancel: %s (err=%v)", ws.Path, statErr)
	}
}
