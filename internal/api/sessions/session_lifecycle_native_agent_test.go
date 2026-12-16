package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
)

func startFakeAgentRuntime(t *testing.T, root string, handler http.Handler) {
	t.Helper()
	paths, err := agentruntime.Resolve(root, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		_ = os.Remove(paths.Socket)
	})
}

func TestLifecycleNativeAgentCreateWorktreeAndStartupPrompt(t *testing.T) {
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	h := newSessionFixture(root)

	var mu sync.Mutex
	var posted map[string]any
	startFakeAgentRuntime(t, root, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Roami-Owner") != "local" {
			t.Errorf("unexpected owner header: %q", r.Header.Get("X-Roami-Owner"))
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/native-sessions" {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			mu.Lock()
			posted = body
			mu.Unlock()
			sessionID, _ := body["sessionId"].(string)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"session": "roami:" + sessionID,
					"taskId":  "task-native-1",
				},
			})
			return
		}
		http.NotFound(w, r)
	}))

	router := gin.New()
	router.POST("/api/session-lifecycle/operations", h.LifecycleAccept)
	router.GET("/api/sessions/:name/worktree-status", h.SessionWorktreeStatus)

	acceptBody, _ := json.Marshal(map[string]any{
		"kind":       "create",
		"requestKey": "native-create-req-1",
		"intent": map[string]any{
			"name":     "修复登录",
			"task":     "检查登录回调",
			"dir":      repo,
			"worktree": true,
			"launch": map[string]any{
				"agent":        "native",
				"task":         "检查登录回调",
				"preamble":     "Session {{SESSION}} in {{PATH}} branch {{BRANCH}} from {{BASE}}",
				"taskHeading":  "# 任务",
				"setupHeading": "# 开工准备",
				"fileBase":     "/api/file",
			},
		},
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/session-lifecycle/operations", bytes.NewReader(acceptBody)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("accept status=%d body=%s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		Data life.Operation `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	op := accepted.Data
	if !strings.HasPrefix(op.ResourceID, "roami:") {
		t.Fatalf("expected roami: resourceId, got %q", op.ResourceID)
	}
	ident := strings.TrimPrefix(op.ResourceID, "roami:")

	// Pending creation is visible to close preflight before the native session exists.
	statusRec := httptest.NewRecorder()
	router.ServeHTTP(statusRec, httptest.NewRequest(http.MethodGet, "/api/sessions/"+url.PathEscape(op.ResourceID)+"/worktree-status", nil))
	if statusRec.Code != http.StatusOK || !strings.Contains(statusRec.Body.String(), op.ID) {
		t.Fatalf("expected pendingCreation for %s, got %d %s", op.ResourceID, statusRec.Code, statusRec.Body.String())
	}

	worker := life.Worker{Store: h.Lifecycle, Steps: h.lifecycleSteps}
	if err := worker.RunOne(context.Background(), op.ID); err != nil {
		t.Fatal(err)
	}
	done, err := h.Lifecycle.Get(op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != "succeeded" {
		t.Fatalf("expected succeeded, got state=%s stage=%s code=%s detail=%s", done.State, done.Stage, done.ErrorCode, done.ErrorDetail)
	}
	expectedPath := filepath.Join(repo, ".worktrees", ident)
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("expected worktree at %s: %v", expectedPath, err)
	}

	mu.Lock()
	got := posted
	mu.Unlock()
	if got["sessionId"] != ident || got["requestKey"] != "lifecycle:"+op.ID || got["title"] != "修复登录" || got["task"] != "检查登录回调" || got["directory"] != expectedPath {
		t.Fatalf("unexpected native-sessions payload: %+v", got)
	}
	startup, _ := got["startupPrompt"].(string)
	for _, want := range []string{"# 任务", "{{TASK}}", "# 开工准备", "Session " + op.ResourceID, expectedPath, "branch " + ident} {
		if !strings.Contains(startup, want) {
			t.Fatalf("startupPrompt missing %q: %s", want, startup)
		}
	}
}

func TestLifecycleNativeAgentRetryAndCancelCompensation(t *testing.T) {
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	h := newSessionFixture(root)

	var mu sync.Mutex
	failPost := true
	createdSessions := map[string]string{}
	closedTasks := []string{}
	startFakeAgentRuntime(t, root, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/native-sessions":
			if failPost {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "MODEL_NOT_CONFIGURED", "message": "configure model"}})
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			ident, _ := body["sessionId"].(string)
			createdSessions[ident] = "task-created"
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"session": "roami:" + ident, "taskId": "task-created"}})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/native-sessions/"):
			ident := strings.TrimPrefix(r.URL.Path, "/v1/native-sessions/")
			taskID, ok := createdSessions[ident]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "NATIVE_SESSION_NOT_FOUND"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"nativeSessionId": ident, "taskId": taskID}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tasks/task-created":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"task": map[string]any{"revision": 2}, "attempts": []map[string]any{{"id": "run-1"}}}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/task-created/close-session":
			closedTasks = append(closedTasks, "task-created")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"state": "closing"}})
		default:
			http.NotFound(w, r)
		}
	}))

	worker := life.Worker{Store: h.Lifecycle, Steps: h.lifecycleSteps}
	ident := newNativeSessionID(time.Now())
	op, err := h.Lifecycle.Accept(lifecycleID(), "roami:"+ident, "native-retry-req", "create", life.Intent{
		Name: "Retry test", Task: "Run", Dir: repo, Worktree: true,
		Launch: &life.Launch{Agent: "native", Task: "Run"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.RunOne(context.Background(), op.ID); err != nil {
		t.Fatal(err)
	}
	failed, err := h.Lifecycle.Get(op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.State != "attention" || failed.Stage != "session" || failed.ErrorCode != "MODEL_NOT_CONFIGURED" {
		t.Fatalf("unexpected attention state: %+v", failed)
	}
	wtPath := filepath.Join(repo, ".worktrees", ident)
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("worktree should exist before cancel/retry: %v", err)
	}

	// Retry after model is configured succeeds without recreating worktree.
	mu.Lock()
	failPost = false
	mu.Unlock()
	if _, err := h.Lifecycle.Mutate(failed.ID, failed.Revision, func(o *life.Operation) error {
		o.State, o.ErrorCode, o.ErrorDetail = "queued", "", ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := worker.RunOne(context.Background(), op.ID); err != nil {
		t.Fatal(err)
	}
	retried, err := h.Lifecycle.Get(op.ID)
	if err != nil || retried.State != "succeeded" {
		t.Fatalf("expected succeeded after retry, got %+v err=%v", retried, err)
	}

	// Cancel after native session already created closes the task and cleans up the worktree.
	ident2 := newNativeSessionID(time.Now())
	op2, err := h.Lifecycle.Accept(lifecycleID(), "roami:"+ident2, "native-cancel-req", "create", life.Intent{
		Name: "Cancel test", Task: "Run", Dir: repo, Worktree: true,
		Launch: &life.Launch{Agent: "native", Task: "Run"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	failPost = true
	mu.Unlock()
	if err := worker.RunOne(context.Background(), op2.ID); err != nil {
		t.Fatal(err)
	}
	att, _ := h.Lifecycle.Get(op2.ID)
	mu.Lock()
	createdSessions[ident2] = "task-created"
	mu.Unlock()
	if _, err := h.Lifecycle.Mutate(att.ID, att.Revision, func(o *life.Operation) error {
		o.CancelRequested = true
		o.State = "queued"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := worker.RunOne(context.Background(), op2.ID); err != nil {
		t.Fatal(err)
	}
	cancelled, err := h.Lifecycle.Get(op2.ID)
	if err != nil || cancelled.State != "cancelled" {
		t.Fatalf("expected cancelled, got %+v err=%v", cancelled, err)
	}
	wtPath2 := filepath.Join(repo, ".worktrees", ident2)
	if _, err := os.Stat(wtPath2); !os.IsNotExist(err) {
		t.Fatalf("expected worktree %s to be removed on cancel, err=%v", wtPath2, err)
	}
	mu.Lock()
	gotClosed := append([]string(nil), closedTasks...)
	mu.Unlock()
	if len(gotClosed) != 1 || gotClosed[0] != "task-created" {
		t.Fatalf("expected task-created to be closed during cancel compensation, got %v", gotClosed)
	}
}
