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
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/gitcontext"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
)

func TestMCodeLegacyFileAndRaceRejectUnscopedLaunch(t *testing.T) {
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
	shell, err := host.Create(context.Background(), sessionbackend.CreateSpec{Dir: repo, Env: []string{"HOME=" + home}})
	if err != nil {
		t.Fatal(err)
	}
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
	for _, command := range []string{shellQuote(binary) + " 'Read the file'", "env MINIMAX_PROFILE=global " + shellQuote(binary)} {
		post("/tasks/_/send", map[string]string{"sess": shell.SessionID, "activity": "task", "msg": command},
			http.StatusConflict, "LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED")
	}
	for _, contestant := range []map[string]string{{"agent": "mcode", "cmd": "custom-wrapper"}, {"agent": "codex", "cmd": shellQuote(binary)}} {
		post("/races", map[string]any{
			"name": "reject-mcode", "dir": repo, "prompt": "Read this file",
			"contestants": []map[string]string{{"agent": "codex", "cmd": "codex"}, contestant},
		}, http.StatusBadRequest, "RACE_MCODE_UNAVAILABLE")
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
