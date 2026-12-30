package command

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/cli/agent"
	"github.com/ybz21/Roami/internal/cli/command/paths"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
)

func isolateCommandEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	t.Setenv("ROAMI_DATA_DIR", root)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))
	t.Setenv("ROAMI_CONFIG", filepath.Join(root, "config.yaml"))
	for _, key := range []string{"ROAM_HOME", "ROAM_DATA", "ROAM_CONFIG", "TTMUX_HOME", "TTMUX_DATA"} {
		t.Setenv(key, "")
	}
	return root
}

func withArgv0(t *testing.T, argv0 string) {
	t.Helper()
	orig := os.Args
	os.Args = []string{argv0}
	t.Cleanup(func() { os.Args = orig })
}

func captureStdIO(t *testing.T, fn func()) (string, string) {
	t.Helper()
	origOut, origErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe(stdout) error = %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		t.Fatalf("os.Pipe(stderr) error = %v", err)
	}
	os.Stdout, os.Stderr = outW, errW
	defer func() {
		os.Stdout, os.Stderr = origOut, origErr
	}()

	outCh := make(chan string, 1)
	errCh := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(outR)
		outCh <- string(b)
	}()
	go func() {
		b, _ := io.ReadAll(errR)
		errCh <- string(b)
	}()

	func() {
		defer func() {
			_ = outW.Close()
			_ = errW.Close()
		}()
		fn()
	}()

	stdout := <-outCh
	stderr := <-errCh
	_ = outR.Close()
	_ = errR.Close()
	return stdout, stderr
}

func TestRetiredSessionEntry(t *testing.T) {
	cases := []struct {
		base string
		want bool
	}{
		{base: "ttmux", want: true},
		{base: "ttmux-cli", want: true},
		{base: "ttmux-web", want: false},
		{base: "roami", want: false},
		{base: "chrome", want: false},
	}
	for _, tc := range cases {
		if got := RetiredSessionEntry(tc.base); got != tc.want {
			t.Errorf("RetiredSessionEntry(%q) = %v, want %v", tc.base, got, tc.want)
		}
	}
}

func TestLegacySessionCommand(t *testing.T) {
	for _, word := range []string{"ls", "new", "fork", "attach", "detach", "kill", "split", "capture", "status", "env", "info"} {
		if !legacySessionCommand(word) {
			t.Errorf("legacySessionCommand(%q) = false, want true", word)
		}
	}
	for _, word := range []string{"", "db", "project", "agent", "chrome", "unknown"} {
		if legacySessionCommand(word) {
			t.Errorf("legacySessionCommand(%q) = true, want false", word)
		}
	}
}

func TestDisplayVersionAndGroupHelp(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{raw: "1.2.3", want: "v1.2.3"},
		{raw: "v2.0.0", want: "v2.0.0"},
		{raw: "dev-abc123", want: "dev-abc123"},
	}
	for _, tc := range cases {
		d := Dispatcher{Build: agent.Build{Version: tc.raw}}
		if got := d.displayVersion(); got != tc.want {
			t.Errorf("displayVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	d := Dispatcher{Build: agent.Build{Version: "1.2.3"}}
	rootPage := d.groupHelp("")
	if !strings.HasSuffix(rootPage.Command, " v1.2.3") {
		t.Fatalf("groupHelp(\"\").Command = %q, want version suffix", rootPage.Command)
	}
	dbPage := d.groupHelp("db")
	if dbPage.Command != "roami db" {
		t.Fatalf("groupHelp(\"db\").Command = %q, want %q", dbPage.Command, "roami db")
	}
}

func firstManagedPathWithoutGuide() []string {
	managed := paths.Managed()
	names := make([]string, 0, len(managed))
	for name := range managed {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		p := managed[name]
		if len(p) == 0 || p[0] == "session" || p[0] == "swarm" || p[0] == "adb" {
			continue
		}
		joined := strings.Join(p, " ")
		if clihelp.IsGroup(joined) || clihelp.HasGuide(joined) {
			continue
		}
		return slices.Clone(p)
	}
	return nil
}

func firstBoundManagedPath() []string {
	managed := paths.Managed()
	names := make([]string, 0, len(managed))
	for name := range managed {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		p := managed[name]
		if len(p) == 0 || (len(p) >= 3 && p[0] == "agent" && p[1] == "capability" && p[2] == "market") {
			continue
		}
		return slices.Clone(p)
	}
	return nil
}

func TestShowHelpRouting(t *testing.T) {
	isolateCommandEnv(t)
	d := Dispatcher{Build: agent.Build{Version: "1.2.3"}}

	if handled, code := d.ShowHelp(nil); handled || code != 0 {
		t.Fatalf("ShowHelp(nil) = (%v, %d), want (false, 0)", handled, code)
	}
	if handled, code := d.ShowHelp([]string{"version"}); handled || code != 0 {
		t.Fatalf("ShowHelp(version) = (%v, %d), want (false, 0)", handled, code)
	}

	// Delegated command families return (false, 0) from ShowHelp.
	for _, args := range [][]string{
		{"session"},
		{"session", "ls", "--help"},
		{"swarm"},
		{"swarm", "ls", "-h"},
		{"okr"},
		{"okr", "show", "-h"},
		{"world"},
		{"world", "state", "-h"},
		{"adb"},
		{"adb", "devices", "-h"},
	} {
		if handled, code := d.ShowHelp(args); handled || code != 0 {
			t.Errorf("ShowHelp(%v) = (%v, %d), want (false, 0)", args, handled, code)
		}
	}

	// Groups, aliases, server help, and guide commands return (true, 0).
	handledZero := []struct {
		args []string
		want string
	}{
		{args: []string{"help"}, want: "roami v1.2.3"},
		{args: []string{"commands"}, want: "roami v1.2.3"},
		{args: []string{"--help"}, want: "roami v1.2.3"},
		{args: []string{"db"}, want: "roami db"},
		{args: []string{"cron", "list", "--help"}, want: "cron ls"},
		{args: []string{"cron", "remove", "-h"}, want: "cron rm"},
		{args: []string{"cron", "help", "list"}, want: "cron ls"},
		{args: []string{"chrome", "shot", "--help"}, want: "chrome screenshot"},
		{args: []string{"plugin", "list", "-h"}, want: "plugin ls"},
		{args: []string{"help", "server"}, want: "roami server"},
		{args: []string{"project", "ls", "--help"}, want: "project ls"},
		{args: []string{"auth", "status", "--help"}, want: "auth status"},
		{args: []string{"agent", "installed-status", "--help"}, want: "agent installed-status"},
		{args: []string{"agent", "status", "--help"}, want: "agent status"},
		{args: []string{"db", "status", "--help"}, want: "db status"},
		{args: []string{"speech", "transcribe", "--help"}, want: "speech transcribe"},
		{args: []string{"model", "list", "--help"}, want: "model list"},
	}
	for _, tc := range handledZero {
		var handled bool
		var code int
		stdout, stderr := captureStdIO(t, func() {
			handled, code = d.ShowHelp(tc.args)
		})
		if !handled || code != 0 {
			t.Errorf("ShowHelp(%v) = (%v, %d), want (true, 0) (stderr=%q)", tc.args, handled, code, stderr)
		}
		if tc.want != "" && !strings.Contains(stdout, tc.want) {
			t.Errorf("ShowHelp(%v) stdout missing %q:\n%s", tc.args, tc.want, stdout)
		}
	}

	// Unknown subcommand under a known group exits 2 with guidance on stderr.
	var handled bool
	var code int
	_, stderr := captureStdIO(t, func() {
		handled, code = d.ShowHelp([]string{"db", "nonexistent", "--help"})
	})
	if !handled || code != 2 || !strings.Contains(stderr, "未知命令") {
		t.Fatalf("ShowHelp(db nonexistent --help) = (%v, %d, stderr=%q), want (true, 2, 未知命令)", handled, code, stderr)
	}

	// Unknown top-level command with --help is not handled by ShowHelp.
	if handled, code := d.ShowHelp([]string{"nonexistent-top", "--help"}); handled || code != 0 {
		t.Fatalf("ShowHelp(nonexistent-top --help) = (%v, %d), want (false, 0)", handled, code)
	}

	// Registered managed command paths without a static guide defer to agent.CommandFamilyHelp.
	if managedPath := firstManagedPathWithoutGuide(); len(managedPath) > 0 {
		args := append(managedPath, "--help")
		if handled, code := d.ShowHelp(args); handled || code != 0 {
			t.Fatalf("ShowHelp(managed %v) = (%v, %d), want (false, 0)", args, handled, code)
		}
	}
}

func TestDispatcherRunEntrypoints(t *testing.T) {
	isolateCommandEnv(t)
	d := Dispatcher{Build: agent.Build{Version: "1.2.3"}}

	t.Run("retired argv0", func(t *testing.T) {
		withArgv0(t, "/usr/local/bin/ttmux")
		var handled bool
		var code int
		_, stderr := captureStdIO(t, func() {
			handled, code = d.Run([]string{"ls"})
		})
		if !handled || code != 2 || !strings.Contains(stderr, "ttmux entry retired") {
			t.Fatalf("Run(argv0=ttmux) = (%v, %d, stderr=%q)", handled, code, stderr)
		}
	})

	t.Run("chrome argv0", func(t *testing.T) {
		withArgv0(t, "chrome")
		var handled bool
		var code int
		stdout, _ := captureStdIO(t, func() {
			handled, code = d.Run([]string{"--help"})
		})
		if !handled || code != 0 || !strings.Contains(stdout, "chrome") {
			t.Fatalf("Run(argv0=chrome --help) = (%v, %d, stdout=%q)", handled, code, stdout)
		}
	})

	t.Run("server passthrough and core builtins", func(t *testing.T) {
		withArgv0(t, "roami")

		if handled, code := d.Run(nil); handled || code != 0 {
			t.Fatalf("Run(nil) = (%v, %d), want (false, 0)", handled, code)
		}
		if handled, code := d.Run([]string{"-addr", ":13579"}); handled || code != 0 {
			t.Fatalf("Run(-addr) = (%v, %d), want (false, 0)", handled, code)
		}

		// Explicit ttmux subcommand.
		var handled bool
		var code int
		_, stderr := captureStdIO(t, func() {
			handled, code = d.Run([]string{"ttmux"})
		})
		if !handled || code != 2 || !strings.Contains(stderr, "ttmux entry retired") {
			t.Fatalf("Run(ttmux) = (%v, %d, stderr=%q)", handled, code, stderr)
		}

		// Version & completion.
		for _, vArg := range []string{"version", "--version", "-v"} {
			stdout, _ := captureStdIO(t, func() {
				handled, code = d.Run([]string{vArg})
			})
			if !handled || code != 0 || strings.TrimSpace(stdout) != "roami v1.2.3" {
				t.Fatalf("Run(%s) = (%v, %d, stdout=%q)", vArg, handled, code, stdout)
			}
		}

		stdout, _ := captureStdIO(t, func() {
			handled, code = d.Run([]string{"completion"})
		})
		if !handled || code != 0 || len(stdout) == 0 {
			t.Fatalf("Run(completion) = (%v, %d, len=%d)", handled, code, len(stdout))
		}
	})

	t.Run("help switch branches", func(t *testing.T) {
		withArgv0(t, "roami")
		// Stub adb in PATH so CI runners without Android SDK tools still exercise the adb help branch.
		stubBin := t.TempDir()
		adbStub := filepath.Join(stubBin, "adb")
		if err := os.WriteFile(adbStub, []byte("#!/bin/sh\necho 'adb stub help'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", stubBin+string(os.PathListSeparator)+os.Getenv("PATH"))
		// Using "-h <topic>" bypasses ShowHelp and exercises Run's switch word/rest[0] directly.
		topics := []string{"session", "swarm", "okr", "world", "chrome", "adb", "speech", "agent", "project", "auth", "db", "server", "other"}
		for _, topic := range topics {
			var handled bool
			var code int
			stdout, stderr := captureStdIO(t, func() {
				handled, code = d.Run([]string{"-h", topic})
			})
			if !handled || code != 0 || strings.TrimSpace(stdout) == "" {
				t.Errorf("Run(-h %s) = (%v, %d, stdout=%q, stderr=%q), want (true, 0, non-empty)", topic, handled, code, stdout, stderr)
			}
		}
	})

	t.Run("db, session, swarm, plugin, and unknown command dispatch", func(t *testing.T) {
		withArgv0(t, "roami")

		// db status --json runs in isolated temp dir.
		var handled bool
		var code int
		stdout, stderr := captureStdIO(t, func() {
			handled, code = d.Run([]string{"db", "status", "--json"})
		})
		if !handled || code != 0 || !json.Valid([]byte(stdout)) {
			t.Fatalf("Run(db status --json) = (%v, %d, stdout=%q, stderr=%q)", handled, code, stdout, stderr)
		}

		// session help unknown topic returns exit 2.
		_, stderr = captureStdIO(t, func() {
			handled, code = d.Run([]string{"session", "help", "no-such-topic"})
		})
		if !handled || code != 2 || !strings.Contains(stderr, "未知会话帮助主题") {
			t.Fatalf("Run(session help no-such-topic) = (%v, %d, stderr=%q)", handled, code, stderr)
		}

		// session db prune dormant --help delegates to runDatabase.
		stdout, _ = captureStdIO(t, func() {
			handled, code = d.Run([]string{"session", "db", "prune", "dormant", "--help"})
		})
		if !handled || code != 0 || !strings.Contains(stdout, "prune dormant") {
			t.Fatalf("Run(session db prune dormant --help) = (%v, %d, stdout=%q)", handled, code, stdout)
		}

		// swarm --help, session swarm --help, okr --help, help okr, world --help, and plugin --help.
		for _, args := range [][]string{{"swarm", "--help"}, {"session", "swarm", "--help"}, {"okr", "--help"}, {"help", "okr"}, {"okr", "metric", "record", "--help"}, {"world", "--help"}, {"help", "world"}, {"world", "map", "--help"}, {"plugin", "--help"}} {
			stdout, _ = captureStdIO(t, func() {
				handled, code = d.Run(args)
			})
			if !handled || code != 0 || strings.TrimSpace(stdout) == "" {
				t.Errorf("Run(%v) = (%v, %d, stdout=%q)", args, handled, code, stdout)
			}
		}

		// Bound command with invalid JSON hits agent.RunBoundCommand -> exit 2.
		if boundPath := firstBoundManagedPath(); len(boundPath) > 0 {
			args := append(boundPath, "--input", "not-json")
			_, stderr = captureStdIO(t, func() {
				handled, code = d.Run(args)
			})
			if !handled || code != 2 || !strings.Contains(stderr, "expected --input JSON object") {
				t.Fatalf("Run(invalid bound %v) = (%v, %d, stderr=%q)", args, handled, code, stderr)
			}
		}

		// Legacy session command routes through runSession.
		stdout, _ = captureStdIO(t, func() {
			handled, code = d.Run([]string{"ls", "--help"})
		})
		if !handled || code != 0 || strings.TrimSpace(stdout) == "" {
			t.Fatalf("Run(ls --help) = (%v, %d, stdout=%q)", handled, code, stdout)
		}

		// Managed command family help routes through agent.CommandFamilyHelp.
		if managedPath := firstManagedPathWithoutGuide(); len(managedPath) > 0 {
			args := append(managedPath, "--help")
			stdout, _ = captureStdIO(t, func() {
				handled, code = d.Run(args)
			})
			if !handled || code != 0 || !strings.Contains(stdout, "--input") {
				t.Fatalf("Run(managed help %v) = (%v, %d, stdout=%q)", args, handled, code, stdout)
			}
		}

		// Unknown top-level command runs plugin discovery in isolated root and exits 2.
		_, stderr = captureStdIO(t, func() {
			handled, code = d.Run([]string{"definitely-unknown-cmd-xyz"})
		})
		if !handled || code != 2 || !strings.Contains(stderr, "未知命令") {
			t.Fatalf("Run(unknown) = (%v, %d, stderr=%q)", handled, code, stderr)
		}
	})
}
