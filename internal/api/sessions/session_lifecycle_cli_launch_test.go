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
	"runtime"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
)

func TestLifecycleCLIStartupIsolated(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix PTY")
	}
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	a := newSessionFixture(os.Getenv("ROAMI_DATA"))
	a.NativeBackend = host
	worker := life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
	router := gin.New()
	router.POST("/operations/:operation/:action", a.LifecycleAction)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	t.Cleanup(cancel)

	accept := func(t *testing.T, kind, dir, command, task string) life.Operation {
		t.Helper()
		o, err := a.Lifecycle.Accept(lifecycleID(), lifecycleID(), lifecycleID(), "create", life.Intent{
			Name: t.Name(), Dir: dir, Launch: &life.Launch{Agent: kind, Command: command, Task: task},
		})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	get := func(t *testing.T, id string) life.Operation {
		t.Helper()
		o, err := a.Lifecycle.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	run := func(t *testing.T, id string) life.Operation {
		t.Helper()
		if err := worker.RunOne(ctx, id); err != nil {
			t.Fatal(err)
		}
		return get(t, id)
	}

	t.Run("failure and retry", func(t *testing.T) {
		dir := t.TempDir()
		bin := filepath.Join(dir, "cli with spaces")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '\\033[31mbad flag\\033[0m\\n' >&2\nexit 2\n"), 0700); err != nil {
			t.Fatal(err)
		}
		o := run(t, accept(t, "codex", dir, shellQuote(bin), "").ID)
		if o.State != "attention" || o.Stage != "launch" || o.ErrorCode != "LIFECYCLE_CLI_START_FAILED" || o.ErrorDetail != "exit 2: bad flag" {
			t.Fatalf("quick failure: %s at %s, %s (%s)", o.State, o.Stage, o.ErrorCode, o.ErrorDetail)
		}
		first, ok := agentstartup.DecodeCLIAttempt(o.Receipts["launch-intent"])
		if !ok {
			t.Fatal("missing CLI attempt")
		}
		before, err := life.Result[lifecycleSession](o, "session")
		if err != nil || before.Pane == nil {
			t.Fatalf("missing original pane: %+v (%v)", before, err)
		}
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\n' \"$ROAMI_PANE\" > retried\n"), 0700); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]any{"requestKey": lifecycleID(), "revision": o.Revision})
		r := httptest.NewRecorder()
		router.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/operations/"+o.ID+"/retry", bytes.NewReader(body)))
		if r.Code != http.StatusAccepted {
			t.Fatalf("retry returned %d: %s", r.Code, r.Body.String())
		}
		retried := run(t, o.ID)
		second, ok := agentstartup.DecodeCLIAttempt(retried.Receipts["launch-intent"])
		after, err := life.Result[lifecycleSession](retried, "session")
		if retried.State != "succeeded" || retried.ResourceID != o.ResourceID || !ok || first.ID == second.ID ||
			err != nil || after.Identity != before.Identity || after.Pane == nil || *after.Pane != *before.Pane {
			t.Fatalf("retry did not reuse the original session and pane: %+v (%v)", retried, err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "retried")); err != nil || string(got) != before.Pane.PaneID+"\n" {
			t.Fatalf("fixed command ran in the wrong pane: %q (%v)", got, err)
		}
	})

	deferred := deferredLifecycleAgent{Agent: agent.Get("claude")}
	agent.Register(deferred)
	for _, tc := range []struct {
		name, kind, task string
		recover          bool
	}{
		{name: "live", kind: "codex"},
		{name: "deferred", kind: deferred.Kind(), task: "Keep this task for later"},
		{name: "recovery", kind: "future-cli", recover: true},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			command := `printf 'started\n' >> starts; IFS= read -r line && printf '%s\n' "$line" > received`
			o := accept(t, tc.kind, dir, command, tc.task)
			var originalReceipt json.RawMessage
			if tc.recover {
				interrupted, interrupt := context.WithCancel(ctx)
				defer interrupt()
				first := life.Worker{Store: a.Lifecycle, Steps: func(o life.Operation) []life.Step {
					steps := a.lifecycleSteps(o)
					for i, step := range steps {
						if step.Name == "launch" {
							steps[i].Run = func(ctx context.Context, o life.Operation) (any, error) {
								if _, err := step.Run(ctx, o); err != nil {
									return nil, err
								}
								interrupt()
								return nil, context.Canceled
							}
						}
					}
					return steps
				}}
				if err := first.RunOne(interrupted, o.ID); !errors.Is(err, context.Canceled) {
					t.Fatalf("expected interruption after receipt: %v", err)
				}
				originalReceipt = get(t, o.ID).Receipts["launch-intent"]
			}
			started := time.Now()
			o = run(t, o.ID)
			if o.State != "succeeded" {
				t.Fatalf("live CLI failed: %s (%s)", o.ErrorCode, o.ErrorDetail)
			}
			if tc.recover {
				if len(originalReceipt) == 0 || !bytes.Equal(originalReceipt, o.Receipts["launch-intent"]) {
					t.Fatalf("interrupted launch was not recovered: %s => %s", originalReceipt, o.Receipts["launch-intent"])
				}
			} else if elapsed := time.Since(started); elapsed < 1400*time.Millisecond || elapsed > 3500*time.Millisecond {
				t.Fatalf("live launch took %s, want about 1.5s", elapsed)
			}
			if tc.kind == deferred.Kind() {
				result, err := life.Result[lifecycleLaunchResult](o, "launch")
				if err != nil || !result.HandedOff {
					t.Fatalf("deferred result: %s (%v)", o.Receipts["launch"], err)
				}
			} else if result, err := life.Result[bool](o, "launch"); err != nil || !result {
				t.Fatalf("launch result: %s (%v)", o.Receipts["launch"], err)
			}
			if err := a.submitNativeInput(ctx, o.ResourceID, "after handoff", true, "LIFECYCLE_AGENT_NOT_RUNNING"); err != nil {
				t.Fatalf("live CLI cannot receive guarded input: %v", err)
			}
			eventuallyAntigravity(t, 2*time.Second, func() bool {
				got, err := os.ReadFile(filepath.Join(dir, "received"))
				return err == nil && string(got) == "after handoff\n"
			})
			if got, err := os.ReadFile(filepath.Join(dir, "starts")); err != nil || string(got) != "started\n" {
				t.Fatalf("CLI did not run exactly once: %q (%v)", got, err)
			}
		})
	}
}
