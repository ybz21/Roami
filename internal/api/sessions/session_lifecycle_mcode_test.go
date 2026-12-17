package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
)

func TestMCodeLifecycleUsesScopedCustomCommand(t *testing.T) {
	data, home := os.Getenv("ROAMI_DATA"), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", filepath.Join(home, ".minimax"))
	t.Setenv("MINIMAX_PROFILE", "global")
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	a := newSessionFixture(data)
	a.NativeBackend = host
	router := gin.New()
	router.POST("/operations", a.LifecycleAccept)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	work := t.TempDir()
	executable := filepath.Join(work, "custom mcode")
	copyArgs := filepath.Join(work, "invoked")
	script := `#!/bin/sh
case "$1" in
  --version) echo 0.8.7; exit;;
  --help) echo '--session [id] --tui-mode <mode>'; exit;;
esac
printf '%s\n' "$MINIMAX_DATA_DIR" "$MINIMAX_PROFILE" "$@" >` + shellQuote(copyArgs) + `
test -f "$MINIMAX_DATA_DIR/hooks.json" || touch "$HOME/.minimax-code/unsafe-launch"
`
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(home, ".minimax")
	if err := os.Mkdir(global, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(global, "hooks.json")
	if err := os.WriteFile(sentinel, []byte(`{"enabled":true,"hooks":{"Custom":[{"hooks":[{"type":"command","command":"echo global-hook"}]}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	post := func(key string, intent life.Intent, want int) (*httptest.ResponseRecorder, life.Operation) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"kind": "create", "requestKey": key, "intent": intent})
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/operations", bytes.NewReader(raw)))
		if response.Code != want {
			t.Fatalf("HTTP %d, want %d: %s", response.Code, want, response.Body)
		}
		var body struct{ Data life.Operation }
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return response, body.Data
	}
	invalid, _ := post("mcode-r1-invalid", life.Intent{
		Name: "invalid", Dir: work, Launch: &life.Launch{Agent: "mcode", Command: shellQuote(executable) + " --profile global"},
	}, http.StatusConflict)
	if !strings.Contains(invalid.Body.String(), "LIFECYCLE_MCODE_INVALID_COMMAND") {
		t.Fatal(invalid.Body.String())
	}
	badReview := life.Intent{Name: "review-bad", Dir: work,
		Launch: &life.Launch{Agent: "codex", Command: "codex", Task: "review fixture"},
		Review: &life.Review{Agent: "mcode", Command: shellQuote(executable) + " --profile global", Trigger: "submit"},
	}
	rejected, _ := post("mcode-r1-review-invalid", badReview, http.StatusConflict)
	if !strings.Contains(rejected.Body.String(), "LIFECYCLE_MCODE_INVALID_COMMAND") {
		t.Fatal(rejected.Body.String())
	}
	if _, err := a.lifecycleReview(ctx, life.Operation{Intent: badReview}); err == nil {
		t.Fatal("stored invalid mcode reviewer operation bypassed scoped command validation")
	}
	spoofedReview := life.Intent{Name: "review-spoof", Dir: work,
		Launch: &life.Launch{Agent: "codex", Command: "codex", Task: "review fixture"},
		Review: &life.Review{Agent: "claude", Command: "mcode", Trigger: "submit"},
	}
	spoofRejected, _ := post("mcode-r1-review-spoof", spoofedReview, http.StatusConflict)
	if !strings.Contains(spoofRejected.Body.String(), "LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED") {
		t.Fatal(spoofRejected.Body.String())
	}
	if _, err := os.Stat(copyArgs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected launch executed the CLI: %v", err)
	}
	validReview := life.Intent{Name: "review-valid", Dir: work,
		Launch: &life.Launch{Agent: "codex", Command: "codex", Task: "review fixture"},
		Review: &life.Review{Agent: "mcode", Command: shellQuote(executable) + " --model=custom_provider:fixture/fixture", Trigger: "submit"},
	}
	post("mcode-r1-review-valid", validReview, http.StatusAccepted)

	_, op := post("mcode-r1-project-worktree", life.Intent{
		Name: "feature-mcode", Dir: work,
		Launch: &life.Launch{Agent: "mcode", Command: shellQuote(executable) + " --model=custom_provider:fixture/fixture"},
	}, http.StatusAccepted)
	worker := life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
	if err := worker.RunOne(ctx, op.ID); err != nil {
		t.Fatal(err)
	}
	current, err := a.Lifecycle.Get(op.ID)
	if err != nil || current.State != "succeeded" {
		t.Fatalf("project worktree launch: %+v %v", current, err)
	}
	eventuallyAntigravity(t, 3*time.Second, func() bool {
		raw, err := os.ReadFile(copyArgs)
		want := global + "\n\n--model\ncustom_provider:fixture/fixture\n--tui-mode\nfullscreen\n"
		return err == nil && string(raw) == want
	})
	raw, err := os.ReadFile(sentinel)
	if err != nil || !strings.Contains(string(raw), "echo global-hook") || !strings.Contains(string(raw), "--executor") {
		t.Fatalf("global MiniMax hooks did not merge cleanly: %q, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".minimax-code")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("global installer profile modified: %v", err)
	}
}
