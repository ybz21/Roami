package conversations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"

	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	sessionhost "github.com/ybz21/Roami/internal/session/host"
)

func TestProviderTranscriptIgnoresNewerSameDirectoryConversation(t *testing.T) {
	root := t.TempDir()
	a := "11111111-1111-4111-8111-111111111111"
	b := "22222222-2222-4222-8222-222222222222"
	for _, id := range []string{a, b} {
		file := filepath.Join(root, "rollout-"+id+".jsonl")
		if err := os.WriteFile(file, []byte(`{"type":"session_meta","payload":{"cwd":"/same-project"}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(root, "rollout-"+b+".jsonl")
	if err := os.Chtimes(other, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := providerTranscriptFile(root, "-"+a+".jsonl", false); got != filepath.Join(root, "rollout-"+a+".jsonl") {
		t.Fatalf("wrong provider: %q", got)
	}
	if got := providerTranscriptFile(root, "-missing.jsonl", false); got != "" {
		t.Fatalf("missing provider fell back: %q", got)
	}
	duplicate := filepath.Join(root, "duplicate")
	if err := os.Mkdir(duplicate, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(duplicate, "rollout-"+a+".jsonl"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := providerTranscriptFile(root, "-"+a+".jsonl", false); got != "" {
		t.Fatalf("ambiguous provider: %q", got)
	}
}
func TestClaudeProviderTranscriptMatchesExactFilename(t *testing.T) {
	root := t.TempDir()
	id := "11111111-1111-4111-8111-111111111111"
	if err := os.WriteFile(filepath.Join(root, id+".jsonl"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := providerTranscriptFile(root, id+".jsonl", true); got != filepath.Join(root, id+".jsonl") {
		t.Fatalf("wrong Claude file: %q", got)
	}
	if transcriptFileWithin(root, root+"-other/file.jsonl") || transcriptFileWithin(root, filepath.Join(root, "..", "foreign")) {
		t.Fatal("root escape accepted")
	}
}

func managedHistoryFixture(t *testing.T, executor string) (name, file, stateFile string, host *sessionhost.Host) {
	t.Helper()
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(root, ".codex"))
	name = "2026-1113-0900-abcd"
	provider := "11111111-1111-4111-8111-111111111111"
	host = sessionhost.NewHost(sessionhost.Config{HostID: "fixture-server", LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	ctx := context.Background()
	t.Cleanup(func() { host.Shutdown(ctx) })
	if _, err := host.Create(ctx, sessionbackend.CreateSpec{
		SessionID: name, Exe: "/bin/sh", Dir: root,
	}); err != nil {
		t.Fatal(err)
	}
	observed, err := host.Observe(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	pane, ok := observed.ProcessForPane(observed.ActivePaneID)
	if !ok || pane.ProcessID == "" {
		t.Fatalf("native fixture pane process: %+v", observed)
	}
	directory, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	pid := pane.PID
	token := strings.TrimPrefix(pane.ProcessID, "linux:"+strconv.Itoa(pid)+":")
	created := strconv.FormatInt(observed.CreatedAt.UnixNano(), 10)
	key := agentlifecycle.SessionResourceID(name, pane.ProcessID, created, observed.HostInstanceID, pane.PaneID)
	stateFile = filepath.Join(root, "agents", "session-lifecycle", key, "state.json")
	state, err := json.Marshal(map[string]any{
		"executor": executor, "state": "unknown",
		"binding": map[string]any{
			"name": name, "nativeProcessIdentity": pane.ProcessID, "created": created, "server": observed.HostInstanceID, "pane": pane.PaneID,
			"pid": pid, "directory": directory, "providerConversationId": provider,
			"hostProof": agentlifecycle.HostProof(), "directoryProof": agentlifecycle.DirectoryProof(directory),
			"processes": map[string]string{strconv.Itoa(pid): token},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(root, ".claude", "projects", "fixture", provider+".jsonl")
	if executor == "codex" {
		file = filepath.Join(root, ".codex", "sessions", "fixture", "rollout-"+provider+".jsonl")
	}
	for path, data := range map[string][]byte{
		stateFile: state,
		file:      []byte("{\"type\":\"assistant\",\"uuid\":\"existing-message\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"Existing history\"}]}}\n"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if id, managed, err := agentlifecycle.SessionTranscriptProvider(root, observed, executor); err != nil || !managed || id != provider {
		t.Fatalf("fixture binding: %q %v %v", id, managed, err)
	}
	return name, file, stateFile, host
}

func TestUnknownManagedClaudeHistoryStaysReadable(t *testing.T) {
	name, file, stateFile, host := managedHistoryFixture(t, "claude")
	state, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.GET("/sessions/:name/transcript", (&Handler{Sessions: testSessions{backend: host}}).ClaudeTranscript)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sessions/"+name+"/transcript?tail=200&boff=1", nil))
	var result struct {
		Data struct {
			File     string `json:"file"`
			Messages []cMsg `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || result.Data.File != file || len(result.Data.Messages) != 1 || result.Data.Messages[0].ID != "existing-message" {
		t.Fatalf("verified history was hidden: %d %s", w.Code, w.Body.String())
	}
	after, err := os.ReadFile(stateFile)
	if err != nil || string(after) != string(state) {
		t.Fatalf("history read changed execution state: %v", err)
	}
}

func TestManagedClaudeHistoryUsesConfiguredProfile(t *testing.T) {
	name, defaultFile, _, host := managedHistoryFixture(t, "claude")
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	dir := filepath.Join(config, "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, filepath.Base(defaultFile))
	if err := os.WriteFile(file, []byte(`{"type":"assistant","uuid":"isolated","message":{"content":[{"type":"text","text":"Configured profile"}]}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.GET("/sessions/:name/transcript", (&Handler{Sessions: testSessions{backend: host}}).ClaudeTranscript)
	path := "/sessions/" + name + "/transcript?boff=1"
	for _, suffix := range []string{"", "&file=" + file} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+suffix, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Configured profile") || strings.Contains(w.Body.String(), "Existing history") {
			t.Fatalf("wrong configured profile: %d %s", w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"&file="+defaultFile, nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("other profile accepted: %d", w.Code)
	}
}

func TestNativeTranscriptMarksFinalAssistantText(t *testing.T) {
	for _, tt := range []struct {
		name string
		msg  *cMsg
		want bool
	}{
		{"claude final", parseLine(`{"type":"assistant","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"Final"}]}}`), true},
		{"claude commentary", parseLine(`{"type":"assistant","message":{"stop_reason":"tool_use","content":[{"type":"text","text":"Interim"}]}}`), false},
		{"codex final", parseCodexItem(json.RawMessage(`{"type":"message","role":"assistant","phase":"final_answer","content":[{"text":"Final"}]}`), ""), true},
		{"codex commentary", parseCodexItem(json.RawMessage(`{"type":"message","role":"assistant","phase":"commentary","content":[{"text":"Interim"}]}`), ""), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.msg == nil || tt.msg.Final != tt.want {
				t.Fatalf("final marker mismatch: %+v", tt.msg)
			}
		})
	}
}
