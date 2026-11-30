package agentstartup

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/sessionhost"
	"github.com/ybz21/Roami/internal/terminal"
	"github.com/ybz21/Roami/internal/ttyraw"
)

const (
	CommandName = "_antigravity-start"
	StartupWait = 90 * time.Second
)

type Outcome int

const (
	Pending Outcome = 0
	Ready   Outcome = 1

	OAuthNetwork     Outcome = 80
	OAuthFailed      Outcome = 81
	ConfigFailed     Outcome = 82
	ModelMissing     Outcome = 83
	ModelUnsupported Outcome = 84
	StartFailed      Outcome = 85
	Unknown          Outcome = 86
)

func (o Outcome) FailureCode() string {
	switch o {
	case OAuthNetwork:
		return "LIFECYCLE_ANTIGRAVITY_OAUTH_NETWORK"
	case OAuthFailed:
		return "LIFECYCLE_ANTIGRAVITY_OAUTH_FAILED"
	case ConfigFailed:
		return "LIFECYCLE_ANTIGRAVITY_CONFIG_FAILED"
	case ModelMissing:
		return "LIFECYCLE_ANTIGRAVITY_MODEL_MISSING"
	case ModelUnsupported:
		return "LIFECYCLE_ANTIGRAVITY_MODEL_UNSUPPORTED"
	case StartFailed:
		return "LIFECYCLE_ANTIGRAVITY_START_FAILED"
	default:
		return ""
	}
}

func ReadOutcome(path string) (Outcome, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Pending, nil
	}
	if err != nil {
		return Unknown, err
	}
	code, err := strconv.Atoi(string(data))
	return Outcome(code), err
}

func writeReady(path string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agy-ready-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.WriteString(strconv.Itoa(int(Ready)))
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// RunAntigravity relays the real terminal and records only the startup outcome.
// After startup the CLI's normal stdout, stdin, and resize behavior continue.
func RunAntigravity(args []string) int {
	if len(args) < 2 || !filepath.IsAbs(args[0]) || filepath.Base(args[1]) != "agy" {
		return int(Unknown)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM)
	defer cancel()
	path, binary := args[0], args[1]
	var err error
	if binary == "agy" {
		binary, err = agent.ResolveBinary("antigravity")
	} else {
		binary, err = exec.LookPath(binary)
	}
	if err != nil {
		return int(StartFailed)
	}
	if agent.AntigravityHasModelArg(args[2:]) && !agent.AntigravitySupportsModel(ctx, binary) {
		return int(ModelUnsupported)
	}
	return int(runAntigravityTerminal(ctx, path, binary, args[2:]))
}

func runAntigravityTerminal(ctx context.Context, path, binary string, args []string) Outcome {
	fd := os.Stdin.Fd()
	cols, rows, _ := ttyraw.Size(fd)
	restore, err := ttyraw.MakeRaw(fd)
	if err != nil {
		return StartFailed
	}
	defer restore()
	term, err := terminal.NewBackend().Start(ctx, terminal.LaunchSpec{Exe: binary, Args: args, Cols: cols, Rows: rows})
	if err != nil {
		return StartFailed
	}
	defer term.Close()
	type size struct{ cols, rows uint16 }
	resized := make(chan size, 1)
	go ttyraw.WatchResize(ctx, fd, func(c, r uint16) {
		_ = term.Resize(c, r)
		select {
		case <-resized:
		default:
		}
		resized <- size{c, r}
	})
	go func() { _, _ = io.Copy(term, os.Stdin) }()
	observed := make(chan terminal.ExitResult, 1)
	go func() { result, _ := term.Wait(); observed <- result }()
	readCtx, cancelRead := context.WithCancel(ctx)
	defer cancelRead()
	output := make(chan []byte)
	go func() {
		defer close(output)
		buf := make([]byte, 32*1024)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				select {
				case output <- append([]byte(nil), buf[:n]...):
				case <-readCtx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	// Keep long plain-text errors intact on narrow panes. The TUI still
	// receives the real size and positions its own wrapped lines.
	const diagnosticCols uint16 = 512
	vt := sessionhost.NewEmulator(max(cols, diagnosticCols), rows, 1)
	var screen antigravityScreen
	timer := time.NewTimer(StartupWait)
	defer timer.Stop()
	deadline := timer.C
	quiet := time.NewTicker(150 * time.Millisecond)
	defer quiet.Stop()
	tick := quiet.C
	var drain <-chan time.Time
	var exit terminal.ExitResult
	var lastFailure Outcome
	var readySince time.Time
	var failureSince time.Time
	for output != nil || observed != nil {
		select {
		case <-ctx.Done():
			return stopAntigravityTerminal(term, Unknown)
		case exit = <-observed:
			observed = nil
			// A descendant holding the PTY must not delay the shell's exit receipt.
			drain = time.After(250 * time.Millisecond)
		case <-drain:
			output = nil
		case next := <-resized:
			if vt != nil {
				vt.Resize(max(next.cols, diagnosticCols), next.rows)
			}
		case data, open := <-output:
			if !open {
				output = nil
				continue
			}
			if _, err = os.Stdout.Write(data); err != nil {
				return stopAntigravityTerminal(term, Unknown)
			}
			if vt != nil {
				vt.Feed(data)
				failure, ready := screen.classify(vt.CaptureText(0, false))
				if failure != Pending && !ready {
					if failure != lastFailure || failureSince.IsZero() {
						failureSince = time.Now()
					}
					lastFailure = failure
				} else {
					failureSince = time.Time{}
				}
				if ready {
					lastFailure = Pending
					if readySince.IsZero() {
						readySince = time.Now()
					}
				} else {
					readySince = time.Time{}
				}
			}
		case <-tick:
			if observed != nil && !failureSince.IsZero() && time.Since(failureSince) >= 600*time.Millisecond {
				return stopAntigravityTerminal(term, lastFailure)
			}
			if observed != nil && !readySince.IsZero() && failureSince.IsZero() && time.Since(readySince) >= time.Second {
				if writeReady(path) != nil {
					return stopAntigravityTerminal(term, Unknown)
				}
				vt, deadline, tick = nil, nil, nil
			}
		case <-deadline:
			if observed != nil && writeReady(path) != nil {
				return stopAntigravityTerminal(term, Unknown)
			}
			if observed != nil {
				vt, deadline, tick = nil, nil, nil
			}
		}
	}
	if !exit.Exited {
		return Unknown
	}
	if vt == nil {
		return Pending
	}
	if lastFailure != Pending {
		return stopAntigravityTerminal(term, lastFailure)
	}
	if exit.ExitCode == 0 {
		return Ready
	}
	if screen.fetchFailed {
		return stopAntigravityTerminal(term, ConfigFailed)
	}
	return stopAntigravityTerminal(term, StartFailed)
}

func stopAntigravityTerminal(term terminal.Terminal, outcome Outcome) Outcome {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := term.Terminate(ctx, 300*time.Millisecond); err != nil {
		return Unknown
	}
	// A killed TUI cannot leave its alternate screen or restore terminal modes.
	_, _ = io.WriteString(os.Stdout, "\x1b[?1049l\x1b[?25h\x1b[?2004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1l\x1b[<u\x1b[>4m\x1b[0m")
	return outcome
}
