package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
)

func (a *Handler) antigravityNodeCommand(launch *life.Launch) string {
	if a.Prefs != nil && (launch.NodeCommand || launch.Command == "agy") {
		commands, _ := a.Prefs.Get()["agentCommands"].(map[string]any)
		if saved, ok := commands["antigravity"].(string); ok && strings.TrimSpace(saved) != "" {
			return strings.TrimSpace(saved)
		}
	}
	return launch.Command
}

// A failure receipt is written by the shell after the foreground relay has
// returned and released its tty. Retrying can then submit to that same shell.
const antigravityLaunchScript = `receipt=$1; shift; "$@"; status=$?; if [ "$status" -ne 0 ]; then umask 077; printf '%s' "$status" > "$receipt.pending" && mv -f "$receipt.pending" "$receipt"; fi`

func (a *Handler) lifecycleLaunchAntigravity(ctx context.Context, o life.Operation, pane, bin string, args []string, deferred bool) (any, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tail := agentstartup.AntigravityExchangeWait + agentstartup.AntigravityFinalizeWait
	observeUntil := now.Add(agentstartup.StartupWait)
	if bound, ok := ctx.Deadline(); ok && bound.Add(-tail).Before(observeUntil) {
		observeUntil = bound.Add(-tail)
	}
	if !observeUntil.After(now) {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	attempt := agentstartup.AntigravityAttempt{
		ID: lifecycleID(), Deadline: observeUntil.Add(tail).UnixMilli(),
		Version: agentstartup.AntigravityAttemptVersion,
	}
	path := attempt.OutcomePath(a.Lifecycle.LockDir)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(attempt)
	o, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error {
		o.Receipts["launch-intent"] = encoded
		return nil
	})
	if err != nil {
		return nil, err
	}
	words := append([]string{"sh", "-c", antigravityLaunchScript, "roami-agy", path, executable, agentstartup.CommandName, path, strconv.FormatInt(observeUntil.UnixMilli(), 10), bin}, args...)
	for i, word := range words {
		words[i] = shellQuote(word)
	}
	if err = a.submitLifecycleLaunch(ctx, o.ResourceID, pane, attempt.ID, strings.Join(words, " ")); err != nil {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	return a.waitAntigravityLaunch(ctx, o, deferred)
}

func (a *Handler) waitAntigravityLaunch(ctx context.Context, o life.Operation, deferred bool) (any, error) {
	attempt, ok := agentstartup.DecodeAntigravityAttempt(o.Receipts["launch-intent"])
	if !ok {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(attempt.Deadline))
	defer cancel()
	poll := time.NewTicker(125 * time.Millisecond)
	defer poll.Stop()
	checkCancel := time.NewTicker(time.Second)
	defer checkCancel.Stop()
	path := attempt.OutcomePath(a.Lifecycle.LockDir)
	for {
		outcome, err := agentstartup.ReadOutcome(path)
		if err == nil && (outcome == agentstartup.HandedOff || (deferred && outcome == agentstartup.Ready)) {
			return lifecycleLaunchResult{HandedOff: true}, nil
		}
		if err == nil && outcome == agentstartup.Ready {
			return true, nil
		}
		if code := outcome.FailureCode(); err == nil && code != "" {
			return nil, &life.Failure{Code: code}
		}
		if err == nil && outcome.AcceptsStartupInput() &&
			outcome != agentstartup.AntigravityStartupInteraction(o.Receipts[agentstartup.AntigravityAuthorizationReceipt]) {
			latest, readErr := a.Lifecycle.Get(o.ID)
			if readErr != nil {
				return nil, readErr
			}
			if latest.CancelRequested {
				return nil, nil
			}
			o, err = a.Lifecycle.Mutate(latest.ID, latest.Revision, func(op *life.Operation) error {
				receipt := json.RawMessage(`true`)
				if outcome == agentstartup.AwaitingTrust {
					receipt = json.RawMessage(`"trust"`)
				}
				op.Receipts[agentstartup.AntigravityAuthorizationReceipt] = receipt
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
		if err != nil || (outcome != agentstartup.Pending && !outcome.AcceptsStartupInput()) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
		}
		select {
		case <-ctx.Done():
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
		case <-checkCancel.C:
			if latest, err := a.Lifecycle.Get(o.ID); err == nil && latest.CancelRequested {
				return nil, nil
			}
		case <-poll.C:
		}
	}
}

func (a *Handler) canRetryAntigravityLaunch(o *life.Operation) bool {
	if o.Kind != "create" || o.Stage != "launch" || o.Intent.Launch == nil || o.Intent.Launch.Agent != "antigravity" {
		return false
	}
	attempt, ok := agentstartup.DecodeAntigravityAttempt(o.Receipts["launch-intent"])
	if !ok {
		return false
	}
	outcome, err := agentstartup.ReadOutcome(attempt.OutcomePath(a.Lifecycle.LockDir))
	return err == nil && outcome.FailureCode() != "" && outcome.FailureCode() == o.ErrorCode
}
