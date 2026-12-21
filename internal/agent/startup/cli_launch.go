package agentstartup

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybz21/Roami/internal/terminal"
	"github.com/ybz21/Roami/internal/terminal/ttyraw"
)

const (
	CLICommandName       = "_cli-start"
	CLIStartupProbeWait  = 1500 * time.Millisecond
	CLIAttemptVersion    = 1
	cliOutputTailSize    = 4096
	cliOutputDetailLimit = 512
)

type CLIAttempt struct {
	ID       string `json:"id"`
	Deadline int64  `json:"deadline"`
	Version  int    `json:"version"`
}

func DecodeCLIAttempt(data json.RawMessage) (CLIAttempt, bool) {
	var attempt CLIAttempt
	err := json.Unmarshal(data, &attempt)
	_, idErr := hex.DecodeString(attempt.ID)
	return attempt, err == nil && idErr == nil && len(attempt.ID) == 32 && attempt.Deadline > 0 && attempt.Version == CLIAttemptVersion
}

func (a CLIAttempt) OutcomePath(lockDir string) string {
	return filepath.Join(lockDir, "cli", a.ID)
}

type CLIOutcome struct {
	State    string `json:"state"`
	ExitCode int    `json:"exitCode,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

func ReadCLIOutcome(path string) (CLIOutcome, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return CLIOutcome{}, false, nil
	}
	if err != nil {
		return CLIOutcome{}, false, err
	}
	var outcome CLIOutcome
	if err := json.Unmarshal(data, &outcome); err != nil {
		return CLIOutcome{}, false, err
	}
	return outcome, true, nil
}

func writeCLIOutcome(path string, outcome CLIOutcome) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cli-outcome-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := errors.Join(json.NewEncoder(tmp).Encode(outcome), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func RunCLIStart(args []string) int {
	if len(args) != 3 || !filepath.IsAbs(args[0]) {
		return 1
	}
	deadline, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return 1
	}
	path := args[0]
	observeUntil := time.Now().Add(min(time.Until(time.UnixMilli(deadline)), CLIStartupProbeWait))
	outcome, code := runCLITerminal(path, observeUntil, args[2])
	if outcome.State != "" {
		_ = writeCLIOutcome(path, outcome)
	}
	return code
}

func runCLITerminal(path string, observeUntil time.Time, command string) (CLIOutcome, int) {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM)
	defer cancel()
	fd := os.Stdin.Fd()
	cols, rows, _ := ttyraw.Size(fd)
	raw, err := ttyraw.EnterRaw(fd)
	if err != nil {
		return CLIOutcome{State: "unknown"}, 1
	}
	defer raw.Restore()
	var env []string
	// The PTY backend strips caller identity unless it is passed as a pane override.
	for _, key := range []string{"ROAMI_SESSION", "ROAMI_PANE"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	term, err := terminal.NewBackend().Start(ctx, terminal.LaunchSpec{
		Exe: "sh", Args: []string{"-c", command}, Env: env, Cols: cols, Rows: rows,
	})
	if err != nil {
		return CLIOutcome{State: "unknown"}, 1
	}
	defer term.Close()
	go ttyraw.WatchResize(ctx, fd, func(c, r uint16) { _ = term.Resize(c, r) })
	var handedOff atomic.Bool
	forcedInterrupt := make(chan struct{}, 1)
	relayInput := newRelayInputEscape(
		term,
		term,
		handedOff.Load,
		func() relaySuspendResult { return suspendRelay(ctx, raw, fd, term, nil) },
		func() {
			select {
			case forcedInterrupt <- struct{}{}:
			default:
			}
		},
	)
	go func() { _, _ = io.Copy(relayInput, os.Stdin) }()

	output := &cliOutputRelay{tail: make([]byte, cliOutputTailSize)}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		_, _ = io.Copy(output, term)
	}()
	type observedExit struct {
		terminal.ExitResult
		at time.Time
	}
	exited := make(chan observedExit, 1)
	go func() {
		result, _ := term.Wait()
		exited <- observedExit{result, time.Now()}
	}()
	timer := time.NewTimer(time.Until(observeUntil))
	var exit observedExit
	var interrupted, canceled bool
	select {
	case exit = <-exited:
	case <-forcedInterrupt:
		interrupted = true
	case <-ctx.Done():
		canceled = true
	case <-timer.C:
		select {
		case exit = <-exited:
		default:
		}
	}
	timer.Stop()
	if interrupted {
		stopCLITerminal(term, true)
		return CLIOutcome{State: "exited", ExitCode: 130, Detail: cliFailureDetail(output.release())}, 130
	}
	if canceled {
		stopCLITerminal(term, false)
		return CLIOutcome{State: "unknown"}, 143
	}
	early := !exit.at.IsZero() && exit.at.Before(observeUntil)
	if !early {
		output.release()
		_ = writeCLIOutcome(path, CLIOutcome{State: "alive"})
		handedOff.Store(true)
		releaseRelayMemory()
		if exit.at.IsZero() {
			select {
			case exit = <-exited:
			case <-forcedInterrupt:
				stopCLITerminal(term, true)
				return CLIOutcome{}, 130
			case <-ctx.Done():
				stopCLITerminal(term, false)
				return CLIOutcome{}, 143
			}
		}
	}
	drain := time.NewTimer(150 * time.Millisecond)
	defer drain.Stop()
	select {
	case <-drained:
	case <-drain.C:
	}
	if !early {
		return CLIOutcome{}, exit.ExitCode
	}
	if !exit.Exited {
		return CLIOutcome{State: "unknown"}, 1
	}
	if exit.ExitCode == 0 {
		return CLIOutcome{State: "alive"}, 0
	}
	return CLIOutcome{State: "exited", ExitCode: exit.ExitCode, Detail: cliFailureDetail(output.release())}, exit.ExitCode
}

func stopCLITerminal(term terminal.Terminal, newline bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = term.Terminate(ctx, 300*time.Millisecond)
	seq := terminalModeResetSeq
	if newline {
		seq += "\r\n"
	}
	writeTerminalOutput(seq)
}

type cliOutputRelay struct {
	mu   sync.Mutex
	tail []byte
	next int
	size int
}

func (r *cliOutputRelay) Write(data []byte) (int, error) {
	r.mu.Lock()
	if r.tail != nil {
		recent := data[max(0, len(data)-len(r.tail)):]
		n := copy(r.tail[r.next:], recent)
		copy(r.tail, recent[n:])
		r.next = (r.next + len(recent)) % len(r.tail)
		r.size = min(r.size+len(recent), len(r.tail))
	}
	r.mu.Unlock()
	return os.Stdout.Write(data)
}

func (r *cliOutputRelay) release() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	tail := r.tail[:r.size]
	r.tail = nil
	r.size = 0
	if len(tail) < cliOutputTailSize || r.next == 0 {
		return tail
	}
	return append(tail[r.next:len(tail):len(tail)], tail[:r.next]...)
}

var cliDiagnosticEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\|$)|[ -/]*[0-~])`)

func cliFailureDetail(tail []byte) string {
	detail := cliDiagnosticEscape.ReplaceAllString(string(tail), "")
	detail = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, detail))
	line := len(detail)
	for i := 0; i < 5; i++ {
		line = strings.LastIndexByte(detail[:line], '\n')
		if line < 0 {
			break
		}
	}
	if line >= 0 {
		detail = detail[line+1:]
	}
	if len(detail) > cliOutputDetailLimit {
		detail = detail[len(detail)-cliOutputDetailLimit:]
		for len(detail) > 0 && !utf8.RuneStart(detail[0]) {
			detail = detail[1:]
		}
	}
	return detail
}
