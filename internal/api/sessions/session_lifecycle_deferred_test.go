package sessions

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
)

type deferredLifecycleAgent struct{ agent.Agent }

func (deferredLifecycleAgent) Kind() string              { return "deferred-test" }
func (deferredLifecycleAgent) InitialPromptMode() string { return agent.InitialPromptDeferred }
func (deferredLifecycleAgent) PromptFlag() string        { return "--prompt" }

func TestLifecycleLaunchDeferredInitialPrompt(t *testing.T) {
	runner := deferredLifecycleAgent{Agent: agent.Get("claude")}
	agent.Register(runner)
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	a := newSessionFixture(os.Getenv("ROAMI_DATA"))
	a.NativeBackend = host

	dir := t.TempDir()
	binary, argsFile := filepath.Join(dir, "deferred cli"), filepath.Join(dir, "argv")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + shellQuote(argsFile+"-pending") +
		" && mv " + shellQuote(argsFile+"-pending") + " " + shellQuote(argsFile) + "\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	task := "  Review the change and explain your findings.  "
	o, err := a.Lifecycle.Accept(lifecycleID(), lifecycleID(), "deferred-initial-prompt", "create", life.Intent{
		Name: "Deferred CLI", Dir: dir,
		Launch: &life.Launch{Agent: runner.Kind(), Command: shellQuote(binary) + " --interactive", Task: task},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	worker := life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
	if err := worker.RunOne(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	o, err = a.Lifecycle.Get(o.ID)
	if err != nil || o.State != "succeeded" {
		t.Fatalf("deferred launch did not succeed: %+v (%v)", o, err)
	}
	result, err := life.Result[lifecycleLaunchResult](o, "launch")
	if err != nil || !result.HandedOff {
		t.Fatalf("expected handoff receipt, got %s (%v)", o.Receipts["launch"], err)
	}
	if got := o.Intent.Launch.Task; got != task {
		t.Fatalf("deferred task = %q, want %q", got, task)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		args, err := os.ReadFile(argsFile)
		if err == nil {
			if string(args) != "--interactive\n" {
				t.Fatalf("deferred CLI arguments = %q", args)
			}
			return
		}
		if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("deferred CLI did not write its arguments")
		case <-ticker.C:
		}
	}
}
