package agentapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
)

func TestBackendViaRouterLifecycle(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	sp, err := storage.ResolvePaths(home, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Ensure(); err != nil {
		t.Fatal(err)
	}
	paths, err := agentruntime.Resolve(home, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		mu         sync.Mutex
		closed     bool
		steered    string
		cancelled  bool
		renamedTo  string
		createBody map[string]any
	)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/native-sessions":
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"session":         "roami:uuid-1",
					"nativeSessionId": "uuid-1",
					"taskId":          "task-1",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/native-sessions":
			state := "open"
			if closed {
				state = "closed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{
					"nativeSessionId": "uuid-1",
					"taskId":          "task-1",
					"title":           "Work",
					"directory":       "/repo/wt",
					"lifecycle":       state,
					"taskState":       "waiting_user",
					"revision":        2,
					"lastActivity":    1797400000,
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/native-sessions/uuid-1":
			state := "open"
			if closed {
				state = "closed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"nativeSessionId": "uuid-1",
					"taskId":          "task-1",
					"title":           "Work",
					"directory":       "/repo/wt",
					"lifecycle":       state,
					"taskState":       "waiting_user",
					"revision":        2,
					"lastActivity":    1797400000,
				},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/native-sessions/uuid-1":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			renamedTo = body["name"]
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/native-sessions/uuid-1/conversation":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"messages": []map[string]any{
						{"role": "assistant", "content": map[string]any{"text": "ready to proceed"}},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/task-1/steer":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			steered, _ = body["text"].(string)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/task-1/cancel":
			cancelled = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tasks/task-1":
			closure := "open"
			if closed {
				closure = "closed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"task":           map[string]any{"revision": 2},
					"attempts":       []map[string]any{{"id": "run-1"}},
					"sessionClosure": map[string]any{"state": closure},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/task-1/close-session":
			closed = true
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"state": "closed"}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	router := sessionbackend.NewRouter("", map[string]sessionbackend.SessionBackend{
		string(sessionbackend.BackendAgentAPI): New(home, data),
	})
	ctx := context.Background()

	ref, err := router.CreateWithBackend(ctx, string(sessionbackend.BackendAgentAPI), sessionbackend.CreateSpec{
		SessionID:   "2026-1217-1500-abcd",
		OperationID: "op-1",
		Label:       "Work",
		Dir:         "/repo/wt",
		Task:        "Do task",
		Env:         []string{"ROAMI_SESSION=2026-1217-1500-abcd"},
	})
	if err != nil {
		t.Fatalf("CreateWithBackend: %v", err)
	}
	if ref.AgentSessionUUID != "uuid-1" || ref.ProcessID != "agent-native:uuid-1" {
		t.Fatalf("unexpected ref: %+v", ref)
	}
	for _, forbidden := range []string{"sessionId", "projectId", "branch", "parentSessionId"} {
		if _, found := createBody[forbidden]; found {
			t.Fatalf("runtime payload leaked host field %q: %+v", forbidden, createBody)
		}
	}

	meta := sessmeta.New(home)
	meta.DataDir = data
	if err := meta.Put(sessmeta.Row{Session: ref.SessionID, Label: "Work", Backend: string(sessionbackend.BackendAgentAPI), InitialCwd: "/repo/wt"}); err != nil {
		t.Fatal(err)
	}
	_ = meta.SetAgentKind(ref.SessionID, "native")
	_ = meta.SetAgentSession(ref.SessionID, ref.AgentSessionUUID)

	list, err := router.List(ctx)
	if err != nil || len(list) != 1 || list[0].ID != ref.SessionID || !list[0].Waiting || list[0].AgentKind != "native" {
		t.Fatalf("List = %+v, err=%v", list, err)
	}
	st, err := router.Observe(ctx, ref.SessionID)
	if err != nil || st.Status != sessionbackend.StatusAlive || !st.Waiting || st.ProcessID != "agent-native:uuid-1" {
		t.Fatalf("Observe = %+v, err=%v", st, err)
	}
	if err := router.Rename(ctx, ref.SessionID, "Renamed"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if renamedTo != "Renamed" {
		t.Fatalf("renamedTo = %q", renamedTo)
	}
	if _, err := router.Submit(ctx, sessionbackend.Target{SessionID: ref.SessionID}, sessionbackend.SubmitReq{Payload: "continue"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if steered != "continue" {
		t.Fatalf("steered = %q", steered)
	}
	capRes, err := router.Capture(ctx, sessionbackend.Target{SessionID: ref.SessionID}, sessionbackend.CaptureOpts{Lines: 10})
	if err != nil || !strings.Contains(capRes.Text, "ready to proceed") {
		t.Fatalf("Capture = %+v, err=%v", capRes, err)
	}
	if err := router.WriteInput(ctx, sessionbackend.Target{SessionID: ref.SessionID}, 0, []byte{0x1b}); err != nil {
		t.Fatalf("WriteInput(Esc): %v", err)
	}
	if !cancelled {
		t.Fatal("expected Escape to cancel task")
	}
	if err := router.Close(ctx, ref.SessionID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if row, ok := meta.Get(ref.SessionID); !ok || row.Status != "dead" {
		t.Fatalf("expected sessmeta status=dead after Close, got %+v ok=%v", row, ok)
	}
}
