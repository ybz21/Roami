package agentstartup

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ybz21/Roami/internal/terminal"
)

func TestCLIStartProcess(t *testing.T) {
	t.Parallel()
	if len(os.Args) == 7 && os.Args[3] == CLICommandName {
		os.Exit(RunCLIStart(os.Args[4:]))
	}
}

func startCLIProbe(t *testing.T, command string) (terminal.Terminal, time.Time, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix PTY")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "outcome")
	deadline := time.Now().Add(CLIStartupProbeWait)
	term, err := terminal.NewBackend().Start(context.Background(), terminal.LaunchSpec{
		Exe: exe, Cols: 80, Rows: 24,
		Args: []string{"-test.run=^TestCLIStartProcess$", "--", CLICommandName, path, strconv.FormatInt(deadline.UnixMilli(), 10), command},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	return term, deadline, path
}

func TestCLIStartHandsOffLiveProcess(t *testing.T) {
	t.Parallel()
	term, deadline, path := startCLIProbe(t, `stty -echo; printf 'started\n';
IFS= read -r first; printf 'before: %s\n' "$first";
IFS= read -r second; printf 'after: %s\n' "$second"; stty size; exit 9`)
	lines := make(chan string, 8)
	go func() {
		defer close(lines)
		s := bufio.NewScanner(term)
		for s.Scan() {
			lines <- s.Text()
		}
	}()
	wantLine := func(want string) {
		t.Helper()
		select {
		case line := <-lines:
			if line != want {
				t.Fatalf("relayed line = %q, want %q", line, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}
	wantLine("started")
	if _, err := io.WriteString(term, "first input\r"); err != nil {
		t.Fatal(err)
	}
	wantLine("before: first input")
	if outcome, found, err := ReadCLIOutcome(path); err != nil || found {
		t.Fatalf("probe resolved before its window: %+v, %t, %v", outcome, found, err)
	}
	for {
		outcome, found, err := ReadCLIOutcome(path)
		if err != nil {
			t.Fatal(err)
		}
		if found {
			if outcome.State != "alive" || time.Now().Before(deadline.Add(-time.Millisecond)) {
				t.Fatalf("unexpected handoff: %+v", outcome)
			}
			break
		}
		if time.Now().After(deadline.Add(2 * time.Second)) {
			t.Fatal("live process never handed off")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := term.Resize(92, 31); err != nil {
		t.Fatal(err)
	}
	// Allow the signal to reach the relay before the child reads its new dimensions.
	time.Sleep(100 * time.Millisecond)
	if _, err := io.WriteString(term, "second input\r"); err != nil {
		t.Fatal(err)
	}
	wantLine("after: second input")
	wantLine("31 92")
	checkCLIProbeExit(t, term, 9)
	if outcome, found, err := ReadCLIOutcome(path); err != nil || !found || outcome != (CLIOutcome{State: "alive"}) {
		t.Fatalf("late exit changed handoff: %+v, %t, %v", outcome, found, err)
	}
}

func TestCLIStartQuickExit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, command, detail string
		code                  int
	}{
		{"failure", `sh -c "printf '\033[31mbad flag\033[0m\n' >&2; exit 2"`, "bad flag", 2},
		{"missing command", "nonexistent_cmd_xyz", "nonexistent_cmd_xyz", 127},
		{"clean exit", "echo hi", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term, _, path := startCLIProbe(t, tc.command)
			go func() { _, _ = io.Copy(io.Discard, term) }()
			checkCLIProbeExit(t, term, tc.code)
			outcome, found, err := ReadCLIOutcome(path)
			if err != nil || !found {
				t.Fatalf("missing exit outcome: %+v, %t, %v", outcome, found, err)
			}
			if tc.code == 0 {
				if outcome != (CLIOutcome{State: "alive"}) {
					t.Fatalf("clean exit: %+v", outcome)
				}
				return
			}
			if outcome.State != "exited" || outcome.ExitCode != tc.code || !strings.Contains(outcome.Detail, tc.detail) || strings.ContainsRune(outcome.Detail, '\x1b') {
				t.Fatalf("failure outcome: %+v", outcome)
			}
		})
	}
}

func checkCLIProbeExit(t *testing.T, term terminal.Terminal, code int) {
	t.Helper()
	exit := make(chan terminal.ExitResult, 1)
	go func() { result, _ := term.Wait(); exit <- result }()
	select {
	case result := <-exit:
		if !result.Exited || result.ExitCode != code {
			t.Fatalf("relay exit = %+v, want status %d", result, code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("relay did not exit")
	}
}

func TestCLIFailureDetail(t *testing.T) {
	t.Parallel()
	raw := "discard\r\n1\r\n2\r\n3\r\n4\r\n\x1b]0;terminal title\x07\x1b[?1049l最后一行\x1b[0m\r\n"
	if got := cliFailureDetail([]byte(raw)); got != "1\n2\n3\n4\n最后一行" {
		t.Fatalf("unexpected diagnostic lines %q", got)
	}
	for _, suffix := range []string{"", "!", "!!"} {
		raw = fmt.Sprint(strings.Repeat("界", 600), suffix)
		if got := cliFailureDetail([]byte(raw)); len(got) > 512 || !utf8.ValidString(got) || !strings.HasSuffix(raw, got) {
			t.Fatalf("invalid bounded diagnostic: %q", got)
		}
	}
}
