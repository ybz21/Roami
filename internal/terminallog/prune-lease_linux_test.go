package terminallog

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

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
	stopOther, _ := startHiddenLegacyWriter(t, otherRoot, otherLog, filepath.Dir(otherLog))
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
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(ownLog), alias); err != nil {
		t.Fatal(err)
	}
	stopOwn, _ := startHiddenLegacyWriter(t, ownRoot, filepath.Join(alias, name), alias)
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(otherLog), alias); err != nil {
		t.Fatal(err)
	}
	if n, err := sweep(); n != 0 || err != nil {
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

func startHiddenLegacyWriter(t *testing.T, root, path, specDir string) (func(), int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestHiddenLegacyWriterProcess$", "--", "--instance-root", root, "--host-id", "fixture", "--logs-dir", specDir)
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

func TestPruneFinalRenameRetainsReplacement(t *testing.T) {
	dir := t.TempDir()
	const name = "2026-1120-1000-000a.log"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("expired"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := openLogDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := openForPrune(root, name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	expected, err := currentFile(root, name, f)
	if err != nil {
		t.Fatal(err)
	}

	// Replace the pathname after the final identity check, with the old inode still open.
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	removed, err := removePrunedLog(context.Background(), root, name, expected, f, "", nil, nil)
	if removed || err == nil {
		t.Fatalf("replacement was not rejected: removed %v, %v", removed, err)
	}
	for file, want := range map[string]string{path: "replacement", path + ".old": "expired"} {
		if file == path+".old" {
			_ = f.Close()
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != want {
			t.Fatalf("log %s = %q, %v", file, got, err)
		}
	}
}

func TestPruneLeaseBreakDoesNotSignalService(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-log")
	if err := os.WriteFile(path, []byte("log"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	notified := make(chan os.Signal, 1)
	signal.Notify(notified, syscall.SIGIO)
	defer signal.Stop(notified)
	if ok, err := acquirePruneLease(file); err != nil || !ok {
		t.Fatalf("lease = %v, %v", ok, err)
	}
	defer releasePruneLease(file)
	tid, err := leaseSignalThread()
	if err != nil {
		t.Fatal(err)
	}
	var owner leaseSignalOwner
	if _, _, errno := unix.Syscall(unix.SYS_FCNTL, file.Fd(), unix.F_GETOWN_EX, uintptr(unsafe.Pointer(&owner))); errno != 0 {
		t.Fatal(errno)
	}
	if owner.kind != leaseOwnerThread || owner.tid != tid {
		t.Fatalf("lease owner = %+v, want dedicated thread %d", owner, tid)
	}

	ready := make(chan error, 1)
	go func() {
		f, err := os.Open(path)
		if err == nil {
			err = f.Close()
		}
		ready <- err
	}()
	deadline := time.Now().Add(time.Second)
	for pruneLeaseIntact(file) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if pruneLeaseIntact(file) {
		t.Fatal("reader did not request a lease break")
	}
	status, err := os.ReadFile(fmt.Sprintf("/proc/self/task/%d/status", tid))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"SigPnd:", "SigBlk:"} {
		_, value, found := strings.Cut(string(status), field)
		line, _, _ := strings.Cut(value, "\n")
		mask, err := strconv.ParseUint(strings.TrimSpace(line), 16, 64)
		if !found || err != nil || mask&(1<<(unix.SIGIO-1)) == 0 {
			t.Fatalf("thread %d %s = %q, expected SIGIO", tid, field, line)
		}
	}
	select {
	case <-notified:
		t.Fatal("lease notification reached the service signal handler")
	default:
	}
	start := time.Now()
	releasePruneLease(file)
	select {
	case err := <-ready:
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("blocked reader released in %s", time.Since(start))
	case <-time.After(250 * time.Millisecond):
		t.Fatal("reader stayed blocked after releasing the lease")
	}
	select {
	case <-notified:
		t.Fatal("lease sent a delayed SIGIO")
	case <-time.After(20 * time.Millisecond):
	}
	if err := unix.Kill(os.Getpid(), unix.SIGIO); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notified:
	case <-time.After(time.Second):
		t.Fatal("normal SIGIO delivery was altered")
	}
}

func TestRotationPreservesArchiveStillHeldByLegacyWriter(t *testing.T) {
	dir := t.TempDir()
	store := &Writers{Dir: dir}
	w := openWriter(t, store, "session", 8)
	write(t, w, "archived")
	write(t, w, "previous")
	legacy, err := os.OpenFile(filepath.Join(dir, "session.log.1"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	write(t, w, "latest")
	write(t, legacy, "+")

	saved, err := filepath.Glob(filepath.Join(dir, ".terminal-log-*", "session.log.1"))
	if err != nil || len(saved) != 1 {
		t.Fatalf("preserved archive = %v, %v", saved, err)
	}
	b, err := os.ReadFile(saved[0])
	if err != nil || string(b) != "archived+" {
		t.Fatalf("preserved archive = %q, %v", b, err)
	}
	if b, err := Tail(filepath.Join(dir, "session.log"), 2); err != nil || string(b) != "previouslatest" {
		t.Fatalf("active tail = %q, %v", b, err)
	}
}
