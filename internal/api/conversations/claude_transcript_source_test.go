//go:build linux

package conversations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	"github.com/ybz21/Roami/internal/terminal"
)

func TestWrappedClaudeSessionsUseOnlyTheirOwnHistory(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude-profile"))
	write := func(path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	claude := filepath.Join(root, "bin", "claude")
	write(claude, "#!/bin/sh\nwhile read -r line; do :; done\n", 0700)
	codex := filepath.Join(root, "bin", "codex")
	write(codex, "#!/bin/sh\nwhile read -r line; do :; done\n", 0700)
	h := sessionhost.NewHost(sessionhost.Config{HostID: "history-host", LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { h.Shutdown(ctx) })
	states := map[string]sessionbackend.SessionState{}
	procs := map[string]AgentProcess{}
	for _, tc := range []struct{ name, exe, args string }{
		{"pid-evidence", claude, "--resume " + u2},
		{"resume-evidence", claude, "-r " + u2},
		{"ambiguous", claude, ""},
		{"missing-resume", claude, "-r 44444444-4444-4444-4444-444444444444"},
		{"codex-in-same-dir", codex, ""},
	} {
		if _, err := h.Create(ctx, sessionbackend.CreateSpec{SessionID: tc.name, Exe: "/bin/sh", Dir: root,
			Args: []string{"-c", `cd "$1" && "$2" ` + tc.args + `; wait`, "wrapper", root, tc.exe},
		}); err != nil {
			t.Fatal(err)
		}
		st, err := h.Observe(ctx, tc.name)
		if err != nil {
			t.Fatal(err)
		}
		states[tc.name] = st
		deadline := time.Now().Add(2 * time.Second)
		for {
			kind, pid := FindRunningAgent(st.PID)
			if kind != "" {
				if kind != filepath.Base(tc.exe) || pid == st.PID {
					t.Fatalf("wrapper selected instead of agent: %q pid=%d pane=%d", kind, pid, st.PID)
				}
				procs[tc.name] = AgentProcess{Kind: kind, Dir: root, Pid: pid}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("agent process for %s did not start", tc.name)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	files := map[string]string{}
	for i, id := range []string{u1, u2, u3} {
		files[id] = filepath.Join(projectDirFor(root), id+".jsonl")
		write(files[id], `{"type":"assistant","uuid":"history-`+strconv.Itoa(i+1)+`","message":{"content":[{"type":"text","text":"Member history"}]}}`+"\n", 0600)
	}
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex-profile"))
	rollout := filepath.Join(codexSessionsRoot(), "rollout-"+u1+".jsonl")
	write(rollout, `{"type":"session_meta","payload":{"cwd":`+strconv.Quote(root)+`}}`+"\n", 0600)
	if got := codexRollout(root, procs["codex-in-same-dir"].Pid, ""); got != rollout {
		t.Fatalf("Codex did not find its unique rollout alongside Claude: %s", got)
	}
	pid := procs["pid-evidence"].Pid
	procIdentity, err := terminal.UnixBackend{}.ProcessIdentity(pid)
	if err != nil {
		t.Fatal(err)
	}
	procStart := strings.TrimPrefix(procIdentity, "linux:"+strconv.Itoa(pid)+":")
	pidRecord := filepath.Join(claudeConfigDir(), "sessions", strconv.Itoa(pid)+".json")
	writePIDRecord := func(start string) {
		write(pidRecord, `{"pid":`+strconv.Itoa(pid)+`,"procStart":`+strconv.Quote(start)+`,"sessionId":`+strconv.Quote(u1)+`}`, 0600)
	}
	writePIDRecord(procStart)

	st := states["resume-evidence"]
	pane, _ := st.ProcessForPane(st.ActivePaneID)
	created := strconv.FormatInt(st.CreatedAt.UnixNano(), 10)
	key := agentlifecycle.SessionResourceID(st.SessionID, pane.ProcessID, created, st.HostInstanceID, pane.PaneID)
	stateFile := filepath.Join(root, "agents", "session-lifecycle", key, "state.json")
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	writeBinding := func(provider, hostProof string) {
		raw, err := json.Marshal(map[string]any{"executor": "claude", "state": "unknown", "binding": map[string]any{
			"name": st.SessionID, "nativeProcessIdentity": pane.ProcessID, "created": created, "server": st.HostInstanceID, "pane": pane.PaneID,
			"pid": pane.PID, "directory": dir, "providerConversationId": provider, "hostProof": hostProof,
			"directoryProof": agentlifecycle.DirectoryProof(dir), "processes": map[int]string{pane.PID: strings.TrimPrefix(pane.ProcessID, "linux:"+strconv.Itoa(pane.PID)+":")},
		}})
		if err != nil {
			t.Fatal(err)
		}
		write(stateFile, string(raw), 0600)
	}
	writeBinding("", agentlifecycle.HostProof())

	api := &Handler{Sessions: testSessions{backend: h}}
	r := gin.New()
	r.GET("/sessions/:name/transcript", api.ClaudeTranscript)
	r.GET("/sessions/:name/claude", api.ClaudeStatus)
	get := func(name, endpoint string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sessions/"+name+"/"+endpoint, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
		return w
	}
	assertHistory := func(name, id, message string) int64 {
		t.Helper()
		var result struct {
			Data struct {
				File       string `json:"file"`
				Messages   []cMsg `json:"messages"`
				NextOffset int64  `json:"nextOffset"`
			} `json:"data"`
		}
		// A stale/foreign hint must never decide which member's content is read.
		hint := files[u3]
		if id == u3 {
			hint = files[u2]
		}
		w := get(name, "transcript?file="+url.QueryEscape(hint)+"&offset=1&boff=1")
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Data.File != files[id] || message == "" && len(result.Data.Messages) != 0 ||
			message != "" && (len(result.Data.Messages) != 1 || result.Data.Messages[0].ID != message) {
			t.Fatalf("%s: %s", name, w.Body.String())
		}
		return result.Data.NextOffset
	}
	offset := assertHistory("pid-evidence", u1, "history-1")
	assertHistory("resume-evidence", u2, "history-2")
	assertHistory("ambiguous", "", "")
	assertHistory("missing-resume", "", "")
	if w := get("pid-evidence", "claude"); !strings.Contains(w.Body.String(), files[u1]) || !strings.Contains(w.Body.String(), `"running":true`) {
		t.Fatalf("status disagrees with history: %s", w.Body.String())
	}
	f, err := os.OpenFile(files[u1], os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"assistant","uuid":"incremental","message":{"content":[{"type":"text","text":"Next result"}]}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if w := get("pid-evidence", "transcript?file="+url.QueryEscape(files[u1])+"&offset="+strconv.FormatInt(offset, 10)+"&boff=1"); !strings.Contains(w.Body.String(), "incremental") || strings.Contains(w.Body.String(), "history-1") {
		t.Fatalf("incremental output: %s", w.Body.String())
	}
	writeBinding(u3, "foreign-host")
	assertHistory("resume-evidence", u2, "history-2")
	writeBinding(u3, agentlifecycle.HostProof())
	assertHistory("resume-evidence", u3, "history-3")

	got := map[string]string{}
	observe := func(name string) (sessionbackend.SessionState, bool) { st, ok := states[name]; return st, ok }
	NewLinker().Reconcile(procs, observe, func(name, id, _ string) { got[name] = id })
	if got["pid-evidence"] != u1 || got["resume-evidence"] != u3 || got["ambiguous"] != "" {
		t.Fatalf("linker priority or isolation mismatch: %v", got)
	}
	writePIDRecord("stale-start-token")
	assertHistory("pid-evidence", u2, "history-2")
}
