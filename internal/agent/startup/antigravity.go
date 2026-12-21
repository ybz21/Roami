package agentstartup

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/session/host"
	"github.com/ybz21/Roami/internal/terminal"
	"github.com/ybz21/Roami/internal/terminal/ttyraw"
)

const (
	CommandName                     = "_antigravity-start"
	StartupWait                     = 12 * time.Second
	AntigravityExchangeWait         = 20 * time.Second
	AntigravityFinalizeWait         = 8 * time.Second
	AntigravityAttemptVersion       = 2
	AntigravityAuthorizationReceipt = "launch-authorization-intent"
)

type AntigravityAttempt struct {
	ID       string `json:"id"`
	Deadline int64  `json:"deadline"`
	Version  int    `json:"version"`
}

func DecodeAntigravityAttempt(data json.RawMessage) (AntigravityAttempt, bool) {
	var attempt AntigravityAttempt
	err := json.Unmarshal(data, &attempt)
	_, idErr := hex.DecodeString(attempt.ID)
	return attempt, err == nil && idErr == nil && len(attempt.ID) == 32 && attempt.Version == AntigravityAttemptVersion
}

func (a AntigravityAttempt) OutcomePath(lockDir string) string {
	return filepath.Join(lockDir, "antigravity", a.ID)
}

type Outcome int

const (
	Pending       Outcome = 0
	Ready         Outcome = 1
	Authorizing   Outcome = 2
	AwaitingTrust Outcome = 3
	HandedOff     Outcome = 4

	OAuthNetwork     Outcome = 80
	OAuthFailed      Outcome = 81
	ConfigFailed     Outcome = 82
	ModelMissing     Outcome = 83
	ModelUnsupported Outcome = 84
	StartFailed      Outcome = 85
	Unknown          Outcome = 86
	TrustTimeout     Outcome = 87
)

func (o Outcome) AcceptsStartupInput() bool { return o == Authorizing || o == AwaitingTrust }

func AntigravityStartupInteraction(receipt json.RawMessage) Outcome {
	switch string(receipt) {
	case "true":
		return Authorizing
	case `"trust"`:
		return AwaitingTrust
	default:
		return Pending
	}
}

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
	case TrustTimeout:
		return "LIFECYCLE_ANTIGRAVITY_TRUST_TIMEOUT"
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

func writeOutcome(path string, outcome Outcome) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agy-outcome-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.WriteString(strconv.Itoa(int(outcome)))
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// RunAntigravity relays the real terminal and records only the startup outcome.
// After startup the CLI's normal stdout, stdin, and resize behavior continue.
func RunAntigravity(args []string) int {
	if len(args) < 3 || !filepath.IsAbs(args[0]) || filepath.Base(args[2]) != "agy" {
		return int(Unknown)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM)
	defer cancel()
	path, binary := args[0], args[2]
	observeUntil, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || time.Until(time.UnixMilli(observeUntil)) <= 0 {
		return int(Unknown)
	}
	if binary == "agy" {
		binary, err = agent.ResolveBinary("antigravity")
	} else {
		binary, err = exec.LookPath(binary)
	}
	if err != nil {
		return int(StartFailed)
	}
	return int(runAntigravityTerminal(ctx, path, time.UnixMilli(observeUntil), binary, args[3:]))
}

func runAntigravityTerminal(ctx context.Context, path string, observeUntil time.Time, binary string, args []string) Outcome {
	fd := os.Stdin.Fd()
	cols, rows, _ := ttyraw.Size(fd)
	raw, err := ttyraw.EnterRaw(fd)
	if err != nil {
		return StartFailed
	}
	defer raw.Restore()
	proof := armAntigravityStopProof()
	if agent.AntigravityHasModelArg(args) {
		supported := agent.AntigravitySupportsModel(ctx, binary)
		if proof && !antigravityChildrenStopped() {
			return Unknown
		}
		if !supported {
			if !proof {
				return Unknown
			}
			return ModelUnsupported
		}
	}
	log := openAntigravityConversationLog(ctx, path, binary, args)
	started := false
	defer func() { log.close(started) }()
	term, err := terminal.NewBackend().Start(ctx, terminal.LaunchSpec{
		Exe:  binary,
		Args: log.args(args),
		Env:  agent.RuntimeMemoryEnvOverrides("antigravity", nil),
		Cols: cols,
		Rows: rows,
	})
	if err != nil {
		if proof && antigravityChildrenStopped() {
			return StartFailed
		}
		return Unknown
	}
	defer term.Close()
	started = true
	log.monitor(term.PID())
	type size struct{ cols, rows uint16 }
	resized := make(chan size, 1)
	notifyResize := func(c, r uint16) {
		_ = term.Resize(c, r)
		select {
		case <-resized:
		default:
		}
		resized <- size{c, r}
	}
	go ttyraw.WatchResize(ctx, fd, notifyResize)
	var handedOff atomic.Bool
	forcedInterrupt := make(chan struct{}, 1)
	input := &antigravityInput{pty: term, startupUntil: observeUntil}
	relayInput := newRelayInputEscape(
		input,
		term,
		handedOff.Load,
		func() relaySuspendResult { return suspendRelay(ctx, raw, fd, term, notifyResize) },
		func() {
			select {
			case forcedInterrupt <- struct{}{}:
			default:
			}
		},
	)
	go func() { _, _ = io.Copy(relayInput, os.Stdin) }()
	observed := make(chan terminal.ExitResult, 1)
	go func() { result, _ := term.Wait(); observed <- result }()
	readCtx, cancelRead := context.WithCancel(ctx)
	defer cancelRead()
	output := make(chan []byte)
	outputDone := make(chan struct{})
	directOutput := make(chan struct{})
	directWriteErr := make(chan error, 1)
	go func() {
		defer close(outputDone)
		buf := make([]byte, 32*1024)
		direct := false
		writeDirect := func(data []byte) bool {
			if _, werr := os.Stdout.Write(data); werr != nil {
				select {
				case directWriteErr <- werr:
				default:
				}
				return false
			}
			return true
		}
		for {
			n, err := term.Read(buf)
			if n > 0 {
				if direct {
					if !writeDirect(buf[:n]) {
						return
					}
				} else {
					select {
					case <-directOutput:
						direct = true
						if !writeDirect(buf[:n]) {
							return
						}
						buf = make([]byte, 4*1024)
					default:
						chunk := append([]byte(nil), buf[:n]...)
						select {
						case output <- chunk:
						case <-directOutput:
							direct = true
							if !writeDirect(chunk) {
								return
							}
							buf = make([]byte, 4*1024)
						case <-readCtx.Done():
							return
						}
					}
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
	timer := time.NewTimer(time.Until(observeUntil))
	defer timer.Stop()
	deadline := timer.C
	quiet := time.NewTicker(150 * time.Millisecond)
	defer quiet.Stop()
	tick := quiet.C
	var drain <-chan time.Time
	var exit terminal.ExitResult
	var lastFailure Outcome
	var lastInteraction Outcome
	var readySince time.Time
	var failureSince time.Time
	var closeAuthorization func()
	closeAuthorizationInput := func() {
		input.setAuthorizing(false)
		if closeAuthorization != nil {
			closeAuthorization()
			closeAuthorization = nil
		}
	}
	defer closeAuthorizationInput()
	directClosed := false
	finishObservation := func(outcome Outcome) error {
		if err := writeOutcome(path, outcome); err != nil {
			return err
		}
		closeAuthorizationInput()
		if proof {
			disarmAntigravityStopProof()
			proof = false
		}
		timer.Stop()
		quiet.Stop()
		vt, deadline, tick = nil, nil, nil
		screen = antigravityScreen{}
		output = nil
		if !directClosed {
			close(directOutput)
			directClosed = true
		}
		handedOff.Store(true)
		// Drop startup VT/buffer allocations and return freed pages to the OS while
		// keeping the nested PTY, --log-file observer, and escape relay intact.
		releaseRelayMemory()
		return nil
	}
	for outputDone != nil || observed != nil {
		select {
		case <-ctx.Done():
			if vt == nil {
				_ = stopAntigravityTerminal(term, Pending, proof)
				return Pending
			}
			return stopAntigravityTerminal(term, Unknown, proof)
		case <-forcedInterrupt:
			closeAuthorizationInput()
			if vt == nil {
				_ = stopAntigravityTerminal(term, Pending, proof)
				writeTerminalOutput("\r\n")
				return Pending
			}
			outcome := stopAntigravityTerminal(term, StartFailed, proof)
			writeTerminalOutput("\r\n")
			return outcome
		case <-directWriteErr:
			return stopAntigravityTerminal(term, Unknown, proof)
		case exit = <-observed:
			observed = nil
			// A descendant holding the PTY must not delay the shell's exit receipt.
			drain = time.After(250 * time.Millisecond)
		case <-drain:
			outputDone = nil
			output = nil
		case <-outputDone:
			outputDone = nil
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
				return stopAntigravityTerminal(term, Unknown, proof)
			}
			if vt != nil {
				vt.Feed(data)
				failure, ready, interaction := screen.classify(vt.CaptureText(0, false))
				if interaction.AcceptsStartupInput() && interaction != lastInteraction && observed != nil {
					if closeAuthorization == nil {
						closeAuthorization, err = openAntigravityAuthorization(path, input)
					}
					input.setAuthorizing(true)
					if err != nil || writeOutcome(path, interaction) != nil {
						return stopAntigravityTerminal(term, Unknown, proof)
					}
					lastInteraction = interaction
				}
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
				closeAuthorizationInput()
				return stopAntigravityTerminal(term, lastFailure, proof)
			}
			if observed != nil && !readySince.IsZero() && failureSince.IsZero() && time.Since(readySince) >= time.Second {
				if finishObservation(Ready) != nil {
					return stopAntigravityTerminal(term, Unknown, proof)
				}
			}
		case <-deadline:
			if remaining := time.Until(input.exchangeDeadline()); observed != nil && remaining > 0 {
				timer.Reset(remaining)
				continue
			}
			if observed != nil && lastFailure != Pending {
				closeAuthorizationInput()
				return stopAntigravityTerminal(term, lastFailure, proof)
			}
			deadline = nil
			if observed != nil && finishObservation(HandedOff) != nil {
				return stopAntigravityTerminal(term, Unknown, proof)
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
		return stopAntigravityTerminal(term, lastFailure, proof)
	}
	if exit.ExitCode == 0 {
		return Unknown
	}
	if screen.fetchFailed {
		return stopAntigravityTerminal(term, ConfigFailed, proof)
	}
	return stopAntigravityTerminal(term, StartFailed, proof)
}

func stopAntigravityTerminal(term terminal.Terminal, outcome Outcome, proof bool) Outcome {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := term.Terminate(ctx, 300*time.Millisecond); err != nil {
		return Unknown
	}
	// A killed TUI cannot leave its alternate screen or restore terminal modes.
	writeTerminalOutput(terminalModeResetSeq)
	if !proof || !antigravityChildrenStopped() {
		return Unknown
	}
	return outcome
}
