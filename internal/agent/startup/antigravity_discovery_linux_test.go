//go:build linux

package agentstartup

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
		_ = os.WriteFile(ready, []byte("ready"), 0600)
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
		ManagedID:  otherID,
		MetadataID: otherID,
	})
	if !ok || got != want {
		t.Fatalf("relay priority got (%+v, %t), want (%+v, true)", got, ok, want)
	}
}

func TestResolveAntigravityConversationLifecycleMetadataAndResume(t *testing.T) {
	home := setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	const managedID = "11111111-1111-4111-8111-111111111111"
	const metaID = "22222222-2222-4222-8222-222222222222"
	const resumeID = "33333333-3333-4333-8333-333333333333"
	const liveLockID = "44444444-4444-4444-8444-444444444444"

	bare := startFakeAgy(t, bin, t.TempDir(), nil, nil, nil)
	got, ok := ResolveAntigravityConversation("", bare.cmd.Process.Pid, AntigravityResolveOptions{
		Managed:    true,
		ManagedID:  managedID,
		MetadataID: metaID,
	})
	if !ok || got.ID != managedID || got.Home != home {
		t.Fatalf("managed binding got (%+v, %t), want ID %q", got, ok, managedID)
	}

	// Managed identity verification failure must fail closed.
	if _, ok := ResolveAntigravityConversation("", bare.cmd.Process.Pid, AntigravityResolveOptions{
		Managed:       true,
		ManagedFailed: true,
		MetadataID:    metaID,
	}); ok {
		t.Fatal("expected managed failure to fail closed")
	}

	// Non-contradicted sessmeta metadata binding succeeds.
	got, ok = ResolveAntigravityConversation("", bare.cmd.Process.Pid, AntigravityResolveOptions{
		MetadataID: metaID,
	})
	if !ok || got.ID != metaID {
		t.Fatalf("metadata binding got (%+v, %t), want ID %q", got, ok, metaID)
	}

	// Explicit --resume overrides stale write-once metadata.
	resumed := startFakeAgy(t, bin, t.TempDir(), []string{"--resume", resumeID}, nil, nil)
	got, ok = ResolveAntigravityConversation("", resumed.cmd.Process.Pid, AntigravityResolveOptions{
		MetadataID: metaID,
	})
	if !ok || got.ID != resumeID {
		t.Fatalf("resume binding got (%+v, %t), want ID %q", got, ok, resumeID)
	}

	// Active presence FLOCK overrides stale --resume when user switches conversation in TUI.
	lockPath := filepath.Join(home, ".gemini", "antigravity-cli", "presence", liveLockID+".lock")
	switched := startFakeAgy(t, bin, t.TempDir(), []string{"--conversation", resumeID}, []string{lockPath}, nil)
	got, ok = ResolveAntigravityConversation("", switched.cmd.Process.Pid, AntigravityResolveOptions{
		MetadataID: metaID,
	})
	if !ok || got.ID != liveLockID {
		t.Fatalf("live lock override got (%+v, %t), want ID %q", got, ok, liveLockID)
	}

	// Non-interactive agy invocations must fail closed.
	printProc := startFakeAgy(t, bin, t.TempDir(), []string{"--print", "hi"}, nil, nil)
	if _, ok := ResolveAntigravityConversation("", printProc.cmd.Process.Pid, AntigravityResolveOptions{}); ok {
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

	// Symlinked presence directory must not resolve a conversation ID.
	movedPresence := filepath.Join(home, ".gemini", "antigravity-cli", "presence-real")
	if err := os.Rename(presenceDir, movedPresence); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(movedPresence, presenceDir); err != nil {
		t.Fatal(err)
	}
	gotSymlink, okSymlink := FindAntigravityConversation("", procA.cmd.Process.Pid)
	if okSymlink && gotSymlink.ID != "" {
		t.Fatalf("expected symlinked presence directory to never bind ID: got (%+v, %t)", gotSymlink, okSymlink)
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

func TestResolveAntigravityConversationWorkspaceSummaryAndFailClosedMultiProc(t *testing.T) {
	home := setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	workDir := t.TempDir()
	const convID = "55555555-5555-4555-8555-555555555555"
	const secondID = "66666666-6666-4666-8666-666666666666"

	transcript := writeTestTranscript(t, home, convID, `{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"hi"}`+"\n")
	writeTestTranscript(t, home, secondID, `{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"hi2"}`+"\n")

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

	// Sole agy in workDir resolves uniquely via workspace_uris + start time + safe transcript.
	proc1 := startFakeAgy(t, bin, workDir, nil, nil, nil)
	got, ok := FindAntigravityConversation("", proc1.cmd.Process.Pid)
	if !ok || got.ID != convID {
		t.Fatalf("sole workspace summary got (%+v, %t), want %q", got, ok, convID)
	}

	// Unsafe group-writable transcript must not be bound by summary fallback.
	if err := os.Chmod(transcript, 0664); err != nil {
		t.Fatal(err)
	}
	got, ok = FindAntigravityConversation("", proc1.cmd.Process.Pid)
	if !ok || got.ID != "" {
		t.Fatalf("group-writable transcript should not bind ID: got (%+v, %t)", got, ok)
	}
	if err := os.Chmod(transcript, 0644); err != nil {
		t.Fatal(err)
	}

	// Starting a SECOND concurrent agy in the SAME workDir must fail closed on ID (no cross-binding!).
	proc2 := startFakeAgy(t, bin, workDir, nil, nil, nil)
	got1, ok1 := FindAntigravityConversation("", proc1.cmd.Process.Pid)
	got2, ok2 := FindAntigravityConversation("", proc2.cmd.Process.Pid)
	if !ok1 || got1.ID != "" || !ok2 || got2.ID != "" {
		t.Fatalf("concurrent same-dir agy must not bind summary ID: got1=(%+v,%t) got2=(%+v,%t)", got1, ok1, got2, ok2)
	}
	_ = proc2.stdin.Close()
	_ = proc2.cmd.Process.Kill()
	_ = proc2.cmd.Wait()

	// Two matching summaries for the same dir must also fail closed on ID.
	if _, err := db.Exec(`INSERT INTO conversation_summaries (conversation_id, workspace_uris, last_modified_time) VALUES (?, ?, ?)`,
		secondID, uri, now); err != nil {
		t.Fatal(err)
	}
	got, ok = FindAntigravityConversation("", proc1.cmd.Process.Pid)
	if !ok || got.ID != "" {
		t.Fatalf("ambiguous summaries must not bind ID: got (%+v, %t)", got, ok)
	}
}

func TestResolveAntigravityConversationRejectsMultipleAgyInSamePane(t *testing.T) {
	setupSafeAntigravityHome(t)
	bin := makeAgyHelperLink(t)
	// Spawn a shell parent that forks two live agy children in the same pane tree.
	ready := filepath.Join(t.TempDir(), "ready")
	script := fmt.Sprintf(`ROAMI_TEST_AGY_HELPER=1 %q & ROAMI_TEST_AGY_HELPER=1 %q & touch %q; wait`, bin, bin, ready)
	cmd := exec.Command("sh", "-c", script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Wait briefly until both children are exec'd as agy.
	time.Sleep(100 * time.Millisecond)
	if _, ok := FindAntigravityConversation("", cmd.Process.Pid); ok {
		t.Fatal("expected pane with two agy processes to fail closed")
	}
}
