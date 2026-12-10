package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
)

const cliStartFailed = "LIFECYCLE_CLI_START_FAILED"

const cliLaunchFallback = `receipt=$1; if [ ! -e "$receipt" ]; then umask 077; printf '%s\n' '{"state":"unknown"}' > "$receipt.pending" && mv -f "$receipt.pending" "$receipt"; fi; exit 1`

func (a *Handler) lifecycleLaunchCLI(ctx context.Context, o life.Operation, pane, executable, command string, deferred bool) (any, error) {
	observeUntil := time.Now().Add(agentstartup.CLIStartupProbeWait)
	attempt := agentstartup.CLIAttempt{
		ID: lifecycleID(), Deadline: observeUntil.Add(5 * time.Second).UnixMilli(),
		Version: agentstartup.CLIAttemptVersion,
	}
	path := attempt.OutcomePath(a.Lifecycle.LockDir)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(attempt)
	o, err := a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error {
		o.Receipts["launch-intent"] = encoded
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Exec keeps the relay in the foreground for guarded prompt delivery.
	words := []string{"sh", "-c", `exec "$@"`, "roami-cli", executable, agentstartup.CLICommandName, path, strconv.FormatInt(observeUntil.UnixMilli(), 10), command}
	fallback := []string{"sh", "-c", cliLaunchFallback, "roami-cli", path}
	for i, word := range words {
		words[i] = shellQuote(word)
	}
	for i, word := range fallback {
		fallback[i] = shellQuote(word)
	}
	if err := a.submitLifecycleLaunch(ctx, o.ResourceID, pane, attempt.ID, strings.Join(words, " ")+" || "+strings.Join(fallback, " ")); err != nil {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN: %w", err))
	}
	return a.waitCLILaunch(ctx, o, deferred)
}

func (a *Handler) waitCLILaunch(ctx context.Context, o life.Operation, deferred bool) (any, error) {
	unknown := &life.Failure{Code: "LIFECYCLE_RESULT_UNKNOWN"}
	attempt, ok := agentstartup.DecodeCLIAttempt(o.Receipts["launch-intent"])
	if !ok {
		return nil, unknown
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(attempt.Deadline))
	defer cancel()
	poll := time.NewTicker(75 * time.Millisecond)
	defer poll.Stop()
	path := attempt.OutcomePath(a.Lifecycle.LockDir)
	for {
		outcome, found, err := agentstartup.ReadCLIOutcome(path)
		if err != nil {
			return nil, unknown
		}
		if found {
			switch outcome.State {
			case "alive":
				if deferred {
					return lifecycleLaunchResult{HandedOff: true}, nil
				}
				return true, nil
			case "exited":
				if outcome.ExitCode != 0 {
					detail := fmt.Sprintf("exit %d", outcome.ExitCode)
					if outcome.Detail != "" {
						detail += ": " + outcome.Detail
					}
					return nil, &life.Failure{Code: cliStartFailed, Err: errors.New(detail)}
				}
			}
			return nil, unknown
		}
		select {
		case <-ctx.Done():
			return nil, unknown
		case <-poll.C:
		}
	}
}

func (a *Handler) canRetryCLILaunch(o *life.Operation) bool {
	if o.ErrorCode != cliStartFailed {
		return false
	}
	attempt, ok := agentstartup.DecodeCLIAttempt(o.Receipts["launch-intent"])
	if !ok {
		return false
	}
	outcome, found, err := agentstartup.ReadCLIOutcome(attempt.OutcomePath(a.Lifecycle.LockDir))
	return err == nil && found && outcome.State == "exited" && outcome.ExitCode != 0
}
