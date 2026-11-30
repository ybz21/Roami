package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/ybz21/Roami/backend/ttmux"
	"github.com/ybz21/Roami/internal/sessionhost"
	life "github.com/ybz21/Roami/internal/sessionlifecycle"
)

func TestAntigravityLifecycleIsolated(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix agy fixture")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("isolated Roami launcher requires tmux")
	}
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			root := os.Getenv("ROAMI_DATA")
			a := New(ttmux.New("roami"), "", root, "")
			if native {
				host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
				a.NativeBackend = host
				t.Cleanup(func() { host.Shutdown(context.Background()) })
			}
			router := gin.New()
			router.POST("/operations", a.LifecycleAccept)
			router.POST("/operations/:operation/:action", a.LifecycleAction)
			worker := life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
			call := func(t *testing.T, uri string, request any, status int) life.Operation {
				t.Helper()
				body, _ := json.Marshal(request)
				response := httptest.NewRecorder()
				router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, uri, bytes.NewReader(body)))
				if response.Code != status {
					t.Fatalf("%s: got %d, want %d: %s", uri, response.Code, status, response.Body.String())
				}
				var value struct{ Data life.Operation }
				if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
					t.Fatal(err)
				}
				return value.Data
			}
			run := func(t *testing.T, o life.Operation, state, code string) life.Operation {
				t.Helper()
				if err := worker.RunOne(ctx, o.ID); err != nil {
					t.Fatal(err)
				}
				o, err := a.Lifecycle.Get(o.ID)
				if err != nil || o.State != state || o.ErrorCode != code {
					t.Fatalf("lifecycle %s: got %s/%s at %s (%v), want %s/%s", o.ID, o.State, o.ErrorCode, o.Stage, err, state, code)
				}
				return o
			}

			for _, tc := range []struct {
				mode, code string
				model      bool
			}{
				{"oauth", "OAUTH_NETWORK", true},
				{"login", "OAUTH_FAILED", false},
				{"config", "CONFIG_FAILED", false},
				{"model", "MODEL_MISSING", false},
				{"old", "MODEL_UNSUPPORTED", true},
				{"exit", "START_FAILED", false},
				{"ready", "", false},
			} {
				t.Run(tc.mode, func(t *testing.T) {
					dir := t.TempDir()
					bin := filepath.Join(dir, "agy")
					if err := os.WriteFile(bin, []byte(agyStartupFixture), 0700); err != nil {
						t.Fatal(err)
					}
					mode := func(value string) {
						t.Helper()
						if err := os.WriteFile(bin+".mode", []byte(value), 0600); err != nil {
							t.Fatal(err)
						}
					}
					model := "Selected model (High)"
					setCommand := func(withModel bool) {
						t.Helper()
						command := shellQuote(bin)
						if withModel {
							command += " --model=" + shellQuote(model)
						}
						saved, _ := json.Marshal(map[string]any{"agentCommands": map[string]string{"antigravity": command}})
						if err := a.Prefs.set(saved); err != nil {
							t.Fatal(err)
						}
					}
					mode(tc.mode)
					setCommand(tc.model)
					intent := life.Intent{Name: "Antigravity fixture", Dir: dir, Launch: &life.Launch{
						Agent: "antigravity", Command: "agy", NodeCommand: true, Task: "Keep 'quotes' and $(literal)",
					}}
					o := call(t, "/operations", map[string]any{"kind": "create", "requestKey": fmt.Sprintf("agy-%t-%s", native, tc.mode), "intent": intent}, http.StatusAccepted)
					if tc.code == "" {
						run(t, o, "succeeded", "")
					} else {
						o = run(t, o, "attention", "LIFECYCLE_ANTIGRAVITY_"+tc.code)
						if tc.mode == "old" {
							if _, err := os.Stat(bin + ".argv"); !os.IsNotExist(err) {
								t.Fatal("CLI launched with an unsupported model option")
							}
						}
						if tc.mode != "oauth" && tc.mode != "old" {
							return
						}
						if tc.mode == "old" {
							setCommand(false)
						}
						mode("ready")
						retry := map[string]any{"revision": o.Revision, "requestKey": fmt.Sprintf("retry-%t-%s", native, tc.mode)}
						uri := "/operations/" + o.ID + "/retry"
						queued := call(t, uri, retry, http.StatusAccepted)
						call(t, uri, retry, http.StatusAccepted)
						if queued.ResourceID != o.ResourceID || queued.Has("launch-intent") || !queued.Has("session") {
							t.Fatal("retry lost its session or kept the old dispatch marker")
						}
						run(t, queued, "succeeded", "")
					}
					got, err := os.ReadFile(bin + ".argv")
					if err != nil || !strings.Contains(string(got), "--prompt-interactive\n") || !strings.Contains(string(got), intent.Launch.Task) {
						t.Fatalf("initial prompt was not preserved: %q (%v)", got, err)
					}
					hasModel := strings.Contains(string(got), "--model="+model+"\n")
					if hasModel != (tc.mode == "oauth") {
						t.Fatalf("unexpected model argument: %t", hasModel)
					}
				})
			}
		})
	}
}

const agyStartupFixture = `#!/bin/sh
mode=$(cat "$0.mode")
if [ "${1:-}" = --help ]; then
  if [ "$mode" = old ]; then printf '  --model-provider  Backend\n'; else printf '  --model  Session model\n'; fi
  exit 1
fi
printf '%s\n' "$@" > "$0.argv"
case "$mode" in
  oauth)
    printf '\033[?1049h\033[31mGot an error: token exchange failed: Post "https://oauth2.googleapis.com/token": dial tcp 192.0.2.1:443: i/o timeout\033[0m\n Press any key to go back.\n'
    IFS= read -r input
    ;;
  login)
    printf '\033[?1049hGot an error: token exchange failed: invalid_grant\n Press any key to go back.\n'
    IFS= read -r input
    ;;
  config)
    printf 'W1129 20:17 aicode_fallback.go:117] AICode request for fetch_config failed: context deadline exceeded\n'
    printf 'failed to construct executor: plan model not specified\n'
    exit 1
    ;;
  model)
    printf 'failed to construct executor: plan model not specified\n'
    exit 1
    ;;
  exit) exit 7 ;;
  ready)
    printf 'AICode request for fetch_config failed: falling back to another service\n'
    printf 'An example mentions token exchange failed and plan model not specified.\n'
    printf 'failed to construct executor: plan model not specified\n> \n? for shortcuts\n'
    IFS= read -r input
    ;;
  *) exit 3 ;;
esac
`
