package sessions

import (
	"bytes"
	"context"
	"encoding/json"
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
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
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
	commands := []string{
		"mcode",
		shellQuote(binary) + " 'Read the file'",
		"env MINIMAX_PROFILE=global " + shellQuote(binary),
		"env -i HOME=" + shellQuote(home) + " PATH=/usr/bin:/bin " + shellQuote(binary),
		"env -u FOO -- " + shellQuote(binary),
	}
	for _, command := range commands {
		for _, activity := range []string{"task", "dialogue", ""} {
			post("/tasks/_/send", map[string]string{"sess": shell.SessionID, "activity": activity, "msg": command},
				http.StatusConflict, "LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED")
		}
		post("/tasks/_/send", map[string]string{"sess": shell.SessionID, "msg": command},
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

func TestMCodeDialogueReachesForegroundApplication(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ConPTY has no foreground process group")
	}
	ctx := context.Background()
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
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
	body, err := json.Marshal(map[string]string{"sess": app.SessionID, "msg": "mcode", "activity": "dialogue"})
	if err != nil {
		t.Fatal(err)
	}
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
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tasks/_/send", bytes.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("foreground application did not accept dialogue: %d %s", response.Code, response.Body.String())
	}
	for {
		capture, err := host.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 30})
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(strings.TrimRight(capture.Text, "\n"), "\nmcode") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("foreground application did not receive literal dialogue: %q", capture.Text)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
