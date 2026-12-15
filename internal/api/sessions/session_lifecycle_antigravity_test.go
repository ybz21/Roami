package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	"github.com/ybz21/Roami/internal/api/settings"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
	"github.com/ybz21/Roami/internal/terminal/pty"
)

func TestAntigravityLifecycleIsolated(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux descendant stop evidence fixture")
	}
	for _, native := range []bool{true} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			root := os.Getenv("ROAMI_DATA")
			a := newSessionFixture(root)
			if native {
				host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
				a.NativeBackend = host
				t.Cleanup(func() { host.Shutdown(context.Background()) })
			}
			router := gin.New()
			router.POST("/operations", a.LifecycleAccept)
			router.POST("/operations/:operation/:action", a.LifecycleAction)
			router.GET("/terminal/:name", pty.HandlerWithNative(a.NativeBackend))
			worker := life.Worker{Store: a.Lifecycle, Steps: func(o life.Operation) []life.Step {
				steps := a.lifecycleSteps(o)
				switch o.Intent.Name {
				case "trust-timeout", "silent", "onboarding", "late-oauth":
					for i, step := range steps {
						if step.Name == "launch" {
							steps[i].Run = func(ctx context.Context, o life.Operation) (any, error) {
								window := 4 * time.Second
								ctx, cancel := context.WithTimeout(ctx, window+agentstartup.AntigravityExchangeWait+agentstartup.AntigravityFinalizeWait)
								defer cancel()
								return step.Run(ctx, o)
							}
						}
					}
				}
				return steps
			}}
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
			check := func(t *testing.T, o life.Operation, state, code string) life.Operation {
				t.Helper()
				o, err := a.Lifecycle.Get(o.ID)
				if err != nil || o.State != state || o.ErrorCode != code {
					t.Fatalf("lifecycle %s: got %s/%s at %s (%v), want %s/%s", o.ID, o.State, o.ErrorCode, o.Stage, err, state, code)
				}
				return o
			}
			run := func(ctx context.Context, t *testing.T, o life.Operation, state, code string) life.Operation {
				t.Helper()
				if err := worker.RunOne(ctx, o.ID); err != nil {
					t.Fatal(err)
				}
				return check(t, o, state, code)
			}
			checkReady := func(t *testing.T, o life.Operation) {
				t.Helper()
				ready, err := life.Result[bool](o, "launch")
				if err != nil || !ready {
					t.Fatalf("launch did not reach ready: %s (%v)", o.Receipts["launch"], err)
				}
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
				{"delayed", "OAUTH_NETWORK", false},
				{"late-oauth", "OAUTH_NETWORK", false},
				{"authorized", "", false},
				{"trust", "", false},
				{"trusted", "", false},
				{"trusted-custom-settings", "", false},
				{"trust-timeout", "", false},
				{"silent", "", false},
				{"onboarding", "", false},
				{"clean-exit", "UNKNOWN", false},
				{"escaped", "UNKNOWN", false},
			} {
				t.Run(tc.mode, func(t *testing.T) {
					checkTrustedSettings := tc.mode == "trusted" || tc.mode == "trusted-custom-settings"
					if checkTrustedSettings {
						t.Setenv("GEMINI_API_KEY", "fixture-key")
					}
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					defer cancel()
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
						if tc.mode == "trusted-custom-settings" {
							command += " --settings " + shellQuote(`{"theme":"dark"}`)
						}
						saved, _ := json.Marshal(map[string]any{"agentCommands": map[string]string{"antigravity": command}})
						if err := a.Prefs.(*settings.PreferencesStore).Set(saved); err != nil {
							t.Fatal(err)
						}
					}
					mode(tc.mode)
					setCommand(tc.model)
					intent := life.Intent{Name: tc.mode, Dir: dir, Launch: &life.Launch{
						Agent: "antigravity", Command: "agy", NodeCommand: true, Task: "Keep 'quotes' and $(literal)",
					}}
					o := call(t, "/operations", map[string]any{"kind": "create", "requestKey": fmt.Sprintf("agy-%t-%s", native, tc.mode), "intent": intent}, http.StatusAccepted)
					if tc.mode == "escaped" {
						t.Cleanup(func() {
							if _, err := os.Stat(bin + ".child"); err == nil {
								_ = os.WriteFile(bin+".release", nil, 0600)
								eventuallyAntigravity(t, 2*time.Second, func() bool {
									_, err := os.Stat(bin + ".child-done")
									return err == nil
								})
							}
						})
					}
					if tc.mode == "delayed" || tc.mode == "authorized" || tc.mode == "late-oauth" || tc.mode == "trust" {
						server := httptest.NewServer(router)
						defer server.Close()
						interaction := agentstartup.Authorizing
						prompt, input := "Enter the authorization code:", "fixture-code"
						if tc.mode == "trust" {
							interaction = agentstartup.AwaitingTrust
							prompt, input = "Do you trust the contents of this project?", ""
						}
						done := make(chan error, 1)
						go func() { done <- worker.RunOne(ctx, o.ID) }()
						eventuallyAntigravity(t, 6*time.Second, func() bool {
							current, err := a.Lifecycle.Get(o.ID)
							return err == nil && agentstartup.AntigravityStartupInteraction(current.Receipts[agentstartup.AntigravityAuthorizationReceipt]) == interaction
						})
						time.Sleep(1300 * time.Millisecond)
						current := check(t, o, "running", "")
						if current.Has("launch") {
							t.Fatal("authorization was recorded as successful startup")
						}
						url := "ws" + strings.TrimPrefix(server.URL, "http") + "/terminal/" + o.ResourceID + "?startupAuthorization=1&restore=0"
						socket, response, err := websocket.DefaultDialer.Dial(url, nil)
						if err != nil {
							t.Fatalf("authorize terminal: %v (%v)", err, response)
						}
						defer socket.Close()
						if err := socket.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
							t.Fatal(err)
						}
						var screen bytes.Buffer
						for !bytes.Contains(screen.Bytes(), []byte(prompt)) {
							_, frame, err := socket.ReadMessage()
							if err != nil {
								t.Fatalf("authorization prompt did not reach the terminal: %v", err)
							}
							screen.Write(frame)
						}
						if tc.mode == "late-oauth" {
							attempt, ok := agentstartup.DecodeAntigravityAttempt(current.Receipts["launch-intent"])
							if !ok {
								t.Fatal("missing startup deadline")
							}
							originalCutoff := time.UnixMilli(attempt.Deadline).Add(-agentstartup.AntigravityExchangeWait - agentstartup.AntigravityFinalizeWait)
							time.Sleep(time.Until(originalCutoff.Add(-350 * time.Millisecond)))
						}
						if err := socket.WriteMessage(websocket.BinaryMessage, []byte("\x1b[?1;2c\x1b]10;rgb:e6e6/eded/f3f3\x1b\\"+input+"\r")); err != nil {
							t.Fatal(err)
						}
						select {
						case err := <-done:
							if err != nil {
								t.Fatal(err)
							}
						case <-time.After(6 * time.Second):
							t.Fatal("OAuth failure was not observed after authorization input")
						}
						if tc.mode == "authorized" || tc.mode == "trust" {
							checkReady(t, check(t, o, "succeeded", ""))
						} else {
							check(t, o, "attention", "LIFECYCLE_ANTIGRAVITY_OAUTH_NETWORK")
						}
						if got, err := os.ReadFile(bin + ".authorized"); err != nil || string(got) != input {
							t.Fatalf("authorization did not reach the same agy: %q (%v)", got, err)
						}
						return
					}
					if tc.code == "UNKNOWN" {
						o = run(ctx, t, o, "attention", "LIFECYCLE_RESULT_UNKNOWN")
						attempt, ok := agentstartup.DecodeAntigravityAttempt(o.Receipts["launch-intent"])
						if !ok || o.Has("launch") {
							t.Fatal("unconfirmed launch lost its dispatch fence")
						}
						eventuallyAntigravity(t, 3*time.Second, func() bool {
							outcome, err := agentstartup.ReadOutcome(attempt.OutcomePath(a.Lifecycle.LockDir))
							return err == nil && outcome == agentstartup.Unknown
						})
						if tc.mode == "escaped" {
							pidBytes, err := os.ReadFile(bin + ".child")
							pid, parseErr := strconv.Atoi(string(pidBytes))
							if err != nil || parseErr != nil || pid <= 1 {
								t.Fatalf("fixture descendant is not still alive: %s (%v)", pidBytes, err)
							}
							if _, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid))); err != nil {
								t.Fatalf("fixture descendant exited: %v", err)
							}
							if _, err := os.Stat(bin + ".child-done"); !os.IsNotExist(err) {
								t.Fatal("detached descendant already stopped before retry check")
							}
						}
						call(t, "/operations/"+o.ID+"/retry", map[string]any{
							"revision": o.Revision, "requestKey": "reject-" + o.RequestKey,
						}, http.StatusConflict)
						check(t, o, "attention", "LIFECYCLE_RESULT_UNKNOWN")
						calls, err := os.ReadFile(bin + ".calls")
						if err != nil || string(calls) != "launched\n" {
							t.Fatalf("unconfirmed launch was replayed: %q (%v)", calls, err)
						}
						return
					}
					if tc.code == "" {
						o = run(ctx, t, o, "succeeded", "")
						switch tc.mode {
						case "trust-timeout", "silent", "onboarding":
							result, err := life.Result[lifecycleLaunchResult](o, "launch")
							if err != nil || !result.HandedOff {
								t.Fatalf("launch did not hand off: %+v (%v)", result, err)
							}
							_, err = a.NativeBackend.Submit(ctx, sessionbackend.Target{SessionID: o.ResourceID}, sessionbackend.SubmitReq{
								RequestID: o.ID + "-after-handoff", SubmitEnter: true,
							})
							if err != nil {
								t.Fatal(err)
							}
							eventuallyAntigravity(t, 3*time.Second, func() bool {
								_, err := os.Stat(bin + ".authorized")
								return err == nil
							})
						default:
							checkReady(t, o)
						}
					} else {
						o = run(ctx, t, o, "attention", "LIFECYCLE_ANTIGRAVITY_"+tc.code)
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
						checkReady(t, run(ctx, t, queued, "succeeded", ""))
					}
					got, err := os.ReadFile(bin + ".argv")
					if err != nil || !strings.Contains(string(got), "--prompt-interactive\n") || !strings.Contains(string(got), intent.Launch.Task) {
						t.Fatalf("initial prompt was not preserved: %q (%v)", got, err)
					}
					hasModel := strings.Contains(string(got), "--model="+model+"\n")
					if hasModel != (tc.mode == "oauth") {
						t.Fatalf("unexpected model argument: %t", hasModel)
					}
					if checkTrustedSettings {
						argv := strings.SplitN(string(got), "\n", 4)
						if len(argv) != 4 || argv[0] != "--settings" || argv[2] != "--prompt-interactive" {
							t.Fatalf("settings must precede the prompt: %q", argv)
						}
						var settings map[string]json.RawMessage
						if err := json.Unmarshal([]byte(argv[1]), &settings); err != nil {
							t.Fatal(err)
						}
						if _, exists := settings["modelProvider"]; exists {
							t.Fatalf("interactive settings changed the model provider: %s", argv[1])
						}
						rawUserSettings, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
						if err != nil {
							t.Fatalf("expected altScreenMode to be persisted to settings.json: %v", err)
						}
						var userSettings map[string]json.RawMessage
						if err := json.Unmarshal(rawUserSettings, &userSettings); err != nil {
							t.Fatal(err)
						}
						if got := string(userSettings["altScreenMode"]); got != `"always"` {
							t.Fatalf("persisted altScreenMode = %s, want \"always\"", got)
						}
						if tc.mode == "trusted-custom-settings" && string(settings["theme"]) != `"dark"` {
							t.Fatalf("custom theme was lost: %s", argv[1])
						}
						var trusted []string
						if err := json.Unmarshal(settings["trustedWorkspaces"], &trusted); err != nil || !slices.Contains(trusted, dir) {
							t.Fatalf("trustedWorkspaces = %q (%v), want path %q", trusted, err, dir)
						}
					}
				})
			}
		})
	}
}

func eventuallyAntigravity(t *testing.T, wait time.Duration, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); {
		if condition() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for startup evidence")
}

const agyStartupFixture = `#!/bin/sh
mode=$(cat "$0.mode")
if [ "${1:-}" = --help ]; then
  if [ "$mode" = old ]; then printf '  --model-provider  Backend\n'; else printf '  --model  Session model\n'; fi
  printf '  --settings  Settings\n  --add-dir  Add dir\n  --prompt-interactive  Prompt\n'
  exit 0
fi
printf 'launched\n' >> "$0.calls"
printf '%s\n' "$@" > "$0.argv"
trusted=0
previous=
for arg in "$@"; do
  if [ "$previous" = "--settings" ]; then
    case "$arg" in *"$PWD"*) trusted=1 ;; esac
  fi
  previous="$arg"
done
case "$mode" in
  trust|trust-timeout)
    printf '\033[?1049hAccessing workspace:\nDo you trust the contents of this project?\n> Yes, I trust this folder\n  No, exit\n'
    IFS= read -r input
    printf '%s' "$input" > "$0.authorized"
    printf '\033[2J\033[H> \n? for shortcuts\n'
    IFS= read -r input
    ;;
  trusted|trusted-custom-settings)
    if [ "$trusted" = 1 ]; then
      printf '\033[2J\033[H> \n? for shortcuts\n'
    else
      printf '\033[?1049hAccessing workspace:\nDo you trust the contents of this project?\n> Yes, I trust this folder\n  No, exit\n'
      IFS= read -r input
    fi
    IFS= read -r input
    ;;
  delayed|authorized|late-oauth)
    printf '\033[?1049hEnter the authorization code:\n? for shortcuts\n'
    IFS= read -r input
    printf '%s' "$input" > "$0.authorized"
    if [ "$mode" = late-oauth ]; then sleep 1.2; fi
    if [ "$mode" = authorized ]; then
      printf '\033[2J\033[H> \n? for shortcuts\n'
    else
      printf '\033[2J\033[HGot an error: token exchange failed: dial tcp 192.0.2.1:443: i/o timeout\nPress any key to go back.\n'
    fi
    IFS= read -r input
    ;;
  silent|onboarding)
    if [ "$mode" = onboarding ]; then
      printf '\033[?1049hWelcome to Antigravity CLI!\nChoose your color scheme:\n> terminal\n  dark\n'
    fi
    IFS= read -r input
    printf '%s' "$input" > "$0.authorized"
    IFS= read -r input
    ;;
  clean-exit) exit 0 ;;
  escaped)
    setsid sh -c '
      printf "%s" "$$" > "$1.child"
      for i in $(seq 1 200); do
        if test -e "$1.release"; then break; fi
        sleep .05
      done
      : > "$1.child-done"
    ' fixture "$0" </dev/null >/dev/null 2>&1 &
    while ! test -s "$0.child"; do sleep .02; done
    printf 'Got an error: token exchange failed: dial tcp 192.0.2.1:443: i/o timeout\nPress any key to go back.\n'
    IFS= read -r input
    ;;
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
