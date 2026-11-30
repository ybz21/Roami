package terminallog

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLegacyWriterPermissionScope(t *testing.T) {
	own, other := t.TempDir(), t.TempDir()
	dir, otherDir := filepath.Join(own, "logs"), filepath.Join(other, "logs")
	for _, path := range []string{dir, otherDir} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(other, "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(other, "missing")
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"cat", []string{"cat"}, true},
		{"cat", []string{"cat", filepath.Join(other, "result")}, false},
		{"sh", []string{"sh", "-c", "cat >> '" + filepath.Join(dir, "session.log") + "'"}, true},
		{"sh", []string{"sh", "-c", "cat >> '" + filepath.Join(otherDir, "session.log") + "'"}, false},
		{"sh", []string{"sh", "-c", "cat >> '" + filepath.Join(alias, "session.log") + "'"}, true},
		{"sh", []string{"sh", "-c", "cat >> '" + filepath.Join(missing, "session.log") + "'"}, true},
		{"roami-term", []string{"roami-term", "--instance-root", other}, false},
		{"custom-bin", []string{"custom-bin", "--instance-root=" + own, "--host-id", "host"}, true},
		{"roami-term", []string{"roami-term", "--instance-root=" + other, "--logs-dir", dir}, true},
		{"roami-term", []string{"roami-term", "--logs-dir", alias}, true},
		{"roami-term", []string{"roami-term", "--logs-dir", missing}, true},
		{"roami-term", []string{"roami-term"}, true},
		{"roami-term", []string{""}, false},
	}
	for _, c := range cases {
		if got := isLegacyLogCommand(c.name, c.args, dir); got != c.want {
			t.Errorf("legacy process %v = %v, want %v", c.args, got, c.want)
		}
	}
}

func TestLegacyWriterKeepsUnresolvedDirectories(t *testing.T) {
	dir := t.TempDir()
	parent := t.TempDir()
	writer := filepath.Join(parent, "logs")
	if err := os.Mkdir(writer, 0700); err != nil {
		t.Fatal(err)
	}
	if mayShareLogDir(writer, dir) {
		t.Fatal("distinct directory inodes should be excluded")
	}
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(writer, moved); err != nil {
		t.Fatal(err)
	}
	if !mayShareLogDir(writer, dir) || !mayShareLogDir(dir, writer) {
		t.Fatal("a renamed directory can still have a writer")
	}
	if err := os.Chmod(parent, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0700)
	// Privileged test users may be able to resolve the otherwise inaccessible path.
	if _, err := os.Stat(moved); os.IsPermission(err) {
		if !mayShareLogDir(moved, dir) || !mayShareLogDir(dir, moved) {
			t.Fatal("a permission error leaves directory identity unknown")
		}
	}
}

func TestPruneWithInaccessibleLegacyWriter(t *testing.T) {
	const name = "2026-1120-1000-000a.log"
	now := time.Now().Truncate(time.Second)
	old := now.Add(-96 * time.Hour)
	newLog := func(root string) string {
		t.Helper()
		path := filepath.Join(root, "logs", name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("old output"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ownRoot, otherRoot := t.TempDir(), t.TempDir()
	ownLog, otherLog := newLog(ownRoot), newLog(otherRoot)
	stopOther, _ := startHiddenLegacyWriter(t, otherRoot, otherLog)
	defer stopOther()

	sweep := func() (int, error) {
		return Prune(context.Background(), filepath.Dir(ownLog), now.Add(-72*time.Hour), func(context.Context, string) (Lifetime, error) {
			return Lifetime{Created: old.Add(-time.Hour), Ended: old.Add(time.Hour)}, nil
		})
	}
	if n, err := sweep(); n != 1 || err != nil {
		t.Fatalf("unrelated writer in a different instance: removed %d, err = %v", n, err)
	}
	ownLog = newLog(ownRoot)
	stopOwn, pid := startHiddenLegacyWriter(t, ownRoot, ownLog)
	if n, err := sweep(); n != 0 || err == nil || !strings.Contains(err.Error(), filepath.Join("/proc", strconv.Itoa(pid), "fd")) {
		t.Fatalf("inaccessible writer for this instance: removed %d, err = %v", n, err)
	}
	if b, err := os.ReadFile(ownLog); err != nil || string(b) != "old output" {
		t.Fatalf("writer's log = %q, %v", b, err)
	}

	stopOwn()
	if n, err := sweep(); n != 1 || err != nil {
		t.Fatalf("writer exited before the next pass: removed %d, err = %v", n, err)
	}
	if _, err := os.Stat(otherLog); err != nil {
		t.Fatalf("other instance's log: %v", err)
	}
}

func startHiddenLegacyWriter(t *testing.T, root, path string) (func(), int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestHiddenLegacyWriterProcess$", "--", "--instance-root", root, "--host-id", "fixture")
	cmd.Env = append(os.Environ(), "ROAMI_TEST_HIDDEN_LOG="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	stop := func() {
		if cmd.ProcessState != nil {
			return
		}
		_ = stdin.Close()
		_ = cmd.Wait()
		cancel()
	}
	t.Cleanup(stop)
	if got, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || got != "ready\n" {
		t.Fatalf("hidden writer did not start: %q, %v", got, err)
	}
	pid := cmd.Process.Pid
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	info, err := os.Stat(proc)
	if err != nil || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		t.Fatalf("fixture should have the same effective UID: %v", err)
	}
	if _, err = os.ReadDir(filepath.Join(proc, "fd")); err == nil {
		t.Skip("test runner can inspect non-dumpable children")
	} else if !os.IsPermission(err) {
		t.Fatalf("expected EACCES for same-UID child: %v", err)
	}
	return stop, pid
}

func TestHiddenLegacyWriterProcess(t *testing.T) {
	path := os.Getenv("ROAMI_TEST_HIDDEN_LOG")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
}
