package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/gitcontext"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
)

func TestClaudeWorktreeTrustLifecycle(t *testing.T) {
	if apitest.RunInLifecycleInstance(t) {
		return
	}
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	a := newSessionFixture(os.Getenv("ROAMI_DATA"))
	a.NativeBackend = host
	profile := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	config := filepath.Join(profile, ".claude.json")
	for _, test := range []struct {
		name, agent string
		worktree    bool
		trusted     string
		inherit     bool
	}{
		{name: "repo-root", agent: "claude", worktree: true, trusted: "root", inherit: true},
		{name: "intent-dir", agent: "claude", worktree: true, trusted: "intent", inherit: true},
		{name: "untrusted-parent", agent: "claude", worktree: true},
		{name: "plain-session", agent: "claude", trusted: "root"},
		{name: "other-agent", agent: "codex", worktree: true, trusted: "root"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			repo, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			git := func(args ...string) {
				t.Helper()
				cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
				cmd.Env = append(gitcontext.ForDirectory(os.Environ()), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
			}
			git("init", "-b", "main")
			git("commit", "--allow-empty", "-m", "initial")
			dir := filepath.Join(repo, "subdir")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			trusted := map[string]string{"root": repo, "intent": dir}[test.trusted]
			initial := fmt.Sprintf(`{"projects": {%q: {"hasTrustDialogAccepted": true}}}`, trusted)
			if err := os.WriteFile(config, []byte(initial), 0600); err != nil {
				t.Fatal(err)
			}
			capture := filepath.Join(t.TempDir(), "launch-config")
			command := "cp " + shellQuote(config) + " " + shellQuote(capture+"-pending") +
				" && mv " + shellQuote(capture+"-pending") + " " + shellQuote(capture)
			o, err := a.Lifecycle.Accept(lifecycleID(), lifecycleID(), "claude-trust-"+test.name, "create", life.Intent{
				Dir: dir, Worktree: test.worktree, Launch: &life.Launch{Agent: test.agent, Command: command},
			})
			if err != nil {
				t.Fatal(err)
			}
			worker := life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
			if err := worker.RunOne(ctx, o.ID); err != nil {
				t.Fatal(err)
			}
			o, err = a.Lifecycle.Get(o.ID)
			if err != nil || o.State != "succeeded" {
				t.Fatalf("session launch: %+v (%v)", o, err)
			}
			prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
			if err != nil {
				t.Fatal(err)
			}
			var raw []byte
			eventuallyAntigravity(t, 3*time.Second, func() bool {
				raw, err = os.ReadFile(capture)
				return err == nil
			})
			var observed struct {
				Projects map[string]struct {
					Trusted bool `json:"hasTrustDialogAccepted"`
				} `json:"projects"`
			}
			if err := json.Unmarshal(raw, &observed); err != nil {
				t.Fatal(err)
			}
			if observed.Projects[prepared.Path].Trusted != test.inherit || (!test.inherit && string(raw) != initial) {
				t.Fatalf("expected inherited trust = %t for %q at launch, got %s", test.inherit, prepared.Path, raw)
			}
		})
	}
}
