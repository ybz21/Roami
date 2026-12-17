package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/id"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	backendagentapi "github.com/ybz21/Roami/internal/session/backend/agentapi"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
	sessionreview "github.com/ybz21/Roami/internal/session/review"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

func attachAgentAPIBackend(h *Handler, root string) {
	h.NativeBackend = sessionbackend.NewRouter("", map[string]sessionbackend.SessionBackend{
		string(sessionbackend.BackendAgentAPI): backendagentapi.New(root, root),
	})
}

func testMetaStore(root string) *sessmeta.Store {
	m := sessmeta.New(root)
	m.DataDir = root
	return m
}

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

func TestLifecycleNativeAgentCreateWorktreeAndPureRuntimePayload(t *testing.T) {
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	h := newSessionFixture(root)
	attachAgentAPIBackend(h, root)
	projectID, ok := h.Projects.Add(repo, "Demo Repo")
	if !ok || projectID == "" {
		t.Fatal("failed to add project")
	}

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
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"session":         "roami:agent-uuid-1",
					"nativeSessionId": "agent-uuid-1",
					"taskId":          "task-native-1",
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
			"name":      "修复登录",
			"task":      "检查登录回调",
			"dir":       repo,
			"projectId": projectID,
			"worktree":  true,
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
	if !id.Valid(op.ResourceID) {
		t.Fatalf("expected standard Roami session ID, got %q", op.ResourceID)
	}

	// Pending creation is visible to close preflight before the native session exists.
	statusRec := httptest.NewRecorder()
	router.ServeHTTP(statusRec, httptest.NewRequest(http.MethodGet, "/api/sessions/"+op.ResourceID+"/worktree-status", nil))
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
	expectedPath := filepath.Join(repo, ".worktrees", op.ResourceID)
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("expected worktree at %s: %v", expectedPath, err)
	}

	mu.Lock()
	got := posted
	mu.Unlock()
	if got["requestKey"] != "lifecycle:"+op.ID || got["title"] != "修复登录" || got["task"] != "检查登录回调" || got["directory"] != expectedPath {
		t.Fatalf("unexpected native-sessions payload: %+v", got)
	}
	// Agent runtime must never receive host metadata fields.
	for _, forbidden := range []string{"sessionId", "projectId", "branch", "parentSessionId"} {
		if _, exists := got[forbidden]; exists {
			t.Fatalf("host metadata field %q must not be sent into agent-runtime: %+v", forbidden, got)
		}
	}
	envMap, _ := got["env"].(map[string]any)
	if envMap["ROAMI_SESSION"] != op.ResourceID {
		t.Fatalf("expected external ROAMI_SESSION env=%s, got %+v", op.ResourceID, envMap)
	}
	startup, _ := got["startupPrompt"].(string)
	for _, want := range []string{"# 任务", "{{TASK}}", "# 开工准备", "Session " + op.ResourceID, expectedPath, "branch " + op.ResourceID} {
		if !strings.Contains(startup, want) {
			t.Fatalf("startupPrompt missing %q: %s", want, startup)
		}
	}

	// Host sessmeta owns project, home, label, agent kind, and agent UUID externally.
	row, found := testMetaStore(root).Get(op.ResourceID)
	if !found || row.ProjectID != projectID || row.Home != expectedPath || row.AgentKind != "native" || row.AgentUUID != "agent-uuid-1" || row.Backend != string(sessionbackend.BackendAgentAPI) {
		t.Fatalf("unexpected host sessmeta row: found=%v %+v", found, row)
	}
}

func TestLifecycleNativeAgentRetryAndCancelCompensation(t *testing.T) {
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	h := newSessionFixture(root)
	attachAgentAPIBackend(h, root)

	var mu sync.Mutex
	failPost := true
	createdSessions := map[string]string{}
	closedTasks := []string{}
	var seq atomic.Int64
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
			uuid := fmt.Sprintf("agent-uuid-%d", seq.Add(1))
			createdSessions[uuid] = "task-created"
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"session": "roami:" + uuid, "nativeSessionId": uuid, "taskId": "task-created"}})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/native-sessions/"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/native-sessions/")
			taskID, ok := createdSessions[uuid]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "NATIVE_SESSION_NOT_FOUND"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"nativeSessionId": uuid, "taskId": taskID, "lifecycle": "open"}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tasks/task-created":
			var closure map[string]any
			if len(closedTasks) > 0 {
				closure = map[string]any{"state": "closed"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"task": map[string]any{"revision": 2}, "attempts": []map[string]any{{"id": "run-1"}}, "sessionClosure": closure}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/task-created/close-session":
			closedTasks = append(closedTasks, "task-created")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"state": "closed"}})
		default:
			http.NotFound(w, r)
		}
	}))

	worker := life.Worker{Store: h.Lifecycle, Steps: h.lifecycleSteps}
	sessionID1 := id.NewAt(time.Now())
	op, err := h.Lifecycle.Accept(lifecycleID(), sessionID1, "native-retry-req", "create", life.Intent{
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
	if failed.State != "attention" || failed.Stage != "launch" || failed.ErrorCode != "MODEL_NOT_CONFIGURED" {
		t.Fatalf("unexpected attention state: %+v", failed)
	}
	wtPath := filepath.Join(repo, ".worktrees", sessionID1)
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

	// Cancel after native session already recorded closes the task and cleans up the worktree.
	sessionID2 := id.NewAt(time.Now().Add(time.Second))
	op2, err := h.Lifecycle.Accept(lifecycleID(), sessionID2, "native-cancel-req", "create", life.Intent{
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
	createdSessions["agent-uuid-cancel"] = "task-created"
	mu.Unlock()
	_ = h.recordAPISessionLedger(context.Background(), lifecycleRuntime(context.Background()), sessionID2, "Cancel test", "", "lifecycle", filepath.Join(repo, ".worktrees", sessionID2), "", "native", "agent-uuid-cancel")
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
	wtPath2 := filepath.Join(repo, ".worktrees", sessionID2)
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

func TestLifecycleNativeAgentWorktreeCloseAndProtection(t *testing.T) {
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	h := newSessionFixture(root)
	attachAgentAPIBackend(h, root)
	projectID, ok := h.Projects.Add(repo, "Demo Repo")
	if !ok || projectID == "" {
		t.Fatal("failed to register project")
	}

	type fakeSession struct {
		uuid   string
		taskID string
		dir    string
		closed bool
	}
	var mu sync.Mutex
	sessions := map[string]*fakeSession{}
	var seq atomic.Int64
	startFakeAgentRuntime(t, root, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/native-sessions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			uuid := fmt.Sprintf("agent-uuid-%d", seq.Add(1))
			dir, _ := body["directory"].(string)
			sessions[uuid] = &fakeSession{uuid: uuid, taskID: "task-" + uuid, dir: dir}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"session": "roami:" + uuid, "nativeSessionId": uuid, "taskId": "task-" + uuid}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/native-sessions":
			list := []map[string]any{}
			for _, s := range sessions {
				if s.closed {
					continue
				}
				list = append(list, map[string]any{
					"nativeSessionId": s.uuid,
					"taskId":          s.taskID,
					"title":           "Roami task",
					"directory":       s.dir,
					"lifecycle":       "open",
					"taskState":       "waiting_user",
					"revision":        1,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": list})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/native-sessions/"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/native-sessions/")
			s, exists := sessions[uuid]
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "NATIVE_SESSION_NOT_FOUND"}})
				return
			}
			lc := "open"
			if s.closed {
				lc = "closed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"nativeSessionId": s.uuid,
				"taskId":          s.taskID,
				"directory":       s.dir,
				"lifecycle":       lc,
				"taskState":       "waiting_user",
				"revision":        1,
			}})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/tasks/task-"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/tasks/task-")
			s := sessions[uuid]
			var closure map[string]any
			if s != nil && s.closed {
				closure = map[string]any{"state": "closed"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"task": map[string]any{"revision": 1}, "attempts": []map[string]any{}, "sessionClosure": closure}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/close-session"):
			trimmed := strings.TrimPrefix(r.URL.Path, "/v1/tasks/task-")
			uuid := strings.TrimSuffix(trimmed, "/close-session")
			if s, exists := sessions[uuid]; exists {
				s.closed = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"state": "closed"}})
		default:
			http.NotFound(w, r)
		}
	}))

	router := gin.New()
	router.POST("/api/session-lifecycle/operations", h.LifecycleAccept)
	router.GET("/api/sessions/:name/worktree-status", h.SessionWorktreeStatus)
	router.GET("/api/sessions/:name/cwd", h.SessionCwd)
	router.PATCH("/api/sessions/:name", h.RenameSession)
	router.POST("/api/git/worktree/remove", h.WorktreeRemove)

	code, accepted := apitest.PostJSON(t, router, "/api/session-lifecycle/operations", map[string]any{
		"kind":       "create",
		"requestKey": "native-close-create-1",
		"intent": map[string]any{
			"name":      "Close test",
			"task":      "Write file",
			"dir":       repo,
			"projectId": projectID,
			"worktree":  true,
			"launch":    map[string]any{"agent": "native", "task": "Write file"},
		},
	})
	if code != http.StatusAccepted {
		t.Fatalf("create accept=%d %v", code, accepted)
	}
	opData := accepted["data"].(map[string]any)
	opID := opData["operationId"].(string)
	resourceID := opData["resourceId"].(string)

	worker := life.Worker{Store: h.Lifecycle, Steps: h.lifecycleSteps}
	if err := worker.RunOne(context.Background(), opID); err != nil {
		t.Fatal(err)
	}
	row, found := testMetaStore(root).Get(resourceID)
	if !found || row.ProjectID != projectID || row.AgentUUID == "" {
		t.Fatalf("expected external sessmeta row with projectId=%s, got found=%v %+v", projectID, found, row)
	}

	// Waiting state observed externally via unified SessionBackend Router.
	if st, ok := h.NativeSession(context.Background(), resourceID); !ok || st.AgentKind != "native" || st.Running || !st.Waiting {
		t.Fatalf("expected waiting=true via SessionBackend, got %+v ok=%v", st, ok)
	}

	// Standard /sessions/:name/cwd and PATCH /sessions/:name work externally.
	cwdRec := httptest.NewRecorder()
	router.ServeHTTP(cwdRec, httptest.NewRequest(http.MethodGet, "/api/sessions/"+resourceID+"/cwd", nil))
	if cwdRec.Code != http.StatusOK || !strings.Contains(cwdRec.Body.String(), row.Home) {
		t.Fatalf("unexpected cwd response: %d %s", cwdRec.Code, cwdRec.Body.String())
	}

	// Worktree remove must fail with SESSIONS_INSIDE while native session is open.
	rmCode, rmBody := apitest.PostJSON(t, router, "/api/git/worktree/remove", map[string]any{"path": row.Home, "forceWorktree": true})
	rmErr, _ := rmBody["error"].(map[string]any)
	if rmCode != http.StatusConflict || rmErr["code"] != "SESSIONS_INSIDE" {
		t.Fatalf("expected SESSIONS_INSIDE, got %d %v", rmCode, rmBody)
	}

	// Modify a file inside the worktree so merge mode commits and merges it back into main.
	if err := os.WriteFile(filepath.Join(row.Home, "native-feature.txt"), []byte("from native\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Close preflight recognizes the worktree and returns external identity.
	statusRec := httptest.NewRecorder()
	router.ServeHTTP(statusRec, httptest.NewRequest(http.MethodGet, "/api/sessions/"+resourceID+"/worktree-status", nil))
	if statusRec.Code != http.StatusOK {
		t.Fatalf("worktree-status=%d %s", statusRec.Code, statusRec.Body.String())
	}
	var statusResp struct {
		Data struct {
			InWorktree      bool   `json:"inWorktree"`
			Path            string `json:"path"`
			Branch          string `json:"branch"`
			Snapshot        string `json:"snapshot"`
			SessionIdentity string `json:"sessionIdentity"`
			Others          int    `json:"others"`
		} `json:"data"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusResp); err != nil {
		t.Fatal(err)
	}
	if !statusResp.Data.InWorktree || statusResp.Data.SessionIdentity != backendagentapi.Identity(row.AgentUUID) || statusResp.Data.Snapshot == "" || statusResp.Data.Others != 0 {
		t.Fatalf("unexpected worktree-status: %+v", statusResp.Data)
	}

	// Submit close lifecycle with mode=merge and verify native session closes, changes merge into repo, and worktree is removed.
	closeCode, closeAccepted := apitest.PostJSON(t, router, "/api/session-lifecycle/operations", map[string]any{
		"kind":       "close",
		"requestKey": "native-close-req-1",
		"resourceId": resourceID,
		"intent": map[string]any{
			"mode":            "merge",
			"path":            statusResp.Data.Path,
			"strategy":        "squash",
			"snapshot":        statusResp.Data.Snapshot,
			"sessionIdentity": statusResp.Data.SessionIdentity,
		},
	})
	if closeCode != http.StatusAccepted {
		t.Fatalf("close accept=%d %v", closeCode, closeAccepted)
	}
	closeOpID := closeAccepted["data"].(map[string]any)["operationId"].(string)
	if err := worker.RunOne(context.Background(), closeOpID); err != nil {
		t.Fatal(err)
	}
	closedOp, err := h.Lifecycle.Get(closeOpID)
	if err != nil || closedOp.State != "succeeded" {
		t.Fatalf("expected close succeeded, got %+v err=%v", closedOp, err)
	}
	if _, err := os.Stat(row.Home); !os.IsNotExist(err) {
		t.Fatalf("expected worktree %s removed, err=%v", row.Home, err)
	}
	mergedContent, err := os.ReadFile(filepath.Join(repo, "native-feature.txt"))
	if err != nil || string(mergedContent) != "from native\n" {
		t.Fatalf("expected merged file in main repo, got %q err=%v", mergedContent, err)
	}
	afterRow, _ := testMetaStore(root).Get(resourceID)
	if afterRow.Status != "dead" {
		t.Fatalf("expected sessmeta status=dead after close, got %+v", afterRow)
	}
}

func TestLifecycleNativeAgentParentAndPeerReview(t *testing.T) {
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	h := newSessionFixture(root)
	attachAgentAPIBackend(h, root)

	type fakeSession struct {
		uuid          string
		taskID        string
		dir           string
		task          string
		startupPrompt string
		env           map[string]any
		closed        bool
	}
	var mu sync.Mutex
	parentID := id.NewAt(time.Now().Add(-time.Minute))
	sessions := map[string]*fakeSession{
		"parent-uuid": {uuid: "parent-uuid", taskID: "task-parent", dir: repo},
	}
	_ = h.recordAPISessionLedger(context.Background(), lifecycleRuntime(context.Background()), parentID, "Parent", "", "lifecycle", repo, "", "native", "parent-uuid")

	steered := map[string][]string{}
	var seq atomic.Int64
	startFakeAgentRuntime(t, root, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/native-sessions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			uuid := fmt.Sprintf("agent-uuid-%d", seq.Add(1))
			dir, _ := body["directory"].(string)
			task, _ := body["task"].(string)
			startup, _ := body["startupPrompt"].(string)
			envMap, _ := body["env"].(map[string]any)
			sessions[uuid] = &fakeSession{uuid: uuid, taskID: "task-" + uuid, dir: dir, task: task, startupPrompt: startup, env: envMap}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"session": "roami:" + uuid, "nativeSessionId": uuid, "taskId": "task-" + uuid}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/native-sessions":
			list := []map[string]any{}
			for _, s := range sessions {
				if s.closed {
					continue
				}
				list = append(list, map[string]any{
					"nativeSessionId": s.uuid,
					"taskId":          s.taskID,
					"directory":       s.dir,
					"lifecycle":       "open",
					"taskState":       "succeeded",
					"revision":        1,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": list})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/native-sessions/"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/native-sessions/")
			s, exists := sessions[uuid]
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "NATIVE_SESSION_NOT_FOUND"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"nativeSessionId": s.uuid,
				"taskId":          s.taskID,
				"directory":       s.dir,
				"lifecycle":       "open",
				"taskState":       "succeeded",
				"revision":        1,
			}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/steer"):
			taskID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/tasks/"), "/steer")
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			text, _ := body["text"].(string)
			steered[taskID] = append(steered[taskID], text)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ok": true}})
		default:
			http.NotFound(w, r)
		}
	}))

	router := gin.New()
	router.POST("/api/session-lifecycle/operations", h.LifecycleAccept)
	router.GET("/api/sessions/:name/review/history", h.SessionReviewHistory)

	code, accepted := apitest.PostJSON(t, router, "/api/session-lifecycle/operations", map[string]any{
		"kind":       "create",
		"requestKey": "native-review-create-1",
		"intent": map[string]any{
			"name":     "Child task",
			"task":     "Implement feature",
			"dir":      repo,
			"parent":   parentID,
			"worktree": true,
			"launch":   map[string]any{"agent": "native", "task": "Implement feature"},
			"review":   map[string]any{"agent": "native", "trigger": "submit"},
		},
	})
	if code != http.StatusAccepted {
		t.Fatalf("create with parent+review accept=%d %v", code, accepted)
	}
	opID := accepted["data"].(map[string]any)["operationId"].(string)
	authorSession := accepted["data"].(map[string]any)["resourceId"].(string)

	worker := life.Worker{Store: h.Lifecycle, Steps: h.lifecycleSteps}
	if err := worker.RunOne(context.Background(), opID); err != nil {
		t.Fatal(err)
	}
	done, err := h.Lifecycle.Get(opID)
	if err != nil || done.State != "succeeded" {
		t.Fatalf("expected succeeded, got %+v err=%v", done, err)
	}

	rt := lifecycleRuntime(context.Background())
	meta := testMetaStore(root)
	store := sessionreview.Open(rt)
	pair, err := store.Load(authorSession)
	if err != nil {
		t.Fatalf("expected review pair for %s: %v", authorSession, err)
	}
	authorRow, ok1 := meta.Get(authorSession)
	reviewerRow, ok2 := meta.Get(pair.Reviewer.Session)
	if !ok1 || authorRow.Parent != parentID || authorRow.AgentUUID == "" {
		t.Fatalf("unexpected author sessmeta: ok=%v %+v", ok1, authorRow)
	}
	if !ok2 || reviewerRow.Parent != authorSession || reviewerRow.CreatedBy != "review" || reviewerRow.AgentUUID == "" {
		t.Fatalf("unexpected reviewer sessmeta: ok=%v %+v", ok2, reviewerRow)
	}
	if pair.Author.Identity != backendagentapi.Identity(authorRow.AgentUUID) {
		t.Fatalf("expected author pair identity=%s, got %s", backendagentapi.Identity(authorRow.AgentUUID), pair.Author.Identity)
	}
	mu.Lock()
	authorRec := sessions[authorRow.AgentUUID]
	reviewerRec := sessions[reviewerRow.AgentUUID]
	mu.Unlock()
	if authorRec == nil || authorRec.env["ROAMI_SESSION"] != authorSession || !strings.Contains(authorRec.startupPrompt, pair.Reviewer.Session) {
		t.Fatalf("unexpected author runtime call: %+v", authorRec)
	}
	if reviewerRec == nil || reviewerRec.env["ROAMI_SESSION"] != pair.Reviewer.Session || !strings.Contains(reviewerRec.task, authorSession) {
		t.Fatalf("unexpected reviewer runtime call: %+v", reviewerRec)
	}

	// Make a change in the author's worktree and queue a native review request, then drive delivery.
	if err := os.WriteFile(filepath.Join(pair.Directory, "change.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	queued, err := store.QueueCLINative(context.Background(), rt, authorSession, "", pair.Author.Identity, 0, pair.Reviewer.Session, "[review.request] Please review change.txt")
	if err != nil || !queued {
		t.Fatalf("QueueCLINative failed: queued=%v err=%v", queued, err)
	}

	now := time.Now()
	h.Live.set(authorSession, liveSnap{Agent: "native", At: now})
	h.Live.set(pair.Reviewer.Session, liveSnap{Agent: "native", At: now})
	h.driveSessionReviews(
		map[string]string{authorSession: "Child task", pair.Reviewer.Session: "review"},
		map[string]bool{authorSession: true, pair.Reviewer.Session: true},
		nil,
		map[string]idleReviewProbe{},
		now,
	)
	mu.Lock()
	delivered := append([]string(nil), steered[reviewerRec.taskID]...)
	mu.Unlock()
	if len(delivered) != 1 || !strings.Contains(delivered[0], "[review.request] r1 rev=") {
		t.Fatalf("expected review request steered to native reviewer, got %v", delivered)
	}

	// Standard review history endpoint works for both author and reviewer using sessmeta alone.
	for _, target := range []string{authorSession, pair.Reviewer.Session} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions/"+target+"/review/history", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("review history for %s returned %d %s", target, rec.Code, rec.Body.String())
		}
	}
}
