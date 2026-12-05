package memguard

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestLegacyPaneScopeQuiescesBeforeStopping(t *testing.T) {
	if !isCgroup2Filesystem("/sys/fs/cgroup") {
		t.Skip("requires cgroup v2")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	// A reachable user bus does not imply the runner can create transient cgroups.
	probe := exec.CommandContext(ctx, "systemd-run", "--user", "--scope", "--quiet", "--collect", "--", "/bin/true")
	if output, err := probe.CombinedOutput(); err != nil {
		t.Skipf("requires transient user scopes: %v (%s)", err, bytes.TrimSpace(output))
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	unit := fmt.Sprintf("tmux-spawn-%x-%x-%x-%x-%x.scope", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	command := exec.CommandContext(ctx, "systemd-run", "--user", "--scope", "--quiet", "--collect", "--unit", unit, "--", "/bin/sleep", "12")
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = command.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	pid := command.Process.Pid
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for ScopeOf(pid) != unit {
		select {
		case <-done:
			t.Fatalf("the isolated legacy fixture exited: %v (%s)", waitErr, bytes.TrimSpace(diagnostics.Bytes()))
		case <-ctx.Done():
			t.Fatal("the isolated legacy fixture did not enter its scope")
		case <-ticker.C:
		}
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
	if err := ThawRecordedLegacyScope(path, "different-cgroup"); err == nil {
		t.Fatal("thawed a replaced scope")
	}
	if err := ThawRecordedLegacyScope(path, scope.Identity()); err != nil {
		t.Fatalf("roll back recorded freeze: %v", err)
	}
	wait := time.Now().Add(time.Second)
	for {
		frozen, err := scope.Frozen()
		if err != nil || time.Now().After(wait) {
			t.Fatalf("scope did not thaw: %v %v", frozen, err)
		}
		if !frozen {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := scope.Freeze(ctx); err != nil {
		t.Fatal(err)
	}
	if stopped, err := scope.StopFrozen(ctx); err != nil || !stopped {
		t.Fatalf("retire frozen scope: %v %v", stopped, err)
	}
	if ids, err := RecordedScopeProcesses(path); err != nil || len(ids) != 0 {
		t.Fatalf("fixture scope still populated: %v %v", ids, err)
	}
}
