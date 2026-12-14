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
	"strconv"
	"strings"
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

func spawnManualAgyProcess(t *testing.T, workDir string, lockPaths []string, extraArgs ...string) *exec.Cmd {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	py := `import fcntl, os, sys
locks = [p for p in os.environ.get("TEST_LOCKS", "").split(",") if p]
held = []
for lock in locks:
    f = open(lock, "a+b")
    fcntl.flock(f.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
    held.append(f)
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
	lockEnv := ""
	for i, p := range lockPaths {
		if i > 0 {
			lockEnv += ","
		}
		lockEnv += p
	}
	cmd.Env = append(os.Environ(),
		"TEST_PY="+py,
		"TEST_LOCKS="+lockEnv,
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
	cmd := spawnManualAgyProcess(t, workDir, []string{lockPath})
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

	// Handler.Lifecycle is nil: manual agy binds cleanly via live presence lock without relay.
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
			NextOffset   int64  `json:"nextOffset"`
			Replace      bool   `json:"replace"`
			Append       bool   `json:"append"`
			Messages     []cMsg `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &txResp); err != nil {
		t.Fatal(err)
	}
	if txResp.Data.File == "" || txResp.Data.Conversation == "" || len(txResp.Data.Messages) != 2 || !txResp.Data.Replace {
		t.Fatalf("unexpected transcript data: %+v", txResp.Data)
	}
	if txResp.Data.Messages[0].Blocks[0].Text != "Hello manual agy" || txResp.Data.Messages[1].Blocks[0].Text != "Unified view works." {
		t.Fatalf("unexpected messages: %+v", txResp.Data.Messages)
	}

	// 2b. Pure append streams only the newly appended delta (append=true, replace=false),
	// and earlier-page pagination using the previous verified token still succeeds.
	firstFile := txResp.Data.File
	firstOffset := txResp.Data.NextOffset
	secondMsgOffset := txResp.Data.Messages[1].ID
	appendedLine := `{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + msgTime.Format(time.RFC3339) + `","content":"Streamed delta."}` + "\n"
	fAppend, err := os.OpenFile(transcript, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fAppend.WriteString(appendedLine); err != nil {
		_ = fAppend.Close()
		t.Fatal(err)
	}
	if err := fAppend.Close(); err != nil {
		t.Fatal(err)
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/sessions/"+sessName+"/antigravity-transcript?binding="+procIdentity+"&offset="+strconv.FormatInt(firstOffset, 10)+"&file="+firstFile, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET append transcript status = %d: %s", rec.Code, rec.Body.String())
	}
	var appendResp struct {
		Data struct {
			File       string `json:"file"`
			NextOffset int64  `json:"nextOffset"`
			Replace    bool   `json:"replace"`
			Append     bool   `json:"append"`
			Messages   []cMsg `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &appendResp); err != nil {
		t.Fatal(err)
	}
	if !appendResp.Data.Append || appendResp.Data.Replace || len(appendResp.Data.Messages) != 1 || appendResp.Data.Messages[0].Blocks[0].Text != "Streamed delta." {
		t.Fatalf("expected incremental append delta, got %+v", appendResp.Data)
	}
	if appendResp.Data.NextOffset <= firstOffset || appendResp.Data.File == firstFile {
		t.Fatalf("append did not advance cursor/file: offset=%d->%d file=%q->%q", firstOffset, appendResp.Data.NextOffset, firstFile, appendResp.Data.File)
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/sessions/"+sessName+"/antigravity-transcript?binding="+procIdentity+"&before="+secondMsgOffset+"&tail=10&file="+firstFile, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET before transcript status = %d: %s", rec.Code, rec.Body.String())
	}
	var beforeResp struct {
		Data struct {
			File     string `json:"file"`
			Messages []cMsg `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &beforeResp); err != nil {
		t.Fatal(err)
	}
	if beforeResp.Data.File != firstFile || len(beforeResp.Data.Messages) != 1 || beforeResp.Data.Messages[0].Blocks[0].Text != "Hello manual agy" {
		t.Fatalf("expected before pagination to succeed across pure append, got %+v", beforeResp.Data)
	}

	// 2c. In-place rewrite of earlier bytes invalidates prefix hash and falls back to replace=true.
	rewritten := strings.Replace(transcriptBody, "Hello manual agy", "Rewritten prompt", 1) + appendedLine
	if err := os.WriteFile(transcript, []byte(rewritten), 0600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/sessions/"+sessName+"/antigravity-transcript?binding="+procIdentity+"&offset="+strconv.FormatInt(appendResp.Data.NextOffset, 10)+"&file="+appendResp.Data.File, nil))
	var rewriteResp struct {
		Data struct {
			Replace  bool   `json:"replace"`
			Append   bool   `json:"append"`
			Messages []cMsg `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rewriteResp); err != nil {
		t.Fatal(err)
	}
	if !rewriteResp.Data.Replace || rewriteResp.Data.Append || len(rewriteResp.Data.Messages) != 3 || rewriteResp.Data.Messages[0].Blocks[0].Text != "Rewritten prompt" {
		t.Fatalf("expected rewrite to trigger full replace, got %+v", rewriteResp.Data)
	}

	// 3. ActivityTranscripts.Sample tracks confirmed activity with mandatory observer.
	samplePanes := append([]Pane(nil), panes...)
	var acts ActivityTranscripts
	acts.Sample(samplePanes, time.Now(), func(string, string) (string, bool) { return "", false }, "", func(name string) (sessionbackend.SessionState, bool) {
		return h.Sessions.NativeSession(context.Background(), name)
	})
	if samplePanes[0].ConfirmedAt != msgTime.Unix() {
		t.Fatalf("ConfirmedAt = %d, want %d", samplePanes[0].ConfirmedAt, msgTime.Unix())
	}

	// 4. ActivityTranscripts.Sample skips nil observer and non-native pane identities.
	nilObserverPanes := append([]Pane(nil), panes...)
	acts.Sample(nilObserverPanes, time.Now(), func(string, string) (string, bool) { return "", false }, "", nil)
	if nilObserverPanes[0].ConfirmedAt != 0 {
		t.Fatalf("nil observer must skip antigravity activity, got %d", nilObserverPanes[0].ConfirmedAt)
	}
	nonNativePanes := append([]Pane(nil), panes...)
	nonNativePanes[0].Identity = "$1:42"
	acts.Sample(nonNativePanes, time.Now(), func(string, string) (string, bool) { return "", false }, "", func(name string) (sessionbackend.SessionState, bool) {
		return h.Sessions.NativeSession(context.Background(), name)
	})
	if nonNativePanes[0].ConfirmedAt != 0 {
		t.Fatalf("non-native identity must skip antigravity activity, got %d", nonNativePanes[0].ConfirmedAt)
	}

	// 5. Security red line: group-writable transcript.jsonl is rejected with 403.
	if err := os.Chmod(transcript, 0664); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+sessName+"/antigravity-transcript?binding="+procIdentity, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("group-writable transcript status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
}

func TestManualAntigravityIgnoresStaleSessmetaAndOmitsUnboundOrAmbiguousChat(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const staleConvID = "77777777-7777-4777-8777-777777777777"
	const secondConvID = "88888888-8888-4888-8888-888888888888"
	transcriptBody := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","content":"Old stale session."}` + "\n"
	home, _ := setupManualAgyHome(t, staleConvID, transcriptBody)
	rt := tmuxrt.NewReadOnly()

	workDir := t.TempDir()
	const sessName = "stale-meta-agy-session"
	const hostID = "host-meta-1"

	// Record a write-once sessmeta UUID from an earlier agy run in the same session.
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.Put(sessmeta.Row{
		Session:        sessName,
		Status:         "live",
		Backend:        string(sessionbackend.BackendNative),
		HostInstanceID: hostID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetAgentKind(sessName, "antigravity"); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetAgentSession(sessName, staleConvID); err != nil {
		t.Fatal(err)
	}

	assertUnbound := func(t *testing.T, cmd *exec.Cmd) {
		t.Helper()
		pid := cmd.Process.Pid
		procIdentity, err := (terminal.UnixBackend{}).ProcessIdentity(pid)
		if err != nil {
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
			ID:       sessName,
			PID:      pid,
			Active:   true,
			Dir:      workDir,
			Agent:    AgentProcess{Kind: "antigravity", Dir: workDir, Pid: pid},
		}}
		h := &Handler{Sessions: manualAgySessions{state: state, panes: panes}}
		router := gin.New()
		router.GET("/sessions/agents", h.SessionAgents)
		router.GET("/sessions/:name/antigravity-transcript", h.AntigravityTranscript)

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
		if agentsResp.Data[sessName] != "antigravity" {
			t.Fatalf("expected kind=antigravity, got %+v", agentsResp.Data)
		}
		if got := agentsResp.AntigravityChat[sessName]; got != "" {
			t.Fatalf("expected antigravityChat[%s] to be omitted, got %q", sessName, got)
		}

		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+sessName+"/antigravity-transcript?binding="+procIdentity, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET transcript status = %d: %s", rec.Code, rec.Body.String())
		}
		var txResp struct {
			Data struct {
				File     string `json:"file"`
				Messages []cMsg `json:"messages"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &txResp); err != nil {
			t.Fatal(err)
		}
		if txResp.Data.File != "" || len(txResp.Data.Messages) != 0 {
			t.Fatalf("expected empty transcript for unbound/ambiguous agy, got %+v", txResp.Data)
		}
	}

	// 1. Fresh bare agy (no FD/resume/relay) must NOT bind stale write-once sessmeta UUID.
	t.Run("fresh bare agy ignores stale sessmeta", func(t *testing.T) {
		cmd := spawnManualAgyProcess(t, workDir, nil)
		assertUnbound(t, cmd)
	})

	// 2. Ambiguous agy holding TWO presence locks must omit antigravityChat and return empty transcript.
	t.Run("ambiguous dual-lock agy fails closed", func(t *testing.T) {
		lock1 := filepath.Join(home, ".gemini", "antigravity-cli", "presence", staleConvID+".lock")
		lock2 := filepath.Join(home, ".gemini", "antigravity-cli", "presence", secondConvID+".lock")
		if err := os.WriteFile(lock1, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lock2, nil, 0600); err != nil {
			t.Fatal(err)
		}
		cmd := spawnManualAgyProcess(t, workDir, []string{lock1, lock2})
		assertUnbound(t, cmd)
	})
}
