package memguard

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLegacyPaneScopeQuiescesBeforeStopping(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Run() != nil {
		t.Skip("requires a user systemd instance")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	unit := fmt.Sprintf("tmux-spawn-%x-%x-%x-%x-%x.scope", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	pidFile := filepath.Join(t.TempDir(), "pane.pid")
	command := exec.CommandContext(ctx, "systemd-run", "--user", "--scope", "--quiet", "--collect", "--unit", unit,
		"/bin/sh", "-c", `printf '%s' "$$" > "$1"; exec /bin/sleep 12`, "sh", pidFile)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	defer func() {
		cancel()
		<-done
	}()
	var pid int
	for pid == 0 && ctx.Err() == nil {
		if raw, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		}
		if pid == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if pid == 0 {
		t.Fatal("the isolated legacy fixture did not start")
	}
	path, _, err := ScopeProcesses(pid)
	if err != nil || filepath.Base(path) != unit {
		t.Fatalf("fixture scope: %s %v", path, err)
	}
	verify := func(pids []int) bool { return len(pids) == 1 && pids[0] == pid }
	if unexpected, err := OpenLegacyPaneScope(path, func([]int) bool { return false }); err == nil {
		unexpected.Close()
		t.Fatal("invalid scope membership was accepted")
	}
	scope, err := OpenLegacyPaneScope(path, verify)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	if err := scope.Freeze(ctx); err != nil {
		t.Fatal(err)
	}
	if frozen, err := scope.Frozen(); err != nil || !frozen {
		t.Fatalf("scope not frozen: %v %v", frozen, err)
	}
	if err := scope.VerifyMembers(verify); err != nil {
		t.Fatal(err)
	}
	if stopped, err := scope.StopFrozen(ctx); err != nil || !stopped {
		t.Fatalf("retire frozen scope: %v %v", stopped, err)
	}
	if ids, err := RecordedScopeProcesses(path); err != nil || len(ids) != 0 {
		t.Fatalf("fixture scope still populated: %v %v", ids, err)
	}
}
