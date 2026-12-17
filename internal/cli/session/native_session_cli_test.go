package session

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/cli/nativeattach"
	"github.com/ybz21/Roami/internal/procctl"
	sessioncoord "github.com/ybz21/Roami/internal/session/coord"
)

func TestNativeSessionCLIEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell integration test")
	}

	tmp := t.TempDir()
	termBin := filepath.Join(tmp, "roami-term")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", termBin, "../../../cmd/roami-term")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build roami-term: %v\n%s", err, out)
	}

	t.Setenv("ROAMI_NATIVE_TERMINAL", "0") // The retired opt-out must have no effect.
	t.Setenv("ROAMI_TERM_BIN", termBin)
	home, data := filepath.Join(tmp, "home"), filepath.Join(tmp, "data")
	t.Setenv("ROAMI_HOME", home)
	t.Setenv("ROAMI_DATA", data)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(data, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(data, "backups"))
	t.Setenv("ROAMI_CONFIG", "")
	t.Setenv("ROAM_CONFIG", "")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("storage:\n  terminal_log_max_file_mib: 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "env"), []byte("ROAMI_CLI_FIXTURE=CLI_NATIVE\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stopNativeCLIFixture(t, data)

	run := func(cmd string, args ...string) (string, string, bool, int) {
		var out, errOut bytes.Buffer
		handled, code := dispatchNativeSessionCLI(cmd, args, bytes.NewReader(nil), &out, &errOut)
		return strings.TrimSpace(out.String()), strings.TrimSpace(errOut.String()), handled, code
	}

	for _, command := range []string{"new", "fork"} {
		if _, errOut, handled, code := run(command, "--backend", "legacy", "foo"); !handled || code != 2 || !strings.Contains(errOut, "unknown --backend") {
			t.Fatalf("%s --backend legacy did not fail: %v, %d, %s", command, handled, code, errOut)
		}
	}

	for _, args := range [][]string{{"--json"}, {"--live", "--json"}, {"--tree", "--json"}} {
		out, errOut, handled, code := run("ls", args...)
		if !handled || code != 0 || out != "[]" {
			t.Fatalf("fresh ls %v: handled=%v code=%d out=%q err=%q", args, handled, code, out, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "session-host.db")); !os.IsNotExist(err) {
		t.Fatalf("listing created a host registry: %v", err)
	}

	out, errOut, handled, code := run("new", "--size", "100x30", "--detach", "cli-e2e", "--", "/bin/sh")
	if !handled || code != 0 || out != "cli-e2e" {
		t.Fatalf("default new failed: handled=%v code=%d out=%q err=%q", handled, code, out, errOut)
	}
	defer func() {
		_, _, _, _ = run("kill", "cli-e2e")
	}()

	// Re-running `new --backend native` with the same name reuses the existing session by default.
	out, errOut, handled, code = run("new", "--backend", "native", "--detach", "cli-e2e")
	if !handled || code != 0 || out != "cli-e2e" {
		t.Fatalf("new reuse failed: handled=%v code=%d out=%q err=%q", handled, code, out, errOut)
	}

	// Rename and verify subsequent commands work by friendly label as well as ID.
	_, errOut, handled, code = run("rename", "cli-e2e", "friendly-cli")
	if !handled || code != 0 {
		t.Fatalf("rename failed: handled=%v code=%d err=%q", handled, code, errOut)
	}

	// Resolve native session by friendly label (plain and --strict --json).
	out, errOut, handled, code = run("resolve", "friendly-cli", "--strict")
	if !handled || code != 0 || out != "cli-e2e" {
		t.Fatalf("resolve --strict failed: handled=%v code=%d out=%q err=%q", handled, code, out, errOut)
	}
	out, errOut, handled, code = run("resolve", "friendly-cli", "--strict", "--json")
	if !handled || code != 0 || !strings.Contains(out, `"session":"cli-e2e"`) || !strings.Contains(out, `"backend":"native"`) {
		t.Fatalf("resolve --strict --json failed: handled=%v code=%d out=%q err=%q", handled, code, out, errOut)
	}

	// Fork a child native session from friendly-cli and kill it afterwards.
	forkOut, errOut, handled, code := run("fork", "friendly-cli", "forked-child", "--detach", "--json")
	if !handled || code != 0 || !strings.Contains(forkOut, `"parent":"cli-e2e"`) || !strings.Contains(forkOut, `"backend":"native"`) {
		t.Fatalf("fork failed: handled=%v code=%d out=%q err=%q", handled, code, forkOut, errOut)
	}
	var forked struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal([]byte(forkOut), &forked); err != nil || forked.Session == "" {
		t.Fatalf("missing forked session ID: %q (%v)", forkOut, err)
	}
	out, errOut, handled, code = run("ls", "--live", "--json")
	var live []struct {
		ID      string `json:"id"`
		Backend string `json:"backend"`
		State   string `json:"state"`
	}
	if !handled || code != 0 || json.Unmarshal([]byte(out), &live) != nil ||
		len(live) != 2 || live[0].ID != forked.Session || live[1].ID != "cli-e2e" ||
		live[0].Backend != "native" || live[1].State != "live" {
		t.Fatalf("live native roster: handled=%v code=%d out=%q err=%q", handled, code, out, errOut)
	}
	out, errOut, handled, code = run("ls", "--tree", "--json")
	var roots []struct {
		ID       string `json:"id"`
		Children []struct {
			ID string `json:"id"`
		} `json:"children"`
	}
	if !handled || code != 0 || json.Unmarshal([]byte(out), &roots) != nil ||
		len(roots) != 1 || roots[0].ID != "cli-e2e" || len(roots[0].Children) != 1 ||
		roots[0].Children[0].ID != forked.Session {
		t.Fatalf("native lineage tree: handled=%v code=%d out=%q err=%q", handled, code, out, errOut)
	}
	if _, _, handled, code := run("ls", "--tree", "--live", "--json"); !handled || code != 2 {
		t.Fatalf("invalid flags: handled=%v code=%d", handled, code)
	}
	if _, errOut, handled, code = run("kill", "forked-child"); !handled || code != 0 {
		t.Fatalf("kill forked child failed: handled=%v code=%d err=%q", handled, code, errOut)
	}

	// List sessions with `--backend native` (plain and --json) without env var.
	out, errOut, handled, code = run("ls", "--backend", "native")
	if !handled || code != 0 || !strings.Contains(out, "friendly-cli") || !strings.Contains(out, "[native]") {
		t.Fatalf("ls --backend native failed: handled=%v code=%d out=%q err=%q", handled, code, out, errOut)
	}
	out, errOut, handled, code = run("ls", "--json")
	if !handled || code != 0 || !strings.Contains(out, `"cli-e2e"`) || !strings.Contains(out, `"native"`) {
		t.Fatalf("native ls --json failed: handled=%v code=%d out=%q err=%q", handled, code, out, errOut)
	}

	// Send command and capture output using friendly label (zero env var or flags).
	_, errOut, handled, code = run("send", "friendly-cli", `printf '%s_OK\n' "$ROAMI_CLI_FIXTURE"`)
	if !handled || code != 0 {
		t.Fatalf("send by label failed: handled=%v code=%d err=%q", handled, code, errOut)
	}
	deadline := time.Now().Add(4 * time.Second)
	captured := ""
	for time.Now().Before(deadline) {
		captured, _, _, _ = run("capture", "friendly-cli", "--lines", "50")
		if strings.Contains(captured, "CLI_NATIVE_OK") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(captured, "CLI_NATIVE_OK") {
		t.Fatalf("capture by label missing CLI_NATIVE_OK: %q", captured)
	}

	coord, err := sessioncoord.Open(filepath.Join(data, "session-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer coord.Close()
	previous, err := coord.Pointer()
	if err != nil {
		t.Fatal(err)
	}
	const nextHost = "cli-rolling-upgrade"
	next := exec.Command(termBin, "--instance-root", data, "--host-id", nextHost, "--activate=false")
	if err := next.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = next.Process.Kill()
		_ = next.Wait()
	})
	hostDeadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := coord.Host(nextHost); err == nil {
			break
		}
		if time.Now().After(hostDeadline) {
			t.Fatal("second terminal host did not register")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := coord.SwitchHost(nextHost, previous.CurrentHost, previous.Generation, sessioncoord.DefaultMaxDrainingHosts); err != nil {
		t.Fatal(err)
	}
	if output, diagnostic, handled, code := run("capture", "friendly-cli"); !handled || code != 0 || !strings.Contains(output, "CLI_NATIVE_OK") {
		t.Fatalf("capture on draining terminal host: handled=%v code=%d out=%q err=%q", handled, code, output, diagnostic)
	}

	t.Run("send bracketed paste then enter", func(t *testing.T) {
		const payload = "first line\nsecond line"
		const fixture = `
stty raw -echo min 0 time 5 || exit 1
printf '\033[?2004hPASTE_READY\r\n'
expected=$(printf '\033[200~%s\033[201~\r' "$1")
received=$(dd bs=1 count="${#expected}" 2>/dev/null)
if [ "$received" = "$expected" ]; then
	printf 'PASTE_SUBMITTED\r\n'
else
	printf 'PASTE_MISMATCH\r\n'
fi
stty min 1 time 0
IFS= read -r ignored
`
		const target = "cli-paste"
		if _, errOut, handled, code := run("new", "--detach", target, "--", "/bin/sh", "-c", fixture, "fixture", payload); !handled || code != 0 {
			t.Fatalf("new paste fixture failed: handled=%v code=%d err=%q", handled, code, errOut)
		}
		t.Cleanup(func() { _, _, _, _ = run("kill", target) })

		waitForCapture := func(marker string) string {
			t.Helper()
			deadline := time.Now().Add(4 * time.Second)
			for {
				captured, _, _, _ := run("capture", target, "--lines", "20")
				if strings.Contains(captured, marker) || strings.Contains(captured, "PASTE_MISMATCH") || time.Now().After(deadline) {
					return captured
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
		if got := waitForCapture("PASTE_READY"); !strings.Contains(got, "PASTE_READY") {
			t.Fatalf("paste fixture failed to start: %q", got)
		}
		if _, errOut, handled, code := run("send", target, payload); !handled || code != 0 {
			t.Fatalf("send paste failed: handled=%v code=%d err=%q", handled, code, errOut)
		}
		if got := waitForCapture("PASTE_SUBMITTED"); !strings.Contains(got, "PASTE_SUBMITTED") {
			t.Fatalf("expected a bracketed paste followed by Enter: %q", got)
		}
	})

	// Window & pane subcommands: create named window `logs`, list, select, split with --right, pane ls, then close.
	winID, errOut, handled, code := run("window", "new", "cli-e2e", "logs")
	if !handled || code != 0 || winID == "" {
		t.Fatalf("window new failed: handled=%v code=%d out=%q err=%q", handled, code, winID, errOut)
	}
	winList, errOut, handled, code := run("window", "ls", "cli-e2e")
	if !handled || code != 0 || !strings.Contains(winList, "logs") || !strings.Contains(winList, "[活跃]") {
		t.Fatalf("window ls failed: handled=%v code=%d out=%q err=%q", handled, code, winList, errOut)
	}
	_, errOut, handled, code = run("window", "select", "cli-e2e", "1")
	if !handled || code != 0 {
		t.Fatalf("window select 1 failed: handled=%v code=%d err=%q", handled, code, errOut)
	}
	splitPane, errOut, handled, code := run("pane", "split", "cli-e2e", "--right", "--window", "logs")
	if !handled || code != 0 || splitPane == "" {
		t.Fatalf("pane split --right --window logs failed: handled=%v code=%d out=%q err=%q", handled, code, splitPane, errOut)
	}
	paneList, errOut, handled, code := run("pane", "ls", "cli-e2e", "--window", "logs")
	if !handled || code != 0 || !strings.Contains(paneList, splitPane) {
		t.Fatalf("pane ls failed: handled=%v code=%d out=%q err=%q", handled, code, paneList, errOut)
	}
	_, errOut, handled, code = run("pane", "kill", "cli-e2e", splitPane)
	if !handled || code != 0 {
		t.Fatalf("pane kill failed: handled=%v code=%d err=%q", handled, code, errOut)
	}

	// Attach directly to `cli-e2e:logs` shorthand and detach via Ctrl+b d.
	inWinR, inWinW := io.Pipe()
	var winAttachOut, winAttachErr bytes.Buffer
	winDone := make(chan int, 1)
	go func() {
		_, c := dispatchNativeSessionCLI("attach", []string{"cli-e2e:logs"}, inWinR, &winAttachOut, &winAttachErr)
		winDone <- c
	}()
	time.Sleep(60 * time.Millisecond)
	_, _ = inWinW.Write([]byte{nativeattach.DefaultPrefix, 'd'})
	select {
	case c := <-winDone:
		if c != 0 {
			t.Fatalf("attach cli-e2e:logs exited with %d, err=%q", c, winAttachErr.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("attach cli-e2e:logs did not detach cleanly")
	}
	_ = inWinW.Close()

	_, errOut, handled, code = run("window", "kill", "cli-e2e", "logs")
	if !handled || code != 0 {
		t.Fatalf("window kill logs failed: handled=%v code=%d err=%q", handled, code, errOut)
	}

	// Legacy sp/lw/kp aliases remain backward-compatible.
	newPane, errOut, handled, code := run("sp", "cli-e2e", "-h")
	if !handled || code != 0 || newPane == "" {
		t.Fatalf("sp failed: handled=%v code=%d out=%q err=%q", handled, code, newPane, errOut)
	}
	wins, errOut, handled, code := run("lw", "cli-e2e")
	if !handled || code != 0 || !strings.Contains(wins, newPane) {
		t.Fatalf("lw failed: handled=%v code=%d out=%q err=%q", handled, code, wins, errOut)
	}
	_, errOut, handled, code = run("kp", "cli-e2e", newPane)
	if !handled || code != 0 {
		t.Fatalf("kp failed: handled=%v code=%d err=%q", handled, code, errOut)
	}

	// Attach via CLI and detach via Ctrl+b d (zero env var).
	inR, inW := io.Pipe()
	var attachOut, attachErr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		_, c := dispatchNativeSessionCLI("a", []string{"cli-e2e"}, inR, &attachOut, &attachErr)
		done <- c
	}()
	time.Sleep(60 * time.Millisecond)
	_, _ = inW.Write([]byte{nativeattach.DefaultPrefix, 'd'})
	select {
	case c := <-done:
		if c != 0 {
			t.Fatalf("attach exited with %d, err=%q", c, attachErr.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("attach did not detach cleanly")
	}
	_ = inW.Close()
	if !strings.Contains(attachOut.String(), "CLI_NATIVE_OK") {
		t.Fatalf("attach output missing snapshot replay: %q", attachOut.String())
	}

	checkNativeCLILogCap(t, data, "cli-e2e")

	// Unknown session returns handled=true with non-zero exit code.
	if _, errOut, handled, code := run("a", "nonexistent-session"); !handled || code != 1 || !strings.Contains(errOut, "session not found") {
		t.Fatalf("unknown native session should fail cleanly: handled=%v code=%d err=%q", handled, code, errOut)
	}

	t.Run("only-data-dir", func(t *testing.T) {
		userHome := filepath.Join(tmp, "user-home")
		defaultConfigRoot := filepath.Join(userHome, ".roami")
		if err := os.MkdirAll(defaultConfigRoot, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(defaultConfigRoot, "config.yaml"), []byte("storage:\n  terminal_log_max_file_mib: 1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", userHome)
		for _, key := range []string{"ROAMI_HOME", "ROAM_HOME", "TTMUX_HOME", "ROAMI_CONFIG", "ROAM_CONFIG", "ROAMI_DATA", "ROAM_DATA", "ROAMI_DATABASE_DIR", "ROAMI_BACKUP_DIR"} {
			t.Setenv(key, "")
		}
		data := filepath.Join(tmp, "flag-data")
		if err := os.Mkdir(data, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(data, "env"), []byte("ROAMI_CLI_FIXTURE=CLI_SPLIT\n"), 0600); err != nil {
			t.Fatal(err)
		}
		args, err := instance.ParsePaths([]string{"--data-dir", data, "--detach", "cli-data-only", "--", "/bin/sh"})
		if err != nil {
			t.Fatal(err)
		}
		stopNativeCLIFixture(t, data)
		if _, errOut, handled, code := run("new", args...); !handled || code != 0 {
			t.Fatalf("new with --data-dir failed: handled=%v code=%d err=%q", handled, code, errOut)
		}
		defer func() { _, _, _, _ = run("kill", "cli-data-only") }()
		if _, errOut, handled, code := run("send", "cli-data-only", `printf '%s_FLAG\n' "$ROAMI_CLI_FIXTURE"`); !handled || code != 0 {
			t.Fatalf("send with --data-dir failed: handled=%v code=%d err=%q", handled, code, errOut)
		}
		deadline := time.Now().Add(4 * time.Second)
		for {
			captured, _, _, _ := run("capture", "cli-data-only", "--lines", "50")
			if strings.Contains(captured, "CLI_SPLIT_FLAG") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("--data-dir session did not read its env file: %q", captured)
			}
			time.Sleep(15 * time.Millisecond)
		}
		checkNativeCLILogCap(t, data, "cli-data-only")
	})
}

func stopNativeCLIFixture(t *testing.T, data string) {
	t.Helper()
	t.Cleanup(func() {
		coord, err := sessioncoord.Open(filepath.Join(data, "session-host.db"))
		if err != nil {
			return
		}
		defer coord.Close()
		hosts, err := coord.ListHosts()
		if err != nil {
			return
		}
		for _, h := range hosts {
			if h.PID > 0 {
				_ = procctl.KillPID(h.PID, false)
			}
		}
	})
}

func checkNativeCLILogCap(t *testing.T, data, session string) {
	t.Helper()
	const bulk = "yes 'rotate fixture' | head -c 1310720; printf '\n%s%s\n' 'LATEST_' 'SPLIT_ROOT'"
	var errOut bytes.Buffer
	if handled, code := dispatchNativeSessionCLI("send", []string{session, bulk}, bytes.NewReader(nil), io.Discard, &errOut); !handled || code != 0 {
		t.Fatalf("send bulk output failed: handled=%v code=%d err=%q", handled, code, errOut.String())
	}
	logPath := filepath.Join(data, "logs", session+".log")
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if content, err := os.ReadFile(logPath); err == nil && bytes.Contains(content, []byte("LATEST_SPLIT_ROOT")) {
			previous, err := os.Stat(logPath + ".1")
			if err != nil || previous.Size() != 1<<20 || len(content) > 1<<20 {
				t.Fatalf("config-root limit: current %d, previous %v, %v", len(content), previous, err)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("latest persisted output was not observed")
}

func TestNewFailsWhenNativeHostIsUnavailable(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ROAMI_NATIVE_TERMINAL", "")
	t.Setenv("ROAMI_TERM_BIN", "")
	t.Setenv("ROAMI_SESSIOND_BIN", "")
	t.Setenv("PATH", tmp)
	t.Setenv("ROAMI_HOME", filepath.Join(tmp, "home"))
	t.Setenv("ROAMI_DATA", filepath.Join(tmp, "data"))
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(tmp, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(tmp, "backups"))

	var out, errOut bytes.Buffer
	handled, code := dispatchNativeSessionCLI("new", []string{"--detach", "fallback-demo"}, bytes.NewReader(nil), &out, &errOut)
	if !handled || code == 0 || !strings.Contains(errOut.String(), "native terminal host unavailable") {
		t.Fatalf("default new without roami-term should fail: handled=%v code=%d out=%q err=%q", handled, code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	handled, code = dispatchNativeSessionCLI("new", []string{"--backend", "native", "--detach", "strict-demo"}, bytes.NewReader(nil), &out, &errOut)
	if !handled || code == 0 {
		t.Fatalf("explicit --backend native without roami-term should fail fast: handled=%v code=%d out=%q err=%q", handled, code, out.String(), errOut.String())
	}
}

func TestNativeSessionHostStatusAndUpgradeCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell integration test")
	}

	tmp := t.TempDir()
	termBin := filepath.Join(tmp, "roami-term")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", termBin, "../../../cmd/roami-term")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build roami-term: %v\n%s", err, out)
	}
	home, data := filepath.Join(tmp, "home"), filepath.Join(tmp, "data")
	t.Setenv("ROAMI_TERM_BIN", termBin)
	t.Setenv("ROAMI_HOME", home)
	t.Setenv("ROAMI_DATA", data)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(data, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(data, "backups"))
	t.Setenv("ROAMI_CONFIG", "")
	t.Setenv("ROAM_CONFIG", "")
	stopNativeCLIFixture(t, data)

	run := func(cmd string, args ...string) (string, string, bool, int) {
		var out, errOut bytes.Buffer
		handled, code := dispatchNativeSessionCLI(cmd, args, bytes.NewReader(nil), &out, &errOut)
		return strings.TrimSpace(out.String()), strings.TrimSpace(errOut.String()), handled, code
	}

	// Status works even before any host is started.
	out, errOut, handled, code := run("host", "status", "--json")
	if !handled || code != 0 {
		t.Fatalf("host status before start failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var initial struct {
		CurrentHost string `json:"currentHost"`
		Generation  int64  `json:"generation"`
	}
	if err := json.Unmarshal([]byte(out), &initial); err != nil || initial.CurrentHost != "" {
		t.Fatalf("unexpected initial status: %q (%v)", out, err)
	}

	// Start first host via explicit upgrade.
	out, errOut, handled, code = run("host", "upgrade", "--json")
	if !handled || code != 0 {
		t.Fatalf("first host upgrade failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var first struct {
		PreviousHost string `json:"previousHost"`
		CurrentHost  string `json:"currentHost"`
		Generation   int64  `json:"generation"`
		PID          int    `json:"pid"`
	}
	if err := json.Unmarshal([]byte(out), &first); err != nil || first.CurrentHost == "" || first.Generation != 1 {
		t.Fatalf("unexpected first upgrade: %q (%v)", out, err)
	}

	// Second explicit upgrade replaces the host and bumps generation.
	out, errOut, handled, code = run("host", "upgrade", "--json")
	if !handled || code != 0 {
		t.Fatalf("second host upgrade failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var second struct {
		PreviousHost string `json:"previousHost"`
		CurrentHost  string `json:"currentHost"`
		Generation   int64  `json:"generation"`
		PID          int    `json:"pid"`
	}
	if err := json.Unmarshal([]byte(out), &second); err != nil || second.PreviousHost != first.CurrentHost || second.CurrentHost == first.CurrentHost || second.Generation != 2 {
		t.Fatalf("unexpected second upgrade: %q (%v)", out, err)
	}

	// Status reflects the new current host.
	out, errOut, handled, code = run("host", "status", "--json")
	if !handled || code != 0 {
		t.Fatalf("host status after upgrade failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var after struct {
		CurrentHost string `json:"currentHost"`
		Generation  int64  `json:"generation"`
	}
	if err := json.Unmarshal([]byte(out), &after); err != nil || after.CurrentHost != second.CurrentHost || after.Generation != 2 {
		t.Fatalf("unexpected status after upgrade: %q (%v)", out, err)
	}
}
