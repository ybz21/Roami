//go:build linux

package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal"
	tmuxrt "github.com/ybz21/Roami/internal/terminal/tmux"
)

type manualAgySessions struct {
	state sessionbackend.SessionState
	panes []Pane
}

func (manualAgySessions) SessionTarget(c *gin.Context) string { return c.Param("name") }
func (s manualAgySessions) NativeSession(_ context.Context, name string) (sessionbackend.SessionState, bool) {
	if name != s.state.SessionID {
		return sessionbackend.SessionState{}, false
	}
	return s.state, true
}
func (s manualAgySessions) ListNativeSummaries(context.Context) []sessionbackend.SessionSummary {
	return []sessionbackend.SessionSummary{{
		ID:             s.state.SessionID,
		HostInstanceID: s.state.HostInstanceID,
		Status:         s.state.Status,
	}}
}
func (s manualAgySessions) NativeAgentPanes(context.Context, []sessionbackend.SessionSummary) []Pane {
	return s.panes
}
func (manualAgySessions) CaptureAgentScreen(context.Context, string, int, bool) string { return "" }

func spawnManualAgyProcess(t *testing.T, workDir, lockPath string, extraArgs ...string) *exec.Cmd {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	py := `import fcntl, os, sys
lock = os.environ.get("TEST_LOCK", "")
f = None
if lock:
    f = open(lock, "a+b")
    fcntl.flock(f.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
open(os.environ["TEST_READY"], "w").write("ok")
sys.stdin.read(1)
`
	// bash `exec -a agy python3 ...` sets /proc/<pid>/cmdline argv[0] to "agy".
	args := append([]string{"-c", `exec -a agy python3 -c "$TEST_PY" "$@"`, "sh"}, extraArgs...)
	cmd := exec.Command("bash", args...)
	cmd.Dir = workDir
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = pr
	cmd.Env = append(os.Environ(),
		"TEST_PY="+py,
		"TEST_LOCK="+lockPath,
		"TEST_READY="+ready,
	)
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		t.Fatal(err)
	}
	_ = pr.Close()
	t.Cleanup(func() {
		_ = pw.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			return cmd
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("manual agy test process did not become ready")
	return nil
}

func setupManualAgyHome(t *testing.T, convID, transcriptLine string) (string, string) {
	t.Helper()
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	presenceDir := filepath.Join(home, ".gemini", "antigravity-cli", "presence")
	logsDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", convID, ".system_generated", "logs")
	for _, dir := range []string{
		filepath.Join(home, ".gemini"),
		filepath.Join(home, ".gemini", "antigravity-cli"),
		presenceDir,
		filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		filepath.Join(home, ".gemini", "antigravity-cli", "brain", convID),
		filepath.Join(home, ".gemini", "antigravity-cli", "brain", convID, ".system_generated"),
		logsDir,
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	transcript := filepath.Join(logsDir, "transcript.jsonl")
	if err := os.WriteFile(transcript, []byte(transcriptLine), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(transcript, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return home, transcript
}

func TestManualAntigravitySessionAgentsTranscriptAndActivity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const convID = "99999999-9999-4999-8999-999999999999"
	msgTime := time.Now().UTC().Add(-30 * time.Second).Truncate(time.Second)
	transcriptBody := fmt.Sprintf(
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":%q,"content":"<USER_REQUEST>\nHello manual agy\n</USER_REQUEST>"}`+"\n"+
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"content":"Unified view works."}`+"\n",
		msgTime.Add(-time.Second).Format(time.RFC3339Nano),
		msgTime.Format(time.RFC3339Nano),
	)
	home, transcript := setupManualAgyHome(t, convID, transcriptBody)
	lockPath := filepath.Join(home, ".gemini", "antigravity-cli", "presence", convID+".lock")
	if err := os.WriteFile(lockPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	cmd := spawnManualAgyProcess(t, workDir, lockPath)
	pid := cmd.Process.Pid
	procIdentity, err := (terminal.UnixBackend{}).ProcessIdentity(pid)
	if err != nil {
		t.Fatal(err)
	}

	const sessName = "manual-agy-session"
	const hostID = "host-manual-1"
	state := sessionbackend.SessionState{
		SessionID:      sessName,
		Backend:        sessionbackend.BackendNative,
		HostInstanceID: hostID,
		Status:         sessionbackend.StatusAlive,
		ActivePaneID:   "%1",
		PID:            pid,
		Cwd:            workDir,
		CreatedAt:      time.Now().Add(-time.Minute),
		PaneProcesses: []sessionbackend.PaneProcess{{
			PaneID:    "%1",
			PID:       pid,
			ProcessID: procIdentity,
		}},
	}
	panes := []Pane{{
		Session:  sessName,
		Identity: NativeIdentity(hostID, sessName),
		// NativeAgentPanes populates Pane.ID with the session ID when Summary.PID != 0.
		ID:     sessName,
		PID:    pid,
		Active: true,
		Dir:    workDir,
		Agent:  AgentProcess{Kind: "antigravity", Dir: workDir, Pid: pid},
	}}

	// Notice Handler.Lifecycle is intentionally nil: manual agy must still bind without relay!
	h := &Handler{Sessions: manualAgySessions{state: state, panes: panes}}
	router := gin.New()
	router.GET("/sessions/agents", h.SessionAgents)
	router.GET("/sessions/:name/antigravity-transcript", h.AntigravityTranscript)

	// 1. GET /sessions/agents exposes kind=antigravity and antigravityChat[name]=procIdentity.
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/agents", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/agents status = %d: %s", rec.Code, rec.Body.String())
	}
	var agentsResp struct {
		Data            map[string]string `json:"data"`
		AntigravityChat map[string]string `json:"antigravityChat"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &agentsResp); err != nil {
		t.Fatal(err)
	}
	if agentsResp.Data[sessName] != "antigravity" || agentsResp.AntigravityChat[sessName] != procIdentity {
		t.Fatalf("unexpected /sessions/agents response: %+v (want %q)", agentsResp, procIdentity)
	}

	// 2. GET /sessions/:name/antigravity-transcript renders messages using the returned binding token.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+sessName+"/antigravity-transcript?binding="+procIdentity, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET transcript status = %d: %s", rec.Code, rec.Body.String())
	}
	var txResp struct {
		Data struct {
			File         string `json:"file"`
			Conversation string `json:"conversation"`
			Messages     []cMsg `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &txResp); err != nil {
		t.Fatal(err)
	}
	if txResp.Data.File == "" || txResp.Data.Conversation == "" || len(txResp.Data.Messages) != 2 {
		t.Fatalf("unexpected transcript data: %+v", txResp.Data)
	}
	if txResp.Data.Messages[0].Blocks[0].Text != "Hello manual agy" || txResp.Data.Messages[1].Blocks[0].Text != "Unified view works." {
		t.Fatalf("unexpected messages: %+v", txResp.Data.Messages)
	}

	// 3. ActivityTranscripts.Sample tracks confirmed activity even with empty antigravityLockDir.
	samplePanes := append([]Pane(nil), panes...)
	var acts ActivityTranscripts
	acts.Sample(samplePanes, time.Now(), func(string, string) (string, bool) { return "", false }, "", func(name string) (sessionbackend.SessionState, bool) {
		return h.Sessions.NativeSession(context.Background(), name)
	})
	if samplePanes[0].ConfirmedAt != msgTime.Unix() {
		t.Fatalf("ConfirmedAt = %d, want %d", samplePanes[0].ConfirmedAt, msgTime.Unix())
	}

	// 4. Security red line: group-writable transcript.jsonl is still rejected with 403.
	if err := os.Chmod(transcript, 0664); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+sessName+"/antigravity-transcript?binding="+procIdentity, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("group-writable transcript status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
}

func TestManualAntigravityMetadataBindingViaSessmeta(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const convID = "77777777-7777-4777-8777-777777777777"
	transcriptBody := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","content":"From sessmeta."}` + "\n"
	_, _ = setupManualAgyHome(t, convID, transcriptBody)
	rt := tmuxrt.NewReadOnly()

	workDir := t.TempDir()
	// Manual agy with NO presence lock and NO --resume: bound via verified sessmeta.
	cmd := spawnManualAgyProcess(t, workDir, "")
	pid := cmd.Process.Pid
	procIdentity, err := (terminal.UnixBackend{}).ProcessIdentity(pid)
	if err != nil {
		t.Fatal(err)
	}

	const sessName = "meta-agy-session"
	const hostID = "host-meta-1"
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.Put(sessmeta.Row{
		Session:        sessName,
		Status:         "alive",
		Backend:        string(sessionbackend.BackendNative),
		HostInstanceID: hostID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetAgentKind(sessName, "antigravity"); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetAgentSession(sessName, convID); err != nil {
		t.Fatal(err)
	}

	state := sessionbackend.SessionState{
		SessionID:      sessName,
		Backend:        sessionbackend.BackendNative,
		HostInstanceID: hostID,
		Status:         sessionbackend.StatusAlive,
		ActivePaneID:   "%1",
		PID:            pid,
		Cwd:            workDir,
		CreatedAt:      time.Now().Add(-time.Minute),
		PaneProcesses: []sessionbackend.PaneProcess{{
			PaneID:    "%1",
			PID:       pid,
			ProcessID: procIdentity,
		}},
	}
	panes := []Pane{{
		Session:  sessName,
		Identity: NativeIdentity(hostID, sessName),
		// NativeAgentPanes populates Pane.ID with the session ID when Summary.PID != 0.
		ID:     sessName,
		PID:    pid,
		Active: true,
		Dir:    workDir,
		Agent:  AgentProcess{Kind: "antigravity", Dir: workDir, Pid: pid},
	}}

	h := &Handler{Sessions: manualAgySessions{state: state, panes: panes}}
	router := gin.New()
	router.GET("/sessions/:name/antigravity-transcript", h.AntigravityTranscript)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+sessName+"/antigravity-transcript?binding="+procIdentity, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var txResp struct {
		Data struct {
			Messages []cMsg `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &txResp); err != nil {
		t.Fatal(err)
	}
	if len(txResp.Data.Messages) != 1 || txResp.Data.Messages[0].Blocks[0].Text != "From sessmeta." {
		t.Fatalf("unexpected messages: %+v", txResp.Data.Messages)
	}
}
