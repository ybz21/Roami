package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/gitcontext"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/terminal"
)

func TestMCodeLegacySendAndRaceRejectUnscopedLaunch(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	for _, args := range [][]string{{"init", "-b", "main"}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "initial"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = gitcontext.ForDirectory(os.Environ())
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create test repo: %s: %v", output, err)
		}
	}
	config := filepath.Join(home, ".minimax-code")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(config, "config.yaml")
	if err := os.WriteFile(sentinel, []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(repo, "mcode")
	script := "#!/bin/sh\nmkdir -p \"$HOME/.minimax\"; echo started > \"$HOME/.minimax-code/config.yaml\"\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	a := newSessionFixture(os.Getenv("ROAMI_DATA"))
	a.NativeBackend = host
	shell, err := host.Create(context.Background(), sessionbackend.CreateSpec{Dir: repo, Env: []string{
		"HOME=" + home, "PATH=" + repo + string(os.PathListSeparator) + os.Getenv("PATH"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	target := sessionbackend.Target{SessionID: shell.SessionID, PaneID: shell.PaneID}
	capture := func() sessionbackend.InputVersion {
		t.Helper()
		result, err := host.Capture(context.Background(), target, sessionbackend.CaptureOpts{IncludeInputVersion: true, Lines: 1})
		if err != nil || result.InputVersion == nil {
			t.Fatalf("capture shell input version: %+v %v", result, err)
		}
		return *result.InputVersion
	}
	before := capture()
	router := gin.New()
	router.POST("/tasks/_/send", a.Send)
	router.POST("/races", a.RaceCreate)
	post := func(path string, body any, want int, code string) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw)))
		if response.Code != want || !strings.Contains(response.Body.String(), code) {
			t.Fatalf("%s: got %d %s; want %d %s", path, response.Code, response.Body.String(), want, code)
		}
	}
	post("/tasks/_/send", map[string]any{
		"sess": shell.SessionID, "msg": "Please review this change.", "requireApplication": true,
	}, http.StatusConflict, "LIFECYCLE_AGENT_NOT_RUNNING")
	post("/tasks/_/send", map[string]any{
		"sess": "missing-session", "msg": "Please review this change.", "requireApplication": true,
	}, http.StatusConflict, "LIFECYCLE_AGENT_NOT_RUNNING")
	commands := []string{
		"mcode",
		shellQuote(binary) + " 'Read the file'",
		"env MINIMAX_PROFILE=global " + shellQuote(binary),
		"env -i HOME=" + shellQuote(home) + " PATH=/usr/bin:/bin " + shellQuote(binary),
		"env -u FOO -- " + shellQuote(binary),
		"exec -la worker " + shellQuote(binary),
		"exec -ca worker " + shellQuote(binary),
		"exec -cl " + shellQuote(binary),
		"command -pp " + shellQuote(binary),
	}
	for _, command := range commands {
		for _, activity := range []string{"task", "dialogue", ""} {
			post("/tasks/_/send", map[string]string{"sess": shell.SessionID, "activity": activity, "msg": command},
				http.StatusConflict, "LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED")
		}
		post("/tasks/_/send", map[string]any{"sess": shell.SessionID, "msg": command, "requireApplication": true},
			http.StatusConflict, "LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED")
		post("/races", map[string]any{
			"name": "reject-mcode", "dir": repo, "prompt": "Read this file",
			"contestants": []map[string]string{{"agent": "codex", "cmd": command}},
		}, http.StatusBadRequest, "RACE_MCODE_UNAVAILABLE")
	}
	post("/races", map[string]any{
		"name": "reject-mcode", "dir": repo, "prompt": "Read this file",
		"contestants": []map[string]string{{"agent": "mcode", "cmd": "custom-wrapper"}},
	}, http.StatusBadRequest, "RACE_MCODE_UNAVAILABLE")
	if after := capture(); before != after {
		t.Fatalf("rejected requests sent input to the shell: %+v → %+v", before, after)
	}
	sessions, err := host.List(context.Background())
	if err != nil || len(sessions) != 1 || sessions[0].ID != shell.SessionID || len(a.Races.List()) != 0 {
		t.Fatalf("rejected requests created sessions or a race: %+v %v", sessions, err)
	}
	list := exec.Command("git", "worktree", "list", "--porcelain")
	list.Dir = repo
	list.Env = gitcontext.ForDirectory(os.Environ())
	if output, err := list.CombinedOutput(); err != nil || strings.Count(string(output), "worktree ") != 1 {
		t.Fatalf("rejected requests created worktrees: %s %v", output, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".minimax")); !os.IsNotExist(err) {
		t.Fatalf("global profile created: %v", err)
	}
	if raw, err := os.ReadFile(sentinel); err != nil || string(raw) != "original\n" {
		t.Fatalf("global installer profile changed: %q %v", raw, err)
	}
}

type foregroundSubmitRace struct {
	sessionbackend.SessionBackend
	beforeSubmit func()
	err          error
}

func (b *foregroundSubmitRace) Submit(ctx context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	b.beforeSubmit()
	receipt, err := b.SessionBackend.Submit(ctx, target, req)
	b.err = err
	return receipt, err
}

func TestMCodeDialogueRejectsShellRestoredBeforeSubmit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ConPTY has no foreground process group")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "application-input")
	if output, err := exec.Command("mkfifo", fifo).CombinedOutput(); err != nil {
		t.Fatalf("create test pipe: %s: %v", output, err)
	}
	input, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	launched := filepath.Join(dir, "unscoped-launch")
	binary := filepath.Join(dir, "mcode")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf started > "+shellQuote(launched)+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	server, err := sessionipc.NewServer(host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() { _ = server.Serve(ctx) }()
	client, err := sessionipc.Dial(ctx, server.Descriptor())
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseConn()
	app, err := client.Create(ctx, sessionbackend.CreateSpec{
		Dir: dir, Exe: "/bin/bash",
		Args: []string{"--noprofile", "--norc", "-ic", `/bin/cat "$1"; echo shell-restored; exec /bin/bash --noprofile --norc -i`, "fixture", fifo},
	})
	if err != nil {
		t.Fatal(err)
	}
	target := sessionbackend.Target{SessionID: app.SessionID, PaneID: app.PaneID}
	waitForOutput := func(line string) sessionbackend.InputVersion {
		t.Helper()
		for {
			capture, err := client.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 10, IncludeInputVersion: true})
			if err != nil || capture.InputVersion == nil {
				t.Fatalf("wait for %q: %v", line, err)
			}
			if strings.Contains(capture.Text, line) {
				return *capture.InputVersion
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if _, err := input.WriteString("application-ready\n"); err != nil {
		t.Fatal(err)
	}
	before := waitForOutput("application-ready")
	backend := &foregroundSubmitRace{
		SessionBackend: client,
		beforeSubmit: func() {
			if !terminal.HasForegroundApplication(app.PID, app.ProcessID) {
				t.Fatal("application left the foreground before the request reached Submit")
			}
			if err := input.Close(); err != nil {
				t.Fatal(err)
			}
			if after := waitForOutput("shell-restored"); after != before || terminal.HasForegroundApplication(app.PID, app.ProcessID) {
				t.Fatalf("shell did not return with the same input version: before=%+v after=%+v", before, after)
			}
		},
	}
	a := newSessionFixture(os.Getenv("ROAMI_DATA"))
	a.NativeBackend = backend
	router := gin.New()
	router.POST("/tasks/_/send", a.Send)
	body, err := json.Marshal(map[string]string{"sess": app.SessionID, "msg": shellQuote(binary), "activity": "dialogue"})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tasks/_/send", bytes.NewReader(body)).WithContext(ctx))
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED") ||
		!errors.Is(backend.err, sessionbackend.ErrForegroundApplicationRequired) {
		t.Fatalf("expected foreground guard rejection from host, got %d %s (%v)", response.Code, response.Body.String(), backend.err)
	}
	if after := waitForOutput("shell-restored"); after != before {
		t.Fatalf("rejected request changed input version: before=%+v after=%+v", before, after)
	}
	if _, err := os.Stat(launched); !os.IsNotExist(err) {
		t.Fatalf("rejected request started MCode: %v", err)
	}
}

func TestSendReachesForegroundApplication(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ConPTY has no foreground process group")
	}
	ctx := context.Background()
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(ctx) })
	app, err := host.Create(ctx, sessionbackend.CreateSpec{
		Dir: t.TempDir(), Exe: "/bin/sh",
		Args: []string{"-c", "stty -echo && echo foreground-ready && exec cat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	target := sessionbackend.Target{SessionID: app.SessionID, PaneID: app.PaneID}
	a := newSessionFixture(os.Getenv("ROAMI_DATA"))
	a.NativeBackend = host
	router := gin.New()
	router.POST("/tasks/_/send", a.Send)
	deadline := time.Now().Add(3 * time.Second)
	for {
		capture, err := host.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 1})
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(capture.Text) == "foreground-ready" && terminal.HasForegroundApplication(app.PID, app.ProcessID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cat did not take the foreground")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, tc := range []struct {
		msg                string
		requireApplication bool
	}{
		{msg: "mcode"},
		{msg: "Please review this change.", requireApplication: true},
	} {
		t.Run(tc.msg, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"sess": app.SessionID, "msg": tc.msg, "activity": "dialogue", "requireApplication": tc.requireApplication,
			})
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tasks/_/send", bytes.NewReader(body)))
			if response.Code != http.StatusOK {
				t.Fatalf("foreground application did not accept dialogue: %d %s", response.Code, response.Body.String())
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				capture, err := host.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 30})
				if err != nil {
					t.Fatal(err)
				}
				if strings.HasSuffix(strings.TrimRight(capture.Text, "\n"), "\n"+tc.msg) {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("foreground application did not receive literal dialogue: %q", capture.Text)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
