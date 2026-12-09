//go:build linux

package agentstartup

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/terminal"
	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

func TestMain(m *testing.M) {
	if os.Getenv("ROAMI_TEST_AGY_HELPER") == "1" {
		runTestAgyHelper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runTestAgyHelper() {
	var opened []*os.File
	defer func() {
		for _, f := range opened {
			_ = f.Close()
		}
	}()
	if raw := strings.TrimSpace(os.Getenv("ROAMI_TEST_AGY_LOCK_PATHS")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p == "" {
				continue
			}
			f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0600)
			if err != nil {
				os.Exit(2)
			}
			if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
				os.Exit(3)
			}
			opened = append(opened, f)
		}
	}
	if raw := strings.TrimSpace(os.Getenv("ROAMI_TEST_AGY_OPEN_PATHS")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p == "" {
				continue
			}
			f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0600)
			if err != nil {
				os.Exit(4)
			}
			opened = append(opened, f)
		}
	}
	if ready := os.Getenv("ROAMI_TEST_AGY_READY_FILE"); ready != "" {
		_ = os.WriteFile(ready, []byte(strconv.Itoa(os.Getpid())), 0600)
	}
	// Block until parent closes stdin or kills the helper.
	buf := make([]byte, 1)
	_, _ = os.Stdin.Read(buf)
}

func makeAgyHelperLink(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "agy")
	if err := os.Symlink(exe, bin); err != nil {
		t.Fatal(err)
	}
	return bin
}

type helperProc struct {
	cmd   *exec.Cmd
	stdin *os.File
}

func startFakeAgy(t *testing.T, bin, dir string, args []string, lockPaths, openPaths []string) *helperProc {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Stdin = pr
	cmd.Env = append(os.Environ(),
		"ROAMI_TEST_AGY_HELPER=1",
		"ROAMI_TEST_AGY_READY_FILE="+ready,
		"ROAMI_TEST_AGY_LOCK_PATHS="+strings.Join(lockPaths, ","),
		"ROAMI_TEST_AGY_OPEN_PATHS="+strings.Join(openPaths, ","),
	)
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		t.Fatal(err)
	}
	_ = pr.Close()
	t.Cleanup(func() {
		_ = pw.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			return &helperProc{cmd: cmd, stdin: pw}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("fake agy helper did not become ready")
	return nil
}

func setupSafeAntigravityHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{
		filepath.Join(home, ".gemini"),
		filepath.Join(home, ".gemini", "antigravity-cli"),
		filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		filepath.Join(home, ".gemini", "antigravity-cli", "presence"),
		filepath.Join(home, ".gemini", "antigravity-cli", "conversations"),
	} {
		if err := os.MkdirAll(sub, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(sub, 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	return home
}

func writeTestTranscript(t *testing.T, home, id, content string) string {
	t.Helper()
	logs := filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "brain", id),
		filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated"),
		logs,
	} {
		if err := os.Chmod(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(logs, "transcript.jsonl")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseAntigravityArgs(t *testing.T) {
	const u1 = "88a9e8ea-c52c-4a89-82c2-66ab5c93acdb"
	const u2 = "b62521c5-5e6f-4db6-820b-83bd888a93af"
	cases := []struct {
		name        string
		args        []string
		interactive bool
		resumeID    string
		invalid     bool
	}{
		{"bare agy", []string{"/home/ai/.local/bin/agy"}, true, "", false},
		{"resume flag", []string{"agy", "--resume", u1}, true, u1, false},
		{"conversation flag", []string{"agy", "--conversation", u1}, true, u1, false},
		{"short r flag", []string{"agy", "-r", u1}, true, u1, false},
		{"conversation-id equals", []string{"agy", "--conversation-id=" + u1}, true, u1, false},
		{"prompt cannot spoof resume", []string{"agy", "--prompt-interactive", "--resume " + u1}, true, "", false},
		{"invalid resume uuid", []string{"agy", "--resume", "../etc/passwd"}, true, "", true},
		{"conflicting resume uuids", []string{"agy", "--resume", u1, "--conversation", u2}, true, "", true},
		{"print mode non-interactive", []string{"agy", "--print", "hello"}, false, "", false},
		{"short print non-interactive", []string{"agy", "-p", "hello"}, false, "", false},
		{"mcp subcommand non-interactive", []string{"agy", "mcp", "list"}, false, "", false},
		{"acp subcommand non-interactive", []string{"agy", "acp"}, false, "", false},
		{"positional prompt after flag not subcommand", []string{"agy", "--dangerously-skip-permissions", "--prompt-interactive", "mcp"}, true, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseAntigravityArgs(tc.args)
			if got.interactive != tc.interactive || got.resumeID != tc.resumeID || got.resumeInvalid != tc.invalid {
				t.Fatalf("parseAntigravityArgs(%q) = %+v, want interactive=%t resume=%q invalid=%t",
					tc.args, got, tc.interactive, tc.resumeID, tc.invalid)
			}
		})
	}
}

func TestResolveAntigravityConversationRelayPriority(t *testing.T) {
	home := setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	const relayID = "88a9e8ea-c52c-4a89-82c2-66ab5c93acdb"
	const otherID = "b62521c5-5e6f-4db6-820b-83bd888a93af"

	lockDir := t.TempDir()
	if err := os.Chmod(lockDir, 0700); err != nil {
		t.Fatal(err)
	}
	agyDir := filepath.Join(lockDir, "antigravity")
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := hex.EncodeToString([]byte("0123456789abcdef"))
	fifoPath := filepath.Join(agyDir, attempt+antigravityLogSuffix)
	lockPath := filepath.Join(home, ".gemini", "antigravity-cli", "presence", otherID+".lock")

	proc := startFakeAgy(t, bin, t.TempDir(), []string{"--log-file", fifoPath, "--prompt-interactive", "hi"}, []string{lockPath}, nil)
	inspector := terminal.UnixBackend{}
	procID, err := inspector.ProcessIdentity(proc.cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	selfID, err := inspector.ProcessIdentity(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	want := AntigravityConversation{
		Process:    procID,
		Observer:   selfID,
		Home:       home,
		ID:         relayID,
		Generation: 3,
	}
	bindingPath := filepath.Join(agyDir, attempt+antigravityBindingSuffix)
	if err := writeAntigravityConversation(bindingPath, want); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bindingPath, 0600); err != nil {
		t.Fatal(err)
	}

	got, ok := ResolveAntigravityConversation(lockDir, proc.cmd.Process.Pid, AntigravityResolveOptions{
		ManagedID: otherID,
	})
	if !ok || got != want {
		t.Fatalf("relay priority got (%+v, %t), want (%+v, true)", got, ok, want)
	}
}

func TestResolveAntigravityConversationManagedVsLiveFDAndResumeConflicts(t *testing.T) {
	home := setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	const managedID = "11111111-1111-4111-8111-111111111111"
	const resumeID = "33333333-3333-4333-8333-333333333333"
	const liveLockID = "44444444-4444-4444-8444-444444444444"

	bare := startFakeAgy(t, bin, t.TempDir(), nil, nil, nil)

	// Without any relay/FD/managed/resume proof, a bare agy fails closed (no empty-ID binding).
	if got, ok := ResolveAntigravityConversation("", bare.cmd.Process.Pid, AntigravityResolveOptions{}); ok {
		t.Fatalf("expected bare agy without conversation proof to fail closed, got %+v", got)
	}

	// Host-verified ManagedID binds when there is no live FD and no conflicting CLI arg.
	got, ok := ResolveAntigravityConversation("", bare.cmd.Process.Pid, AntigravityResolveOptions{
		Managed:   true,
		ManagedID: managedID,
	})
	if !ok || got.ID != managedID || got.Home != home {
		t.Fatalf("managed binding got (%+v, %t), want ID %q", got, ok, managedID)
	}

	// Managed identity verification failure must fail closed.
	if _, ok := ResolveAntigravityConversation("", bare.cmd.Process.Pid, AntigravityResolveOptions{
		Managed:       true,
		ManagedFailed: true,
	}); ok {
		t.Fatal("expected managed failure to fail closed")
	}

	// Explicit --resume binds when no live FD exists and ManagedID is absent.
	resumed := startFakeAgy(t, bin, t.TempDir(), []string{"--resume", resumeID}, nil, nil)
	got, ok = ResolveAntigravityConversation("", resumed.cmd.Process.Pid, AntigravityResolveOptions{})
	if !ok || got.ID != resumeID {
		t.Fatalf("resume binding got (%+v, %t), want ID %q", got, ok, resumeID)
	}

	// ManagedID conflicting with explicit --resume (and no live FD to arbitrate) must fail closed.
	if got, ok := ResolveAntigravityConversation("", resumed.cmd.Process.Pid, AntigravityResolveOptions{
		Managed:   true,
		ManagedID: managedID,
	}); ok {
		t.Fatalf("expected ManagedID vs --resume conflict to fail closed, got %+v", got)
	}

	// Active presence FLOCK overrides BOTH stale ManagedID and stale startup --conversation.
	lockPath := filepath.Join(home, ".gemini", "antigravity-cli", "presence", liveLockID+".lock")
	switched := startFakeAgy(t, bin, t.TempDir(), []string{"--conversation", resumeID}, []string{lockPath}, nil)
	got, ok = ResolveAntigravityConversation("", switched.cmd.Process.Pid, AntigravityResolveOptions{
		Managed:   true,
		ManagedID: managedID,
	})
	if !ok || got.ID != liveLockID {
		t.Fatalf("live lock must win over stale ManagedID/--conversation: got (%+v, %t), want ID %q", got, ok, liveLockID)
	}

	// Non-interactive agy invocations must fail closed.
	printProc := startFakeAgy(t, bin, t.TempDir(), []string{"--print", "hi"}, nil, nil)
	if _, ok := ResolveAntigravityConversation("", printProc.cmd.Process.Pid, AntigravityResolveOptions{ManagedID: managedID}); ok {
		t.Fatal("expected non-interactive --print process to fail closed")
	}
}

func TestResolveAntigravityConversationPresenceLockIsolationAndSafety(t *testing.T) {
	home := setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	workDir := t.TempDir()
	const idA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const idB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

	lockA := filepath.Join(home, ".gemini", "antigravity-cli", "presence", idA+".lock")
	lockB := filepath.Join(home, ".gemini", "antigravity-cli", "presence", idB+".lock")

	// Two concurrent manual agy processes in the SAME directory each bind strictly to their own lock.
	procA := startFakeAgy(t, bin, workDir, nil, []string{lockA}, nil)
	procB := startFakeAgy(t, bin, workDir, nil, []string{lockB}, nil)

	gotA, okA := FindAntigravityConversation("", procA.cmd.Process.Pid)
	gotB, okB := FindAntigravityConversation("", procB.cmd.Process.Pid)
	if !okA || gotA.ID != idA {
		t.Fatalf("procA got (%+v, %t), want %q", gotA, okA, idA)
	}
	if !okB || gotB.ID != idB {
		t.Fatalf("procB got (%+v, %t), want %q", gotB, okB, idB)
	}
	if gotA.Process == gotB.Process {
		t.Fatal("distinct processes returned identical process token")
	}

	// One agy holding TWO presence locks is ambiguous -> fail closed.
	const idC = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	const idD = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	lockC := filepath.Join(home, ".gemini", "antigravity-cli", "presence", idC+".lock")
	lockD := filepath.Join(home, ".gemini", "antigravity-cli", "presence", idD+".lock")
	ambig := startFakeAgy(t, bin, workDir, nil, []string{lockC, lockD}, nil)
	if _, ok := FindAntigravityConversation("", ambig.cmd.Process.Pid); ok {
		t.Fatal("expected multiple presence locks on one process to fail closed")
	}

	// Group-writable lock file must be rejected fail-closed.
	if err := os.Chmod(lockA, 0660); err != nil {
		t.Fatal(err)
	}
	if _, ok := FindAntigravityConversation("", procA.cmd.Process.Pid); ok {
		t.Fatal("expected group-writable presence lock file to fail closed")
	}
	if err := os.Chmod(lockA, 0600); err != nil {
		t.Fatal(err)
	}

	// Group-writable presence directory must be rejected fail-closed.
	presenceDir := filepath.Join(home, ".gemini", "antigravity-cli", "presence")
	if err := os.Chmod(presenceDir, 0775); err != nil {
		t.Fatal(err)
	}
	if _, ok := FindAntigravityConversation("", procA.cmd.Process.Pid); ok {
		t.Fatal("expected group-writable presence directory to fail closed")
	}
	if err := os.Chmod(presenceDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Symlinked presence directory must fail closed.
	movedPresence := filepath.Join(home, ".gemini", "antigravity-cli", "presence-real")
	if err := os.Rename(presenceDir, movedPresence); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(movedPresence, presenceDir); err != nil {
		t.Fatal(err)
	}
	if gotSymlink, okSymlink := FindAntigravityConversation("", procA.cmd.Process.Pid); okSymlink {
		t.Fatalf("expected symlinked presence directory to fail closed: got %+v", gotSymlink)
	}
	if err := os.Remove(presenceDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(movedPresence, presenceDir); err != nil {
		t.Fatal(err)
	}
}

func TestResolveAntigravityConversationOpenDBFallback(t *testing.T) {
	home := setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	const idA = "12121212-1212-4121-8121-121212121212"
	const idB = "34343434-3434-4343-8343-343434343434"

	dbA := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", idA+".db")
	dbB := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", idB+".db")
	procSingle := startFakeAgy(t, bin, t.TempDir(), nil, nil, []string{dbA})
	got, ok := FindAntigravityConversation("", procSingle.cmd.Process.Pid)
	if !ok || got.ID != idA {
		t.Fatalf("single open db got (%+v, %t), want %q", got, ok, idA)
	}

	procMulti := startFakeAgy(t, bin, t.TempDir(), nil, nil, []string{dbA, dbB})
	if _, ok := FindAntigravityConversation("", procMulti.cmd.Process.Pid); ok {
		t.Fatal("expected multiple open conversation DBs to fail closed")
	}
}

func TestResolveAntigravityConversationDoesNotGuessFromWorkspaceSummary(t *testing.T) {
	home := setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	workDir := t.TempDir()
	const convID = "55555555-5555-4555-8555-555555555555"

	writeTestTranscript(t, home, convID, `{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"hi"}`+"\n")

	dbPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		workspace_uris TEXT NOT NULL,
		last_modified_time TEXT NOT NULL,
		parent_conversation_id TEXT NOT NULL DEFAULT '',
		killed NUMERIC NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatal(err)
	}
	uri := fmt.Sprintf(`["%s"]`, (&url.URL{Scheme: "file", Path: workDir}).String())
	now := time.Now().UTC().Add(time.Second).Format(time.RFC3339Nano)
	if _, err := db.Exec(`INSERT INTO conversation_summaries (conversation_id, workspace_uris, last_modified_time) VALUES (?, ?, ?)`,
		convID, uri, now); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dbPath, 0644); err != nil {
		t.Fatal(err)
	}

	// Even with a single agy in workDir and a matching recent summary row, discovery must NEVER guess from summary DB.
	proc := startFakeAgy(t, bin, workDir, nil, nil, nil)
	if got, ok := FindAntigravityConversation("", proc.cmd.Process.Pid); ok {
		t.Fatalf("expected summary-only bare agy to fail closed without guessing, got %+v", got)
	}
}

func TestResolveAntigravityConversationRejectsMultipleAgyInSamePane(t *testing.T) {
	setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	readyDir := t.TempDir()
	ready1 := filepath.Join(readyDir, "ready1")
	ready2 := filepath.Join(readyDir, "ready2")

	// Keep-alive pipe prevents either child agy from hitting EOF and exiting before the check runs.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(
		`ROAMI_TEST_AGY_HELPER=1 ROAMI_TEST_AGY_READY_FILE=%q %q <&3 &
ROAMI_TEST_AGY_HELPER=1 ROAMI_TEST_AGY_READY_FILE=%q %q <&3 &
wait`,
		ready1, bin, ready2, bin,
	)
	cmd := exec.Command("sh", "-c", script)
	cmd.ExtraFiles = []*os.File{pr}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		t.Fatal(err)
	}
	_ = pr.Close()
	pgid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = pw.Close()
		_ = unix.Kill(-pgid, unix.SIGKILL)
		_ = cmd.Wait()
	})

	waitReadyPID := func(path string) int {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
				pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
				if convErr == nil && pid > 0 {
					return pid
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("helper did not become ready: %s", path)
		return 0
	}
	pid1 := waitReadyPID(ready1)
	pid2 := waitReadyPID(ready2)
	if unix.Kill(pid1, 0) != nil || unix.Kill(pid2, 0) != nil {
		t.Fatalf("expected both agy helpers (%d, %d) alive simultaneously", pid1, pid2)
	}
	if got, ok := FindAntigravityConversation("", cmd.Process.Pid); ok {
		t.Fatalf("expected pane with two live agy processes to fail closed, got %+v", got)
	}
}

type fakeDirEntry string

func (e fakeDirEntry) Name() string               { return string(e) }
func (e fakeDirEntry) IsDir() bool                { return false }
func (e fakeDirEntry) Type() fs.FileMode          { return 0 }
func (e fakeDirEntry) Info() (fs.FileInfo, error) { return nil, os.ErrInvalid }

func makeSyntheticProcFS(home, convID string) antigravityProcFS {
	const panePID = 100
	const agyPID = 200
	const lockIno uint64 = 424242
	lockTarget := filepath.Join(home, ".gemini", "antigravity-cli", "presence", convID+".lock")
	fdinfo := fmt.Sprintf("pos:\t0\nino:\t%d\nlock:\t1: FLOCK  ADVISORY  WRITE %d 103:02:%d 0 EOF\n", lockIno, agyPID, lockIno)

	return antigravityProcFS{
		processIdentity: func(pid int) (string, error) {
			switch pid {
			case panePID:
				return "linux:100:1000", nil
			case agyPID:
				return "linux:200:2000", nil
			default:
				return "", os.ErrNotExist
			}
		},
		pidfdOpen:  func(int) (int, error) { return -1, unix.ENOSYS },
		pidfdAlive: func(int) bool { return true },
		ownsProc: func(procDir string) (bool, error) {
			if procDir == "/proc/100" || procDir == "/proc/200" {
				return true, nil
			}
			return false, os.ErrNotExist
		},
		readFile: func(path string) ([]byte, error) {
			switch path {
			case "/proc/100/stat":
				return []byte("100 (bash) S 1 0 0\n"), nil
			case "/proc/100/cmdline":
				return []byte("/bin/bash\x00"), nil
			case "/proc/100/task/100/children":
				return []byte("200\n"), nil
			case "/proc/200/stat":
				return []byte("200 (agy) S 100 0 0\n"), nil
			case "/proc/200/cmdline":
				return []byte("/home/ai/.local/bin/agy\x00"), nil
			case "/proc/200/fdinfo/7":
				return []byte(fdinfo), nil
			default:
				return nil, os.ErrNotExist
			}
		},
		readDir: func(path string) ([]os.DirEntry, error) {
			switch path {
			case "/proc/100/task":
				return []os.DirEntry{fakeDirEntry("100")}, nil
			case "/proc/200/fd":
				return []os.DirEntry{fakeDirEntry("7")}, nil
			default:
				return nil, os.ErrNotExist
			}
		},
		readlink: func(path string) (string, error) {
			if path == "/proc/200/fd/7" {
				return lockTarget, nil
			}
			return "", os.ErrNotExist
		},
		openSafeDir: func(string, ...string) (int, error) { return -1, nil },
		statSafeFile: func(_ int, name string) (unix.Stat_t, error) {
			if name == convID+".lock" {
				return unix.Stat_t{Ino: lockIno}, nil
			}
			return unix.Stat_t{}, os.ErrNotExist
		},
		userHomeDir: func() (string, error) { return home, nil },
	}
}

func TestResolveAntigravityConversationRejectsPIDReuseAndLineageDrift(t *testing.T) {
	const home = "/home/test-user"
	const convID = "88a9e8ea-c52c-4a89-82c2-66ab5c93acdb"

	// Baseline synthetic procfs resolves cleanly.
	base := makeSyntheticProcFS(home, convID)
	got, ok := resolveAntigravityConversationWithFS(base, "", 100, AntigravityResolveOptions{})
	if !ok || got.ID != convID || got.Process != "linux:200:2000" {
		t.Fatalf("baseline synthetic resolve got (%+v, %t), want ID %q", got, ok, convID)
	}

	t.Run("PID reused after tree discovery", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convID)
		agyCalls := 0
		pfs.processIdentity = func(pid int) (string, error) {
			if pid == 100 {
				return "linux:100:1000", nil
			}
			if pid == 200 {
				agyCalls++
				// Original agy exits and PID 200 is recycled by another session's agy before FD scan finishes.
				if agyCalls >= 4 {
					return "linux:200:9999", nil
				}
				return "linux:200:2000", nil
			}
			return "", os.ErrNotExist
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{}); ok {
			t.Fatalf("expected PID reuse to fail closed, got %+v", got)
		}
	})

	t.Run("parent lineage broken after discovery", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convID)
		statReads := 0
		origRead := pfs.readFile
		pfs.readFile = func(path string) ([]byte, error) {
			if path == "/proc/200/stat" {
				statReads++
				if statReads >= 2 {
					// PID 200 now belongs to a different parent session 999.
					return []byte("200 (agy) S 999 0 0\n"), nil
				}
			}
			return origRead(path)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{}); ok {
			t.Fatalf("expected broken parent lineage to fail closed, got %+v", got)
		}
	})

	t.Run("pidfd reports process reaped", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convID)
		aliveChecks := 0
		pfs.pidfdOpen = func(int) (int, error) { return 999, nil }
		pfs.pidfdAlive = func(int) bool {
			aliveChecks++
			return aliveChecks == 1
		}
		// Prevent closing synthetic fd 999 by overriding close behavior via pidfd=-1? No, test with a real pipe fd!
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_ = pw.Close()
		fdNum := int(pr.Fd())
		dupFD, err := unix.Dup(fdNum)
		_ = pr.Close()
		if err != nil {
			t.Fatal(err)
		}
		pfs.pidfdOpen = func(int) (int, error) { return dupFD, nil }
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{}); ok {
			t.Fatalf("expected dead pidfd to fail closed, got %+v", got)
		}
	})
}

func TestResolveAntigravityConversationProcAndFDFaultInjectionFailClosed(t *testing.T) {
	const home = "/home/test-user"
	const convA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const convB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	ioErr := errors.New("injected proc I/O error")

	t.Run("sibling cmdline read error fails closed", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		origOwns := pfs.ownsProc
		pfs.ownsProc = func(dir string) (bool, error) {
			if dir == "/proc/201" {
				return true, nil
			}
			return origOwns(dir)
		}
		origID := pfs.processIdentity
		pfs.processIdentity = func(pid int) (string, error) {
			if pid == 201 {
				return "linux:201:2010", nil
			}
			return origID(pid)
		}
		origRead := pfs.readFile
		pfs.readFile = func(path string) ([]byte, error) {
			switch path {
			case "/proc/100/task/100/children":
				return []byte("200 201\n"), nil
			case "/proc/201/stat":
				return []byte("201 (unknown) S 100 0 0\n"), nil
			case "/proc/201/cmdline":
				return nil, ioErr
			default:
				return origRead(path)
			}
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{ManagedID: convA}); ok {
			t.Fatalf("expected sibling cmdline error to fail closed without fallback, got %+v", got)
		}
	})

	t.Run("task children read error fails closed", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		origRead := pfs.readFile
		pfs.readFile = func(path string) ([]byte, error) {
			if path == "/proc/100/task/100/children" {
				return nil, ioErr
			}
			return origRead(path)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{ManagedID: convA}); ok {
			t.Fatalf("expected task children error to fail closed, got %+v", got)
		}
	})

	t.Run("fd ReadDir error fails closed without falling back to ManagedID", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		origReadDir := pfs.readDir
		pfs.readDir = func(path string) ([]os.DirEntry, error) {
			if path == "/proc/200/fd" {
				return nil, ioErr
			}
			return origReadDir(path)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{Managed: true, ManagedID: convA}); ok {
			t.Fatalf("expected fd ReadDir error to fail closed without ManagedID fallback, got %+v", got)
		}
	})

	t.Run("single unreadable fd readlink prevents false-unique lock", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		origReadDir := pfs.readDir
		pfs.readDir = func(path string) ([]os.DirEntry, error) {
			if path == "/proc/200/fd" {
				return []os.DirEntry{fakeDirEntry("7"), fakeDirEntry("8")}, nil
			}
			return origReadDir(path)
		}
		origLink := pfs.readlink
		pfs.readlink = func(path string) (string, error) {
			if path == "/proc/200/fd/8" {
				return "", os.ErrPermission
			}
			return origLink(path)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{ManagedID: convA}); ok {
			t.Fatalf("expected unreadable sibling fd readlink to fail closed, got %+v", got)
		}
	})

	t.Run("second presence lock fdinfo error prevents false-unique lock", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		origReadDir := pfs.readDir
		pfs.readDir = func(path string) ([]os.DirEntry, error) {
			if path == "/proc/200/fd" {
				return []os.DirEntry{fakeDirEntry("7"), fakeDirEntry("8")}, nil
			}
			return origReadDir(path)
		}
		origLink := pfs.readlink
		pfs.readlink = func(path string) (string, error) {
			if path == "/proc/200/fd/8" {
				return filepath.Join(home, ".gemini", "antigravity-cli", "presence", convB+".lock"), nil
			}
			return origLink(path)
		}
		origStat := pfs.statSafeFile
		pfs.statSafeFile = func(fd int, name string) (unix.Stat_t, error) {
			if name == convB+".lock" {
				return unix.Stat_t{Ino: 535353}, nil
			}
			return origStat(fd, name)
		}
		origRead := pfs.readFile
		pfs.readFile = func(path string) ([]byte, error) {
			if path == "/proc/200/fdinfo/8" {
				return nil, ioErr
			}
			return origRead(path)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{ManagedID: convA}); ok {
			t.Fatalf("expected second lock fdinfo error to fail closed, got %+v", got)
		}
	})
}

func TestResolveAntigravityConversationDeletedFDFailClosed(t *testing.T) {
	home := t.TempDir()
	const convA = "77777777-7777-4777-8777-777777777771"
	const convB = "77777777-7777-4777-8777-777777777772"
	presenceDir := filepath.Join(home, ".gemini", "antigravity-cli", "presence")
	convDir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")

	t.Run("live lock A with deleted lock B fails closed as unknown", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		origReadDir := pfs.readDir
		pfs.readDir = func(path string) ([]os.DirEntry, error) {
			if path == "/proc/200/fd" {
				return []os.DirEntry{fakeDirEntry("7"), fakeDirEntry("8")}, nil
			}
			return origReadDir(path)
		}
		origLink := pfs.readlink
		pfs.readlink = func(path string) (string, error) {
			if path == "/proc/200/fd/8" {
				return filepath.Join(presenceDir, convB+".lock (deleted)"), nil
			}
			return origLink(path)
		}
		if id, state := detectAntigravityFDConversation(pfs, 200, home); state != antigravityDiscoveryUnknown || id != "" {
			t.Fatalf("expected unknown state for live lock A + deleted lock B, got (%q, %v)", id, state)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{}); ok {
			t.Fatalf("expected live lock A + deleted lock B to fail closed, got %+v", got)
		}
	})

	t.Run("live conversation DB A with deleted conversation DB B fails closed as unknown", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		origReadDir := pfs.readDir
		pfs.readDir = func(path string) ([]os.DirEntry, error) {
			if path == "/proc/200/fd" {
				return []os.DirEntry{fakeDirEntry("7"), fakeDirEntry("8")}, nil
			}
			return origReadDir(path)
		}
		pfs.readlink = func(path string) (string, error) {
			switch path {
			case "/proc/200/fd/7":
				return filepath.Join(convDir, convA+".db"), nil
			case "/proc/200/fd/8":
				return filepath.Join(convDir, convB+".db (deleted)"), nil
			default:
				return "", os.ErrNotExist
			}
		}
		pfs.statSafeFile = func(_ int, name string) (unix.Stat_t, error) {
			if name == convA+".db" {
				return unix.Stat_t{Ino: 424242}, nil
			}
			return unix.Stat_t{}, os.ErrNotExist
		}
		if id, state := detectAntigravityFDConversation(pfs, 200, home); state != antigravityDiscoveryUnknown || id != "" {
			t.Fatalf("expected unknown state for live DB A + deleted DB B, got (%q, %v)", id, state)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{}); ok {
			t.Fatalf("expected live DB A + deleted DB B to fail closed, got %+v", got)
		}
	})

	t.Run("live lock A with deleted conversation DB B fails closed as unknown", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		origReadDir := pfs.readDir
		pfs.readDir = func(path string) ([]os.DirEntry, error) {
			if path == "/proc/200/fd" {
				return []os.DirEntry{fakeDirEntry("7"), fakeDirEntry("8")}, nil
			}
			return origReadDir(path)
		}
		origLink := pfs.readlink
		pfs.readlink = func(path string) (string, error) {
			if path == "/proc/200/fd/8" {
				return filepath.Join(convDir, convB+".db (deleted)"), nil
			}
			return origLink(path)
		}
		if id, state := detectAntigravityFDConversation(pfs, 200, home); state != antigravityDiscoveryUnknown || id != "" {
			t.Fatalf("expected unknown state for live lock A + deleted DB B, got (%q, %v)", id, state)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{}); ok {
			t.Fatalf("expected live lock A + deleted DB B to fail closed, got %+v", got)
		}
	})

	t.Run("deleted lock B does not fall back to ManagedID or --resume A", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		pfs.readlink = func(path string) (string, error) {
			if path == "/proc/200/fd/7" {
				return filepath.Join(presenceDir, convB+".lock (deleted)"), nil
			}
			return "", os.ErrNotExist
		}
		origRead := pfs.readFile
		pfs.readFile = func(path string) ([]byte, error) {
			if path == "/proc/200/cmdline" {
				return []byte("/home/ai/.local/bin/agy\x00--resume\x00" + convA + "\x00"), nil
			}
			return origRead(path)
		}
		if id, state := detectAntigravityFDConversation(pfs, 200, home); state != antigravityDiscoveryUnknown || id != "" {
			t.Fatalf("expected unknown state for deleted lock B, got (%q, %v)", id, state)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{Managed: true, ManagedID: convA}); ok {
			t.Fatalf("expected deleted lock B not to fall back to ManagedID A, got %+v", got)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{}); ok {
			t.Fatalf("expected deleted lock B not to fall back to --resume A, got %+v", got)
		}
	})

	t.Run("deleted conversation DB B does not fall back to ManagedID or --resume A", func(t *testing.T) {
		pfs := makeSyntheticProcFS(home, convA)
		pfs.readlink = func(path string) (string, error) {
			if path == "/proc/200/fd/7" {
				return filepath.Join(convDir, convB+".db (deleted)"), nil
			}
			return "", os.ErrNotExist
		}
		origRead := pfs.readFile
		pfs.readFile = func(path string) ([]byte, error) {
			if path == "/proc/200/cmdline" {
				return []byte("/home/ai/.local/bin/agy\x00--resume\x00" + convA + "\x00"), nil
			}
			return origRead(path)
		}
		if id, state := detectAntigravityFDConversation(pfs, 200, home); state != antigravityDiscoveryUnknown || id != "" {
			t.Fatalf("expected unknown state for deleted DB B, got (%q, %v)", id, state)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{Managed: true, ManagedID: convA}); ok {
			t.Fatalf("expected deleted DB B not to fall back to ManagedID A, got %+v", got)
		}
		if got, ok := resolveAntigravityConversationWithFS(pfs, "", 100, AntigravityResolveOptions{}); ok {
			t.Fatalf("expected deleted DB B not to fall back to --resume A, got %+v", got)
		}
	})
}
