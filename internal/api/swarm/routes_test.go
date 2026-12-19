package swarmapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/swarm"
)

type fakeDriver struct {
	mu          sync.Mutex
	nextSeq     int
	sessions    map[string]swarm.RuntimeState
	launchErr   error
	launchCalls []swarm.LaunchRequest
	sent        []string
	stopped     []string
}

func newFakeDriver() *fakeDriver {
	return &fakeDriver{sessions: make(map[string]swarm.RuntimeState)}
}

func (d *fakeDriver) Launch(_ context.Context, req swarm.LaunchRequest) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.launchCalls = append(d.launchCalls, req)
	if d.launchErr != nil {
		return "", d.launchErr
	}
	d.nextSeq++
	sid := fmt.Sprintf("sess-%d", d.nextSeq)
	d.sessions[sid] = swarm.StateIdle
	return sid, nil
}

func (d *fakeDriver) SendText(_ context.Context, sessionID, _, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sent = append(d.sent, sessionID+":"+text)
	return nil
}

func (d *fakeDriver) Observe(_ context.Context, sessionID string) (swarm.RuntimeObservation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, ok := d.sessions[sessionID]
	if !ok {
		return swarm.RuntimeObservation{State: swarm.StateOffline}, nil
	}
	return swarm.RuntimeObservation{State: st, LastActivityAt: time.Now()}, nil
}

func (d *fakeDriver) Stop(_ context.Context, sessionID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sessions, sessionID)
	d.stopped = append(d.stopped, sessionID)
	return nil
}

func newTestService(t *testing.T) (*swarm.Service, *fakeDriver, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	paths, err := storage.ResolvePaths(root, root)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	store, err := swarm.OpenStore(paths)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	drv := newFakeDriver()
	svc := swarm.NewService(swarm.ServiceOptions{
		Store:  store,
		Driver: drv,
	})
	projectDir := filepath.Join(root, "project")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("mkdir projectDir: %v", err)
	}
	return svc, drv, projectDir
}

func newTestRouter(svc *swarm.Service, opts Options) *gin.Engine {
	r := gin.New()
	MountWithOptions(r.Group("/api"), svc, opts)
	return r
}

func doJSON(t *testing.T, r http.Handler, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

type apiErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeError(t *testing.T, w *httptest.ResponseRecorder) apiErrorEnvelope {
	t.Helper()
	var env apiErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope (status %d, body %q): %v", w.Code, w.Body.String(), err)
	}
	return env
}

func TestNilServiceUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := newTestRouter(nil, Options{})
	w := doJSON(t, r, http.MethodGet, "/api/v2/swarms", nil, nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
	env := decodeError(t, w)
	if env.Error.Code != "SWARM_UNAVAILABLE" {
		t.Fatalf("code = %q, want SWARM_UNAVAILABLE", env.Error.Code)
	}
}

func TestSwarmRESTFullLifecycle(t *testing.T) {
	svc, drv, projectDir := newTestService(t)
	r := newTestRouter(svc, Options{})

	// 1. Create swarm with initial Main member.
	w := doJSON(t, r, http.MethodPost, "/api/v2/swarms", map[string]any{
		"name":       "Alpha Team",
		"projectId":  "proj-1",
		"projectDir": projectDir,
		"members": []map[string]any{
			{"name": "Main", "role": "main", "mission": "Lead work", "executor": "claude", "startNow": true},
		},
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create swarm: status=%d body=%s", w.Code, w.Body.String())
	}
	var createResp struct {
		Data swarm.SwarmSnapshot `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("unmarshal create: %v", err)
	}
	swarmID := createResp.Data.Swarm.ID
	if swarmID == "" || len(createResp.Data.Members) != 1 {
		t.Fatalf("unexpected create snapshot: %+v", createResp.Data)
	}
	mainID := createResp.Data.Members[0].ID
	if createResp.Data.Members[0].RuntimeState != swarm.StateIdle {
		t.Fatalf("main state = %q, want idle", createResp.Data.Members[0].RuntimeState)
	}

	// 2. List swarms with projectId filter.
	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms?projectId=proj-1", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list swarms: status=%d body=%s", w.Code, w.Body.String())
	}
	var listResp struct {
		Data []swarm.SwarmSummary `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || len(listResp.Data) != 1 {
		t.Fatalf("list swarms mismatch: err=%v len=%d", err, len(listResp.Data))
	}
	if listResp.Data[0].OnlineCount != 1 {
		t.Fatalf("onlineCount = %d, want 1", listResp.Data[0].OnlineCount)
	}

	// 3. Patch swarm (rename & pause/resume).
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID, map[string]any{
		"name":   "Beta Team",
		"paused": true,
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("patch swarm: status=%d body=%s", w.Code, w.Body.String())
	}
	var patchSwarmResp struct {
		Data swarm.SwarmEntry `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &patchSwarmResp)
	if patchSwarmResp.Data.Name != "Beta Team" || !patchSwarmResp.Data.Paused {
		t.Fatalf("patch swarm unexpected: %+v", patchSwarmResp.Data)
	}
	// Resume for further tests.
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID, map[string]any{"paused": false}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("resume swarm: status=%d", w.Code)
	}

	// 4. Add member, conflict check, hot-switch, session control, retire.
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/members", map[string]any{
		"name":     "Writer",
		"mission":  "Write docs",
		"executor": "mcode",
		"model":    "gpt-5",
		"startNow": true,
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("add member: status=%d body=%s", w.Code, w.Body.String())
	}
	var memberResp struct {
		Data swarm.MemberView `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &memberResp)
	writerID := memberResp.Data.ID
	oldSession := memberResp.Data.SessionID
	if oldSession == "" {
		t.Fatal("expected writer sessionId")
	}

	// Duplicate name -> 409 MEMBER_NAME_TAKEN
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/members", map[string]any{
		"name":     "Writer",
		"executor": "claude",
	}, nil)
	if w.Code != http.StatusConflict || decodeError(t, w).Error.Code != "MEMBER_NAME_TAKEN" {
		t.Fatalf("expected 409 MEMBER_NAME_TAKEN, got %d %s", w.Code, w.Body.String())
	}

	// Hot-switch Writer from mcode to codex.
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/members/"+writerID, map[string]any{
		"executor": "codex",
		"model":    "o3",
		"mission":  "Write great docs",
		"restart":  true,
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("patch member: status=%d body=%s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &memberResp)
	if memberResp.Data.Executor != "codex" || memberResp.Data.SessionID == oldSession || memberResp.Data.MissionVersion != 2 {
		t.Fatalf("hot switch mismatch: %+v", memberResp.Data)
	}

	// Control session stop -> offline, then start -> idle.
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/members/"+writerID+"/session", map[string]any{"action": "stop"}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stop session: status=%d body=%s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &memberResp)
	if memberResp.Data.RuntimeState != swarm.StateOffline {
		t.Fatalf("after stop state=%q, want offline", memberResp.Data.RuntimeState)
	}
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/members/"+writerID+"/session", map[string]any{"action": "start"}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("start session: status=%d body=%s", w.Code, w.Body.String())
	}
	// Invalid session action -> 400 SWARM_INVALID_INPUT
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/members/"+writerID+"/session", map[string]any{"action": "explode"}, nil)
	if w.Code != http.StatusBadRequest || decodeError(t, w).Error.Code != "SWARM_INVALID_INPUT" {
		t.Fatalf("expected 400 SWARM_INVALID_INPUT, got %d %s", w.Code, w.Body.String())
	}

	// 5. Tasks CRUD + filter.
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/tasks", map[string]any{
		"title":            "Publish release notes",
		"description":      "Draft and verify",
		"assigneeMemberId": writerID,
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create task: status=%d body=%s", w.Code, w.Body.String())
	}
	var taskResp struct {
		Data swarm.Task `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &taskResp)
	taskID := taskResp.Data.ID

	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/tasks/"+taskID, map[string]any{
		"status":    "doing",
		"needHuman": true,
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("update task: status=%d body=%s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &taskResp)
	if taskResp.Data.Status != swarm.TaskDoing || !taskResp.Data.NeedHuman || taskResp.Data.Version != 2 {
		t.Fatalf("unexpected task update: %+v", taskResp.Data)
	}

	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/tasks?assignee="+writerID+"&status=todo,doing", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list tasks: status=%d body=%s", w.Code, w.Body.String())
	}
	var tasksResp struct {
		Data []swarm.Task `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &tasksResp)
	if len(tasksResp.Data) != 1 || tasksResp.Data[0].ID != taskID {
		t.Fatalf("list tasks mismatch: %+v", tasksResp.Data)
	}

	// Missing task -> 404 TASK_NOT_FOUND
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/tasks/missing-tid", map[string]any{"status": "done"}, nil)
	if w.Code != http.StatusNotFound || decodeError(t, w).Error.Code != "TASK_NOT_FOUND" {
		t.Fatalf("expected 404 TASK_NOT_FOUND, got %d %s", w.Code, w.Body.String())
	}

	// 6. Messages + pagination + inbox.
	for i := 1; i <= 3; i++ {
		w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/messages", map[string]any{
			"body": fmt.Sprintf("Group msg %d @Writer", i),
		}, nil)
		if w.Code != http.StatusCreated {
			t.Fatalf("send msg %d: status=%d body=%s", i, w.Code, w.Body.String())
		}
	}
	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/messages?limit=2", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list messages: status=%d body=%s", w.Code, w.Body.String())
	}
	var msgPageResp struct {
		Data struct {
			Messages []swarm.Message `json:"messages"`
			HasMore  bool            `json:"hasMore"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &msgPageResp)
	if len(msgPageResp.Data.Messages) != 2 || !msgPageResp.Data.HasMore {
		t.Fatalf("expected 2 messages with hasMore=true, got %+v", msgPageResp.Data)
	}

	// Direct message + unreadCount + inbox pull.
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/messages", map[string]any{
		"body":              "Direct ping",
		"recipientMemberId": writerID,
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("send direct: status=%d body=%s", w.Code, w.Body.String())
	}
	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/messages?recipient="+writerID, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list direct: status=%d body=%s", w.Code, w.Body.String())
	}
	var directResp struct {
		Data struct {
			Messages    []swarm.Message `json:"messages"`
			UnreadCount int             `json:"unreadCount"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &directResp)
	if len(directResp.Data.Messages) != 1 || directResp.Data.UnreadCount == 0 {
		t.Fatalf("unexpected direct response: %+v", directResp.Data)
	}

	// Pull inbox with markRead=true, then subsequent unreadOnly=true returns empty.
	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/members/"+writerID+"/inbox?unreadOnly=true&markRead=true", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("pull inbox: status=%d body=%s", w.Code, w.Body.String())
	}
	var inboxResp struct {
		Data []swarm.Message `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &inboxResp)
	if len(inboxResp.Data) == 0 {
		t.Fatal("expected unread messages in inbox")
	}
	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/members/"+writerID+"/inbox?unreadOnly=true&markRead=true", nil, nil)
	_ = json.Unmarshal(w.Body.Bytes(), &inboxResp)
	if len(inboxResp.Data) != 0 {
		t.Fatalf("expected 0 unread messages after markRead, got %d", len(inboxResp.Data))
	}

	// 7. Artifacts (valid + traversal rejection).
	artFile := filepath.Join(projectDir, "draft.md")
	if err := os.WriteFile(artFile, []byte("# Hello\n"), 0o644); err != nil {
		t.Fatalf("write artifact file: %v", err)
	}
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/artifacts", map[string]any{
		"taskId":   taskID,
		"memberId": writerID,
		"path":     "draft.md",
		"summary":  "Initial draft",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("submit artifact: status=%d body=%s", w.Code, w.Body.String())
	}
	var artResp struct {
		Data swarm.Artifact `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &artResp)
	if artResp.Data.SHA256 == "" || artResp.Data.Bytes != 8 {
		t.Fatalf("unexpected artifact: %+v", artResp.Data)
	}

	// Symlink escape -> 403 SWARM_SCOPE_MISMATCH
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outside, []byte("secret"), 0o600)
	_ = os.Symlink(outside, filepath.Join(projectDir, "escape.txt"))
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/artifacts", map[string]any{
		"path":    "escape.txt",
		"summary": "bad",
	}, nil)
	if w.Code != http.StatusForbidden || decodeError(t, w).Error.Code != "SWARM_SCOPE_MISMATCH" {
		t.Fatalf("expected 403 SWARM_SCOPE_MISMATCH on symlink, got %d %s", w.Code, w.Body.String())
	}

	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/artifacts?taskId="+taskID, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list artifacts: status=%d", w.Code)
	}
	var artListResp struct {
		Data []swarm.Artifact `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &artListResp)
	if len(artListResp.Data) != 1 {
		t.Fatalf("expected 1 artifact, got %d", len(artListResp.Data))
	}

	// 8. Crons (periodic + one-shot + delete).
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/crons", map[string]any{
		"name":           "Daily standup",
		"targetMemberId": mainID,
		"schedule":       "0 9 * * *",
		"prompt":         "Review daily metrics",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("add periodic cron: status=%d body=%s", w.Code, w.Body.String())
	}
	var cronResp struct {
		Data swarm.CronJob `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &cronResp)
	cronID := cronResp.Data.ID

	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/crons", map[string]any{
		"targetMemberId": writerID,
		"afterSeconds":   600,
		"prompt":         "Check replies",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("add one-shot cron: status=%d body=%s", w.Code, w.Body.String())
	}

	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/crons", nil, nil)
	var cronListResp struct {
		Data []swarm.CronJob `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &cronListResp)
	if len(cronListResp.Data) != 2 {
		t.Fatalf("expected 2 crons, got %d", len(cronListResp.Data))
	}

	w = doJSON(t, r, http.MethodDelete, "/api/v2/swarms/"+swarmID+"/crons/"+cronID, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete cron: status=%d body=%s", w.Code, w.Body.String())
	}
	w = doJSON(t, r, http.MethodDelete, "/api/v2/swarms/"+swarmID+"/crons/"+cronID, nil, nil)
	if w.Code != http.StatusNotFound || decodeError(t, w).Error.Code != "CRON_NOT_FOUND" {
		t.Fatalf("expected 404 CRON_NOT_FOUND, got %d %s", w.Code, w.Body.String())
	}

	// 9. Launch failure maps to 500 RUNTIME_LAUNCH_FAILED.
	drv.mu.Lock()
	drv.launchErr = errors.New("binary not installed")
	drv.mu.Unlock()
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/members/"+writerID+"/session", map[string]any{"action": "restart"}, nil)
	if w.Code != http.StatusInternalServerError || decodeError(t, w).Error.Code != "RUNTIME_LAUNCH_FAILED" {
		t.Fatalf("expected 500 RUNTIME_LAUNCH_FAILED, got %d %s", w.Code, w.Body.String())
	}
	drv.mu.Lock()
	drv.launchErr = nil
	drv.mu.Unlock()

	// 10. Retire member + delete swarm -> 404 SWARM_NOT_FOUND.
	w = doJSON(t, r, http.MethodDelete, "/api/v2/swarms/"+swarmID+"/members/"+writerID, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("retire member: status=%d body=%s", w.Code, w.Body.String())
	}
	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/members/nonexistent", nil, nil)
	if w.Code != http.StatusNotFound || decodeError(t, w).Error.Code != "MEMBER_NOT_FOUND" {
		t.Fatalf("expected 404 MEMBER_NOT_FOUND, got %d %s", w.Code, w.Body.String())
	}

	w = doJSON(t, r, http.MethodDelete, "/api/v2/swarms/"+swarmID, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete swarm: status=%d body=%s", w.Code, w.Body.String())
	}
	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID, nil, nil)
	if w.Code != http.StatusNotFound || decodeError(t, w).Error.Code != "SWARM_NOT_FOUND" {
		t.Fatalf("expected 404 SWARM_NOT_FOUND, got %d %s", w.Code, w.Body.String())
	}
}

func TestSSERealTimeEventsAndDisconnectCleanup(t *testing.T) {
	svc, _, projectDir := newTestService(t)
	r := newTestRouter(svc, Options{HeartbeatInterval: 40 * time.Millisecond})
	ts := httptest.NewServer(r)
	defer ts.Close()

	// Missing swarm returns 404 JSON before upgrading to SSE.
	resp404, err := http.Get(ts.URL + "/api/v2/swarms/sw-missing/events")
	if err != nil {
		t.Fatalf("get missing sse: %v", err)
	}
	resp404.Body.Close()
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("missing sse status = %d, want 404", resp404.StatusCode)
	}

	snap, err := svc.CreateSwarm(context.Background(), swarm.CreateSwarmRequest{
		Name:       "Live Team",
		ProjectDir: projectDir,
	})
	if err != nil {
		t.Fatalf("create swarm: %v", err)
	}
	swarmID := snap.Swarm.ID

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v2/swarms/"+swarmID+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("open sse: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		cancel()
		resp.Body.Close()
		t.Fatalf("unexpected sse headers: status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	reader := bufio.NewReader(resp.Body)
	// Initial connected comment.
	line, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ": connected") {
		cancel()
		resp.Body.Close()
		t.Fatalf("expected connected comment, got %q err=%v", line, err)
	}
	_, _ = reader.ReadString('\n')

	// Publish a real message through the service and confirm SSE frame arrives.
	sentMsg, err := svc.SendMessage(context.Background(), swarmID, swarm.SendMessageRequest{
		Body: "Hello live stream",
	})
	if err != nil {
		cancel()
		resp.Body.Close()
		t.Fatalf("send message: %v", err)
	}

	sawHeartbeat := false
	sawMessage := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (!sawHeartbeat || !sawMessage) {
		frameLine, readErr := reader.ReadString('\n')
		if readErr != nil {
			cancel()
			resp.Body.Close()
			t.Fatalf("read sse: %v", readErr)
		}
		if strings.HasPrefix(frameLine, ": heartbeat") {
			sawHeartbeat = true
		}
		if strings.HasPrefix(frameLine, "data: ") {
			var ev swarm.Event
			if err := json.Unmarshal([]byte(strings.TrimPrefix(frameLine, "data: ")), &ev); err == nil {
				if ev.Type == swarm.EventMessageCreated && ev.SwarmID == swarmID {
					rawPayload, _ := json.Marshal(ev.Payload)
					if strings.Contains(string(rawPayload), sentMsg.Body) {
						sawMessage = true
					}
				}
			}
		}
	}
	if !sawMessage {
		t.Fatal("did not receive message.created SSE frame")
	}
	if !sawHeartbeat {
		t.Fatal("did not receive SSE heartbeat frame")
	}

	// Cancel client context and verify EventHub subscriber cleanup.
	cancel()
	_ = resp.Body.Close()
	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		if svc.Events().SubscriberCount(swarmID) == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("subscriber count = %d after disconnect, want 0", svc.Events().SubscriberCount(swarmID))
}

func TestMountLocalUnixSocketAndMemberRestrictions(t *testing.T) {
	svc, _, projectDir := newTestService(t)

	snapA, err := svc.CreateSwarm(context.Background(), swarm.CreateSwarmRequest{
		Name:       "Team A",
		ProjectDir: projectDir,
		Members:    []swarm.AddMemberRequest{{Name: "Alice", Executor: "claude"}},
	})
	if err != nil {
		t.Fatalf("create swarm A: %v", err)
	}
	snapB, err := svc.CreateSwarm(context.Background(), swarm.CreateSwarmRequest{
		Name:       "Team B",
		ProjectDir: projectDir,
	})
	if err != nil {
		t.Fatalf("create swarm B: %v", err)
	}
	aliceID := snapA.Members[0].ID

	sockDir, err := os.MkdirTemp("", "roami-sw-test-")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	defer os.RemoveAll(sockDir)
	sockPath := filepath.Join(sockDir, "swarm-v2.sock")

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	_ = os.Chmod(sockPath, 0o600)

	localEngine := gin.New()
	MountLocal(localEngine, svc)
	srv := &http.Server{Handler: localEngine}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		_ = srv.Close()
		_ = ln.Close()
	}()

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
			},
		},
	}

	// 1. External local caller (no member header) can list swarms without login cookie.
	resp, err := client.Get("http://unix/api/v2/swarms")
	if err != nil {
		t.Fatalf("unix list swarms: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("external local list status = %d, want 200", resp.StatusCode)
	}
	var listResp struct {
		Data []swarm.SwarmSummary `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listResp)
	resp.Body.Close()
	if len(listResp.Data) != 2 {
		t.Fatalf("expected 2 swarms via unix socket, got %d", len(listResp.Data))
	}

	// 2. Member session (either X-Roami-Member-Id or X-Roami-Swarm-Member) is forbidden from listing swarms.
	for _, hdr := range []string{HeaderMemberID, HeaderSwarmMember} {
		req, _ := http.NewRequest(http.MethodGet, "http://unix/api/v2/swarms", nil)
		req.Header.Set(hdr, aliceID)
		resp, err = client.Do(req)
		if err != nil {
			t.Fatalf("member list request (%s): %v", hdr, err)
		}
		var errEnv apiErrorEnvelope
		_ = json.NewDecoder(resp.Body).Decode(&errEnv)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || errEnv.Error.Code != "SWARM_SCOPE_MISMATCH" {
			t.Fatalf("expected 403 SWARM_SCOPE_MISMATCH for member ls (%s), got %d %+v", hdr, resp.StatusCode, errEnv)
		}
	}

	// 3a. Cross-Swarm access with mismatched X-Roami-Swarm-Id is rejected with 403 SWARM_SCOPE_MISMATCH.
	assertForbidden := func(name string, method, url string, body string, headers map[string]string) {
		t.Helper()
		var rdr *strings.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		} else {
			rdr = strings.NewReader("")
		}
		req, _ := http.NewRequest(method, url, rdr)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: request error: %v", name, err)
		}
		var errEnv apiErrorEnvelope
		_ = json.NewDecoder(resp.Body).Decode(&errEnv)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || errEnv.Error.Code != "SWARM_SCOPE_MISMATCH" {
			t.Fatalf("%s: expected 403 SWARM_SCOPE_MISMATCH, got %d %+v", name, resp.StatusCode, errEnv)
		}
	}

	assertForbidden("mismatched Swarm-Id header",
		http.MethodGet, "http://unix/api/v2/swarms/"+snapB.Swarm.ID, "",
		map[string]string{HeaderSwarmMember: aliceID, HeaderSwarmID: snapA.Swarm.ID})

	// 3b. Omitting X-Roami-Swarm-Id while accessing another Swarm is STILL rejected by DB membership check.
	assertForbidden("omitted Swarm-Id accessing other swarm (X-Roami-Member-Id)",
		http.MethodGet, "http://unix/api/v2/swarms/"+snapB.Swarm.ID, "",
		map[string]string{HeaderMemberID: aliceID})
	assertForbidden("omitted Swarm-Id posting to other swarm (X-Roami-Swarm-Member)",
		http.MethodPost, "http://unix/api/v2/swarms/"+snapB.Swarm.ID+"/messages", `{"body":"hijack"}`,
		map[string]string{HeaderSwarmMember: aliceID})

	// 3c. Forging X-Roami-Swarm-Id to match target Swarm B is STILL rejected because Alice does not belong to Swarm B.
	assertForbidden("forged Swarm-Id matching target swarm",
		http.MethodPost, "http://unix/api/v2/swarms/"+snapB.Swarm.ID+"/messages", `{"body":"forged"}`,
		map[string]string{HeaderMemberID: aliceID, HeaderSwarmID: snapB.Swarm.ID})

	// 3d. Forging a nonexistent member ID is rejected with 403 SWARM_SCOPE_MISMATCH.
	assertForbidden("forged nonexistent member ID",
		http.MethodGet, "http://unix/api/v2/swarms/"+snapA.Swarm.ID, "",
		map[string]string{HeaderMemberID: "mem-does-not-exist", HeaderSwarmID: snapA.Swarm.ID})

	// 3e. Conflicting primary & alias member headers are rejected.
	assertForbidden("conflicting member headers",
		http.MethodGet, "http://unix/api/v2/swarms/"+snapA.Swarm.ID, "",
		map[string]string{HeaderMemberID: aliceID, HeaderSwarmMember: "mem-other"})

	// 4. Member can post to its own Swarm using X-Roami-Member-Id (without X-Roami-Swarm-Id) and authorMemberId is inferred.
	req, _ := http.NewRequest(http.MethodPost, "http://unix/api/v2/swarms/"+snapA.Swarm.ID+"/messages", strings.NewReader(`{"body":"Reporting in"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderMemberID, aliceID)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("member send message: %v", err)
	}
	var msgResp struct {
		Data swarm.Message `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&msgResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("member send status = %d, want 201", resp.StatusCode)
	}
	if msgResp.Data.AuthorMemberID != aliceID || msgResp.Data.AuthorKind != swarm.AuthorMember {
		t.Fatalf("expected inferred member author %s, got %+v", aliceID, msgResp.Data)
	}

	// 5. Once Alice is retired, her member ID is rejected with 403 SWARM_SCOPE_MISMATCH.
	if _, err := svc.RetireMember(context.Background(), snapA.Swarm.ID, aliceID); err != nil {
		t.Fatalf("retire alice: %v", err)
	}
	assertForbidden("retired member accessing former swarm",
		http.MethodGet, "http://unix/api/v2/swarms/"+snapA.Swarm.ID, "",
		map[string]string{HeaderMemberID: aliceID})
}

func TestMessagesKindAuditQueryAndExecutorSnapshotHTTP(t *testing.T) {
	svc, _, projectDir := newTestService(t)
	r := newTestRouter(svc, Options{})

	w := doJSON(t, r, http.MethodPost, "/api/v2/swarms", map[string]any{
		"name":       "Audit Team",
		"projectDir": projectDir,
		"members": []map[string]any{
			{"name": "Main", "role": "main", "executor": "claude", "model": "claude-sonnet-4", "startNow": true},
			{"name": "Writer", "executor": "mcode", "model": "MiniMax-M2.5", "startNow": true},
		},
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create swarm: status=%d body=%s", w.Code, w.Body.String())
	}
	var snapResp struct {
		Data swarm.SwarmSnapshot `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &snapResp)
	swarmID := snapResp.Data.Swarm.ID
	var mainID, writerID string
	for _, m := range snapResp.Data.Members {
		if m.Name == "Main" {
			mainID = m.ID
		} else if m.Name == "Writer" {
			writerID = m.ID
		}
	}

	// Send group message and direct messages from Main & Writer.
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/messages", map[string]any{
		"authorMemberId": mainID,
		"body":           "Group update from claude",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("send group msg: %d %s", w.Code, w.Body.String())
	}
	var msg1Resp struct {
		Data swarm.Message `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &msg1Resp)
	if msg1Resp.Data.AuthorExecutor != "claude" || msg1Resp.Data.AuthorModel != "claude-sonnet-4" {
		t.Fatalf("expected claude snapshot on group msg, got %+v", msg1Resp.Data)
	}

	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/messages", map[string]any{
		"authorMemberId":    mainID,
		"recipientMemberId": writerID,
		"body":              "DM 1 Main->Writer",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("send dm1: %d %s", w.Code, w.Body.String())
	}
	var dm1Resp struct {
		Data swarm.Message `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &dm1Resp)

	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/messages", map[string]any{
		"authorMemberId":    writerID,
		"recipientMemberId": mainID,
		"body":              "DM 2 Writer->Main",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("send dm2: %d %s", w.Code, w.Body.String())
	}

	// Switch Main to codex/gpt-5.4, then send a 3rd DM.
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/members/"+mainID, map[string]any{
		"executor": "codex",
		"model":    "gpt-5.4",
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("switch Main: %d %s", w.Code, w.Body.String())
	}

	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/messages", map[string]any{
		"authorMemberId":    mainID,
		"recipientMemberId": writerID,
		"body":              "DM 3 Main(codex)->Writer",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("send dm3: %d %s", w.Code, w.Body.String())
	}

	// Global kind=direct returns all 3 DMs across both members in ascending ID order with preserved snapshots.
	w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/messages?kind=direct", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list kind=direct: %d %s", w.Code, w.Body.String())
	}
	var pageResp struct {
		Data struct {
			Messages []swarm.Message `json:"messages"`
			HasMore  bool            `json:"hasMore"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &pageResp)
	if len(pageResp.Data.Messages) != 3 || pageResp.Data.HasMore {
		t.Fatalf("expected 3 direct messages, hasMore=false, got %+v", pageResp.Data)
	}
	if pageResp.Data.Messages[0].AuthorExecutor != "claude" || pageResp.Data.Messages[0].AuthorModel != "claude-sonnet-4" {
		t.Fatalf("dm1 historical snapshot lost: %+v", pageResp.Data.Messages[0])
	}
	if pageResp.Data.Messages[1].AuthorExecutor != "mcode" || pageResp.Data.Messages[1].AuthorModel != "MiniMax-M2.5" {
		t.Fatalf("dm2 snapshot mismatch: %+v", pageResp.Data.Messages[1])
	}
	if pageResp.Data.Messages[2].AuthorExecutor != "codex" || pageResp.Data.Messages[2].AuthorModel != "gpt-5.4" {
		t.Fatalf("dm3 snapshot mismatch: %+v", pageResp.Data.Messages[2])
	}

	// Pagination with kind=direct,system&limit=2&after=<dm1.ID>
	w = doJSON(t, r, http.MethodGet, fmt.Sprintf("/api/v2/swarms/%s/messages?kind=direct,system&after=%d&limit=2", swarmID, dm1Resp.Data.ID), nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list paginated audit: %d %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &pageResp)
	if len(pageResp.Data.Messages) != 2 || !pageResp.Data.HasMore {
		t.Fatalf("expected 2 messages with hasMore=true, got %+v", pageResp.Data)
	}

	// Invalid kind (including empty comma segments) -> 400 SWARM_INVALID_INPUT.
	for _, bad := range []string{"bogus", "direct,nope", ",", "direct,", ",direct", "direct,,tick"} {
		w = doJSON(t, r, http.MethodGet, "/api/v2/swarms/"+swarmID+"/messages?kind="+bad, nil, nil)
		if w.Code != http.StatusBadRequest || decodeError(t, w).Error.Code != "SWARM_INVALID_INPUT" {
			t.Fatalf("kind=%q: expected 400 SWARM_INVALID_INPUT, got %d %s", bad, w.Code, w.Body.String())
		}
	}
}

func TestMemberSwitchModeAndCronPatchHTTPWithSSE(t *testing.T) {
	svc, drv, projectDir := newTestService(t)
	r := newTestRouter(svc, Options{HeartbeatInterval: time.Second})
	ts := httptest.NewServer(r)
	defer ts.Close()

	snap, err := svc.CreateSwarm(context.Background(), swarm.CreateSwarmRequest{
		Name:       "Switch & Cron SSE Team",
		ProjectDir: projectDir,
		Members: []swarm.AddMemberRequest{
			{Name: "Main", Role: swarm.RoleMain, Executor: "claude", Model: "claude-sonnet-4", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainM := snap.Members[0]

	// Open SSE stream before mutations.
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v2/swarms/"+swarmID+"/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("open sse: %v", err)
	}
	defer sseResp.Body.Close()

	reader := bufio.NewReader(sseResp.Body)
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatalf("read sse connected: %v", err)
	}
	_, _ = reader.ReadString('\n')

	eventsCh := make(chan swarm.Event, 32)
	go func() {
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				close(eventsCh)
				return
			}
			if strings.HasPrefix(line, "data: ") {
				var ev swarm.Event
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err == nil {
					eventsCh <- ev
				}
			}
		}
	}()

	// 1. Invalid switchMode returns 400 SWARM_INVALID_INPUT.
	w := doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/members/"+mainM.ID, map[string]any{
		"executor":   "codex",
		"switchMode": "invalid_mode",
	}, nil)
	if w.Code != http.StatusBadRequest || decodeError(t, w).Error.Code != "SWARM_INVALID_INPUT" {
		t.Fatalf("expected 400 SWARM_INVALID_INPUT, got %d %s", w.Code, w.Body.String())
	}

	// 2. Mark Main working and queue after_turn switch.
	drv.mu.Lock()
	drv.sessions[mainM.SessionID] = swarm.StateWorking
	drv.mu.Unlock()

	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/members/"+mainM.ID, map[string]any{
		"executor":   "codex",
		"model":      "gpt-5.4",
		"switchMode": "after_turn",
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("patch member after_turn: %d %s", w.Code, w.Body.String())
	}
	var memberResp struct {
		Data swarm.MemberView `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &memberResp)
	if memberResp.Data.RuntimeState != swarm.StateWorking ||
		memberResp.Data.PendingExecutor != "codex" || memberResp.Data.PendingModel != "gpt-5.4" {
		t.Fatalf("unexpected after_turn response: %+v", memberResp.Data)
	}

	// Transition to idle and flush -> executes 4-step handoff & emits system message.
	drv.mu.Lock()
	drv.sessions[mainM.SessionID] = swarm.StateIdle
	drv.mu.Unlock()
	svc.FlushInboxesOnce(context.Background())

	// 3. Create cron and PATCH it (toggle enabled + update schedule/prompt) -> verify cron.updated SSE.
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/crons", map[string]any{
		"name":           "Standup",
		"targetMemberId": mainM.ID,
		"schedule":       "0 9 * * *",
		"prompt":         "Run standup",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("add cron: %d %s", w.Code, w.Body.String())
	}
	var cronResp struct {
		Data swarm.CronJob `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &cronResp)
	cronID := cronResp.Data.ID

	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/crons/"+cronID, map[string]any{
		"enabled":  false,
		"name":     "Paused Standup",
		"schedule": "30 9 * * *",
		"prompt":   "Updated standup",
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("patch cron: %d %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &cronResp)
	if cronResp.Data.Enabled || cronResp.Data.Name != "Paused Standup" ||
		cronResp.Data.Schedule != "30 9 * * *" || cronResp.Data.Prompt != "Updated standup" {
		t.Fatalf("unexpected patched cron: %+v", cronResp.Data)
	}

	// Invalid schedule -> 400 SWARM_INVALID_INPUT, missing cron -> 404 CRON_NOT_FOUND.
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/crons/"+cronID, map[string]any{
		"schedule": "not a cron",
	}, nil)
	if w.Code != http.StatusBadRequest || decodeError(t, w).Error.Code != "SWARM_INVALID_INPUT" {
		t.Fatalf("expected 400 SWARM_INVALID_INPUT for bad cron, got %d %s", w.Code, w.Body.String())
	}
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/crons/crn-missing", map[string]any{
		"enabled": true,
	}, nil)
	if w.Code != http.StatusNotFound || decodeError(t, w).Error.Code != "CRON_NOT_FOUND" {
		t.Fatalf("expected 404 CRON_NOT_FOUND, got %d %s", w.Code, w.Body.String())
	}

	// Verify SSE frames received: switching step, system message.created, cron.updated.
	var sawSwitching, sawSysMsg, sawCronUpdated bool
	deadline := time.After(3 * time.Second)
	for !(sawSwitching && sawSysMsg && sawCronUpdated) {
		select {
		case ev, ok := <-eventsCh:
			if !ok {
				t.Fatalf("sse closed early: switching=%v sysMsg=%v cronUpdated=%v", sawSwitching, sawSysMsg, sawCronUpdated)
			}
			rawPayload, _ := json.Marshal(ev.Payload)
			switch ev.Type {
			case swarm.EventMemberUpdated:
				if strings.Contains(string(rawPayload), `"runtimeState":"switching"`) {
					sawSwitching = true
				}
			case swarm.EventMessageCreated:
				if strings.Contains(string(rawPayload), `"kind":"system"`) && strings.Contains(string(rawPayload), "codex") {
					sawSysMsg = true
				}
			case swarm.EventCronUpdated:
				if strings.Contains(string(rawPayload), `"id":"`+cronID+`"`) && strings.Contains(string(rawPayload), `"enabled":false`) {
					sawCronUpdated = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SSE frames: switching=%v sysMsg=%v cronUpdated=%v", sawSwitching, sawSysMsg, sawCronUpdated)
		}
	}
}

func TestCronDeliveryModeAndTargetMemberHTTP(t *testing.T) {
	svc, _, projectDir := newTestService(t)
	r := newTestRouter(svc, Options{})

	snap, err := svc.CreateSwarm(context.Background(), swarm.CreateSwarmRequest{
		Name:       "Cron Delivery HTTP Team",
		ProjectDir: projectDir,
		Members: []swarm.AddMemberRequest{
			{Name: "Main", Role: swarm.RoleMain, Executor: "claude"},
			{Name: "Worker", Role: swarm.RoleMember, Executor: "codex"},
			{Name: "Retired", Role: swarm.RoleMember, Executor: "claude"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := snap.Members[0].ID
	workerID := snap.Members[1].ID
	retiredID := snap.Members[2].ID
	if _, err := svc.RetireMember(context.Background(), swarmID, retiredID); err != nil {
		t.Fatalf("RetireMember: %v", err)
	}

	// 1. POST with deliveryMode="group".
	w := doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/crons", map[string]any{
		"name":           "Group Standup",
		"targetMemberId": mainID,
		"schedule":       "0 9 * * *",
		"prompt":         "Sync team status",
		"deliveryMode":   "group",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST cron group: %d %s", w.Code, w.Body.String())
	}
	var createdResp struct {
		Data swarm.CronJob `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &createdResp)
	if createdResp.Data.DeliveryMode != swarm.CronDeliveryGroup || createdResp.Data.TargetMemberID != mainID {
		t.Fatalf("unexpected created group cron: %+v", createdResp.Data)
	}
	cronID := createdResp.Data.ID

	// 2. POST omitting deliveryMode defaults to "direct".
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/crons", map[string]any{
		"name":           "Default Direct",
		"targetMemberId": mainID,
		"schedule":       "0 10 * * *",
		"prompt":         "Direct ping",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST cron default direct: %d %s", w.Code, w.Body.String())
	}
	var directResp struct {
		Data swarm.CronJob `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &directResp)
	if directResp.Data.DeliveryMode != swarm.CronDeliveryDirect {
		t.Fatalf("expected default deliveryMode=direct, got %+v", directResp.Data)
	}

	// 3. POST with invalid deliveryMode returns 400 SWARM_INVALID_INPUT.
	w = doJSON(t, r, http.MethodPost, "/api/v2/swarms/"+swarmID+"/crons", map[string]any{
		"targetMemberId": mainID,
		"schedule":       "0 9 * * *",
		"prompt":         "Invalid mode",
		"deliveryMode":   "broadcast",
	}, nil)
	if w.Code != http.StatusBadRequest || decodeError(t, w).Error.Code != "SWARM_INVALID_INPUT" {
		t.Fatalf("expected 400 SWARM_INVALID_INPUT, got %d %s", w.Code, w.Body.String())
	}

	// 4. PATCH targetMemberId and deliveryMode to direct.
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/crons/"+cronID, map[string]any{
		"targetMemberId": workerID,
		"deliveryMode":   "direct",
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH cron target+deliveryMode: %d %s", w.Code, w.Body.String())
	}
	var updatedResp struct {
		Data swarm.CronJob `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &updatedResp)
	if updatedResp.Data.TargetMemberID != workerID || updatedResp.Data.DeliveryMode != swarm.CronDeliveryDirect {
		t.Fatalf("unexpected patched cron: %+v", updatedResp.Data)
	}

	// 5. PATCH negative cases: retired member -> 400, missing member -> 404, invalid deliveryMode -> 400.
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/crons/"+cronID, map[string]any{
		"targetMemberId": retiredID,
	}, nil)
	if w.Code != http.StatusBadRequest || decodeError(t, w).Error.Code != "SWARM_INVALID_INPUT" {
		t.Fatalf("expected 400 for retired targetMemberId, got %d %s", w.Code, w.Body.String())
	}
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/crons/"+cronID, map[string]any{
		"targetMemberId": "mem-missing",
	}, nil)
	if w.Code != http.StatusNotFound || decodeError(t, w).Error.Code != "MEMBER_NOT_FOUND" {
		t.Fatalf("expected 404 MEMBER_NOT_FOUND, got %d %s", w.Code, w.Body.String())
	}
	w = doJSON(t, r, http.MethodPatch, "/api/v2/swarms/"+swarmID+"/crons/"+cronID, map[string]any{
		"deliveryMode": "invalid",
	}, nil)
	if w.Code != http.StatusBadRequest || decodeError(t, w).Error.Code != "SWARM_INVALID_INPUT" {
		t.Fatalf("expected 400 for invalid deliveryMode, got %d %s", w.Code, w.Body.String())
	}
}
