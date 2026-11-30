package api

import (
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/session"
	tmuxruntime "github.com/ybz21/Roami/internal/tmuxruntime"
)

func TestTmuxLayoutAppliesPaneMemoryGuard(t *testing.T) {
	if os.Getenv("ROAMI_TMUX_MEMORY_SCOPE_TEST") != "1" {
		t.Skip("requires isolated tmux with delegated pane scopes")
	}
	root := os.Getenv("ROAMI_HOME")
	if root == "" || os.Getenv("TMUX_BIN") != filepath.Join(root, "tmux") {
		t.Fatal("requires isolated-roami.sh")
	}
	if out, err := exec.Command("bash", "../../scripts/dev/isolated-roami.sh", root, "--verify").CombinedOutput(); err != nil {
		t.Fatalf("verify isolated instance: %v\n%s", err, out)
	}
	t.Setenv(memguard.EnvMax, "off")
	t.Setenv(memguard.EnvHigh, "")
	t.Setenv(memguard.EnvSwap, "")
	rt := tmuxruntime.NewReadOnly()
	name, err := rt.CreateSession(tmuxruntime.CreateOpts{FreshName: true})
	if err != nil {
		t.Fatal(err)
	}
	pids := rt.PanePIDs(name)
	if len(pids) != 1 {
		t.Fatalf("expected one initial pane: %v", pids)
	}
	server, err := rt.TmuxOutput("display-message", "-t", "="+name+":", "-p", "#{pid}")
	if err != nil {
		t.Fatal(err)
	}
	serverPID, err := strconv.Atoi(strings.TrimSpace(server))
	if err != nil {
		t.Fatal(err)
	}
	serverScope := tmuxProcessScope(t, serverPID)
	serverLimits := tmuxPaneLimits(t, serverScope)
	originalScope := tmuxPaneScope(t, pids[0], serverScope)
	unlimited := [3]string{"max", "max", "max"}
	if got := tmuxPaneLimits(t, originalScope); got != unlimited {
		t.Fatalf("initial pane must be unlimited: %v", got)
	}
	target, err := rt.TmuxOutput("display-message", "-t", "="+name+":", "-p", "#{session_id}\t#{pane_id}")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, originalPane, ok := strings.Cut(strings.TrimSpace(target), "\t")
	if !ok {
		t.Fatalf("unexpected tmux target: %q", target)
	}
	for _, hook := range [][2]string{
		{"after-split-window", "display-message -p 'split hook diagnostic'"},
		{"after-new-window", "display-message -p -t " + originalPane + " '#{pane_pid}\t#{pid}'"},
	} {
		if out, err := rt.TmuxOutput("set-hook", "-t", sessionID, hook[0], hook[1]); err != nil {
			t.Fatalf("install %s: %s (%v)", hook[0], out, err)
		}
	}
	t.Log("split hook prints ordinary output and new-window hook prints the sibling PID and server PID")
	t.Setenv(memguard.EnvMax, "256M")

	web := func(action string) func() error {
		return func() error {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest("POST", "/", nil)
			(&API{}).runTmuxTerminalAction(ctx, name, action, "", "")
			if w.Code != 200 {
				t.Fatalf("Web %s returned %d: %s", action, w.Code, w.Body)
			}
			return nil
		}
	}
	want := [3]string{"201326592", "268435456", "67108864"}
	seen := map[string][3]string{originalScope: unlimited}
	for _, tc := range []struct {
		name   string
		create func() error
		limits [3]string
	}{
		{"web-split-right", web("split-right"), want},
		{"web-split-down", web("split-down"), want},
		{"web-new-window", web("new-window"), want},
		{"cli-pane-split", func() error { return session.PaneCmd(rt, []string{"split", name}, io.Discard) }, want},
		{"cli-window-new", func() error { return session.WindowCmd(rt, []string{"new", name}, io.Discard) }, want},
		{"cli-split-alias", func() error { return session.Split(rt, []string{"-h"}, io.Discard) }, want},
		{"cli-window-alias", func() error { return session.NewWindow(rt, []string{"receipt"}, io.Discard) }, want},
		{"cli-off", func() error {
			return session.NewWindow(rt, nil, io.Discard)
		}, unlimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.limits == unlimited {
				t.Setenv(memguard.EnvMax, "off")
			}
			previous := make(map[int]bool)
			for _, pid := range rt.PanePIDs(name) {
				previous[pid] = true
			}
			if err := tc.create(); err != nil {
				t.Fatal(err)
			}
			var newPanes []int
			for _, pid := range rt.PanePIDs(name) {
				if !previous[pid] {
					newPanes = append(newPanes, pid)
				}
			}
			if len(newPanes) != 1 {
				t.Fatalf("expected exactly one new pane, got %v", newPanes)
			}
			scope := tmuxPaneScope(t, newPanes[0], serverScope)
			if _, exists := seen[scope]; exists {
				t.Fatalf("new pane shares an existing scope")
			}
			if got := tmuxPaneLimits(t, scope); got != tc.limits {
				t.Errorf("new pane high/max/swap = %v, want %v", got, tc.limits)
			} else {
				t.Logf("new pane high/max/swap = %v", got)
			}
			for oldScope, limit := range seen {
				if got := tmuxPaneLimits(t, oldScope); got != limit {
					t.Errorf("existing pane limits changed from %v to %v", limit, got)
				}
			}
			seen[scope] = tmuxPaneLimits(t, scope)
			if got := tmuxPaneLimits(t, serverScope); got != serverLimits {
				t.Fatalf("tmux server limits changed from %v to %v", serverLimits, got)
			}
		})
	}
	t.Run("create-error", func(t *testing.T) {
		before := len(rt.PanePIDs(name))
		beforeLimits := make(map[string][3]string, len(seen))
		for scope := range seen {
			beforeLimits[scope] = tmuxPaneLimits(t, scope)
		}
		if err := session.PaneCmd(rt, []string{"split", name + "-missing"}, io.Discard); err == nil {
			t.Fatal("expected split of a missing session to fail")
		}
		if len(rt.PanePIDs(name)) != before {
			t.Fatal("failed creation changed the existing session")
		}
		for scope, limit := range beforeLimits {
			if got := tmuxPaneLimits(t, scope); got != limit {
				t.Errorf("failed creation changed existing scope limits from %v to %v", limit, got)
			}
		}
		if !t.Failed() {
			t.Log("failed creation left existing scope limits intact")
		}
	})
	if !t.Failed() {
		t.Log("existing pane and launcher server retained their original limits")
	}
}

func tmuxPaneScope(t *testing.T, pid int, serverScope string) string {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		scope := tmuxProcessScope(t, pid)
		if scope != serverScope && !strings.HasPrefix(serverScope, scope+"/") && strings.HasPrefix(filepath.Base(scope), "tmux-spawn-") {
			return scope
		}
	}
	t.Fatalf("pane %d has no dedicated tmux scope", pid)
	return ""
}

func tmuxProcessScope(t *testing.T, pid int) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup"))
	if err != nil {
		t.Fatal(err)
	}
	scope, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "0::")
	if !ok || !filepath.IsAbs(scope) {
		t.Fatalf("unexpected cgroup for PID %d: %q", pid, raw)
	}
	return scope
}

func tmuxPaneLimits(t *testing.T, scope string) [3]string {
	t.Helper()
	limits := [3]string{}
	for i, name := range []string{"memory.high", "memory.max", "memory.swap.max"} {
		value, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", scope, name))
		if err != nil {
			t.Fatal(err)
		}
		limits[i] = strings.TrimSpace(string(value))
	}
	return limits
}
