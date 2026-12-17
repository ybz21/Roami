package session

import (
	"bytes"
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
	"github.com/ybz21/Roami/internal/session/backend/agentapi"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
)

func TestAgentNativeSessionCLIUsesExternalSessmeta(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("ROAMI_HOME", filepath.Join(root, "home"))
	t.Setenv("ROAMI_DATA", filepath.Join(root, "data"))
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))
	t.Setenv("ROAMI_CONFIG", filepath.Join(root, "config.yaml"))

	storagePaths, err := storage.ResolvePaths("", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storagePaths.Ensure(); err != nil {
		t.Fatal(err)
	}
	paths, err := agentruntime.Resolve("", "")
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
	defer listener.Close()

	// Host sessmeta owns external ID, label, projectId, parent, and home; agent-runtime only knows its internal UUID.
	meta := sessmeta.New(storagePaths.Home)
	meta.DataDir = storagePaths.Data
	const externalID = "2026-1217-1058-abcd"
	if err := meta.Put(sessmeta.Row{
		Session:    externalID,
		Label:      "Roami Demo",
		Parent:     "2026-1217-1000-root",
		CreatedBy:  "lifecycle",
		InitialCwd: root,
		ProjectID:  "proj-1",
		Backend:    string(sessionbackend.BackendAgentAPI),
	}); err != nil {
		t.Fatal(err)
	}
	_ = meta.SetAgentKind(externalID, "native")
	_ = meta.SetAgentSession(externalID, "internal-uuid-1")
	_ = meta.SetHome(externalID, root, root)

	var mu sync.Mutex
	steered := []string{}
	closed := false
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/native-sessions":
			list := []map[string]any{}
			if !closed {
				list = append(list, map[string]any{
					"nativeSessionId": "internal-uuid-1",
					"taskId":          "task-1",
					"title":           "Agent Internal Title",
					"directory":       root,
					"lifecycle":       "open",
					"taskState":       "succeeded",
					"revision":        3,
					"lastActivity":    1700000000,
					"createdAt":       "2026-12-16T00:00:00Z",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": list})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/native-sessions/internal-uuid-1":
			lc := "open"
			if closed {
				lc = "closed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"nativeSessionId": "internal-uuid-1",
				"taskId":          "task-1",
				"title":           "Agent Internal Title",
				"directory":       root,
				"lifecycle":       lc,
				"taskState":       "succeeded",
				"revision":        3,
			}})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/native-sessions/internal-uuid-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ok": true}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/native-sessions/internal-uuid-1/conversation":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"messages": []map[string]any{
					{"role": "user", "content": map[string]any{"text": "check status"}},
					{"role": "assistant", "content": map[string]any{"text": "all checks passed"}},
				},
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/task-1/steer":
			var body struct {
				Text     string `json:"text"`
				Revision int    `json:"revision"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			steered = append(steered, body.Text)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ok": true}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tasks/task-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"task":     map[string]any{"revision": 3},
				"attempts": []map[string]any{{"id": "run-1"}},
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/task-1/close-session":
			closed = true
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"state": "closed"}})
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	router := sessionbackend.NewRouter("", map[string]sessionbackend.SessionBackend{
		string(sessionbackend.BackendAgentAPI): agentapi.New(storagePaths.Home, storagePaths.Data),
	})

	// 1. ls --json reports external host ID, label, projectId, and parent (never duplicates as roami:internal-uuid-1).
	var out, errBuf bytes.Buffer
	if code := nativeCLIList(nil, router, storagePaths, []string{"--json"}, false, &out, &errBuf); code != 0 {
		t.Fatalf("ls failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"`+externalID+`"`) || !strings.Contains(out.String(), `"Roami Demo"`) || strings.Contains(out.String(), `"roami:internal-uuid-1"`) {
		t.Fatalf("unexpected ls output: %s", out.String())
	}

	// 2. resolve by unique host label resolves to externalID with agent-native identity.
	out.Reset()
	errBuf.Reset()
	if _, code := nativeCLIResolve(router, []string{"Roami Demo", "--strict", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("resolve failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"`+externalID+`"`) || !strings.Contains(out.String(), `"agent-native:internal-uuid-1"`) {
		t.Fatalf("unexpected resolve json: %s", out.String())
	}

	// 3. rename updates external sessmeta label.
	out.Reset()
	errBuf.Reset()
	if _, code := nativeCLIRename(router, storagePaths, []string{externalID, "Renamed Demo"}, &out, &errBuf); code != 0 {
		t.Fatalf("rename failed (%d): %s", code, errBuf.String())
	}
	if row, _ := meta.Get(externalID); row.Label != "Renamed Demo" {
		t.Fatalf("expected updated label in sessmeta, got %+v", row)
	}

	// 4. capture via externalID fetches agent-runtime conversation via AgentUUID.
	out.Reset()
	errBuf.Reset()
	if _, code := nativeCLICapture(router, []string{externalID, "--lines", "10"}, &out, &errBuf); code != 0 {
		t.Fatalf("capture failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "[user] check status") || !strings.Contains(out.String(), "[assistant] all checks passed") {
		t.Fatalf("unexpected capture output: %s", out.String())
	}

	// 5. send via externalID steers task via AgentUUID.
	out.Reset()
	errBuf.Reset()
	if _, code := nativeCLISend(router, []string{externalID, "please continue"}, &out, &errBuf); code != 0 {
		t.Fatalf("send failed (%d): %s", code, errBuf.String())
	}
	mu.Lock()
	gotSteered := append([]string(nil), steered...)
	mu.Unlock()
	if len(gotSteered) != 1 || gotSteered[0] != "please continue" {
		t.Fatalf("unexpected steered payloads: %v", gotSteered)
	}

	// 6. kill via externalID closes runtime task and marks sessmeta dead.
	out.Reset()
	errBuf.Reset()
	if _, code := nativeCLIKill(router, storagePaths, []string{externalID}, &out, &errBuf); code != 0 {
		t.Fatalf("kill failed (%d): %s", code, errBuf.String())
	}
	if row, _ := meta.Get(externalID); row.Status != "dead" {
		t.Fatalf("expected sessmeta status=dead after kill, got %+v", row)
	}
}
