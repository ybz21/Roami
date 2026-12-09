package conversations

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent/mcode"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func TestMCodeChatCapabilityTracksAttributableInteractiveProcess(t *testing.T) {
	profile, work := t.TempDir(), t.TempDir()
	if err := os.Chmod(profile, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(profile, "v2/sqlite/runtime-state.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	const id = "mvs_021813f393244ed09bfa34fc8eeac235"
	const turn = "turn_roundone_input"
	history := "2026/12/10/01-01-01-001-session_" + base64.RawURLEncoding.EncodeToString([]byte(id))
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	sqlExec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	sqlExec(`CREATE TABLE local_runtime_sessions(session_id TEXT,workspace_dir TEXT,status TEXT,history_relative_dir TEXT,
		created_at_ms INTEGER,updated_at_ms INTEGER,parent_session_id TEXT,session_kind TEXT,archived INTEGER)`)
	sqlExec(`CREATE TABLE local_runtime_turn_ingress(session_id TEXT,turn_id TEXT,accepted_at_ms INTEGER,input_metadata_json TEXT)`)
	sqlExec(`CREATE TABLE local_runtime_message_rows(id INTEGER,session_id TEXT,turn_id TEXT,role TEXT,
		data_json TEXT,msg_id TEXT,created_at_ms INTEGER)`)
	sqlExec(`INSERT INTO local_runtime_sessions VALUES(?,?,'idle',?,1,2,NULL,'conversation',0)`, id, work, history)
	stamp := time.Now().Add(-time.Second).UnixMilli()
	sqlExec(`INSERT INTO local_runtime_message_rows VALUES(1,?,?,'assistant','{"msg_content":"MCode reply","finish_reason":"stop"}','message_1',?)`, id, turn, stamp)

	spawn := func(raw bool) (*exec.Cmd, sessionbackend.PaneProcess) {
		t.Helper()
		script := "exec 9< \"$1\"; exec -a minimax-code /bin/sleep 60"
		if raw {
			script = "stty raw -echo; " + script
		}
		cmd := exec.Command("/bin/bash", "-c", script, "fixture", path)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), mcode.DataDirEnv+"="+profile)
		terminal, err := pty.Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { terminal.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
		pid := cmd.Process.Pid
		for deadline := time.Now().Add(5 * time.Second); !mcode.LiveStore(pid, profile) || mcode.InteractiveProcess(pid) != raw; {
			if time.Now().After(deadline) {
				t.Fatalf("did not observe fake MCode with raw=%t", raw)
			}
			time.Sleep(15 * time.Millisecond)
		}
		return cmd, sessionbackend.PaneProcess{PaneID: "p-1", PID: pid, ProcessID: fmt.Sprintf("linux:%d:%s", pid, mcode.StartToken(pid))}
	}
	_, pane := spawn(true)
	const name = "manual-mcode-session"
	const host = "native-host"
	state := sessionbackend.SessionState{
		SessionID: name, HostInstanceID: host, Status: sessionbackend.StatusAlive, Backend: sessionbackend.BackendNative,
		ActivePaneID: pane.PaneID, PaneProcesses: []sessionbackend.PaneProcess{pane}, PID: pane.PID, Cwd: work, CreatedAt: time.Now(),
	}
	list := []Pane{{Session: name, Identity: NativeIdentity(host, name), ID: pane.PaneID, PID: pane.PID, Dir: work, Active: true,
		Agent: AgentProcess{Kind: "mcode", Dir: work, Pid: pane.PID}}}
	handler := &Handler{}
	router := gin.New()
	router.GET("/sessions/agents", handler.SessionAgents)
	router.GET("/sessions/:name/mcode-transcript", handler.MCodeTranscript)
	get := func(path string, into any) {
		t.Helper()
		handler.Sessions = manualAgySessions{state: state, panes: list}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if err := json.Unmarshal(response.Body.Bytes(), into); response.Code != http.StatusOK || err != nil {
			t.Fatalf("GET %s: %s, %v", path, response.Body, err)
		}
	}
	assertCapability := func(available bool) {
		t.Helper()
		var agents struct{ Data, MCodeChat map[string]string }
		get("/sessions/agents", &agents)
		if agents.Data[name] != "mcode" || (agents.MCodeChat[name] != "") != available {
			t.Fatalf("capability=%+v, want %t", agents, available)
		}
		var transcript struct {
			Data struct {
				File     string
				Messages []cMsg
			}
		}
		get("/sessions/"+name+"/mcode-transcript", &transcript)
		if (transcript.Data.File == id && len(transcript.Data.Messages) == 1) != available {
			t.Fatalf("transcript=%+v, want %t", transcript, available)
		}
	}
	assertCapability(false)
	recordOwner := func(pid int) {
		t.Helper()
		record := fmt.Sprintf(`{"pluginHookSession":{"ownership":{"claimId":"turn-lease:%d:fixture"}}}`, pid)
		sqlExec(`DELETE FROM local_runtime_turn_ingress`)
		sqlExec(`INSERT INTO local_runtime_turn_ingress VALUES(?,?,?,?)`, id, turn, time.Now().UnixMilli()+1000, record)
	}
	recordOwner(pane.PID)
	assertCapability(true)
	observe := func(string) (sessionbackend.SessionState, bool) { return state, true }
	var previous ActivityTranscripts
	previous.Sample(list, time.Now(), nil, "", observe)
	if list[0].ConfirmedAt != stamp/1000 {
		t.Fatalf("activity did not use the chat binding: %+v", list[0])
	}

	_, replacement := spawn(false)
	recordOwner(replacement.PID)
	state.PaneProcesses[0], state.PID = replacement, replacement.PID
	list[0].PID, list[0].Agent.Pid = replacement.PID, replacement.PID
	assertCapability(false)
	previous.Sample(list, time.Now(), nil, "", observe)
	if list[0].ConfirmedAt != 0 {
		t.Fatalf("headless exec acquired transcript activity: %+v", list[0])
	}
}
