package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agentstartup"
	life "github.com/ybz21/Roami/internal/sessionlifecycle"
)

type antigravityAttempt struct {
	ID       string `json:"id"`
	Deadline int64  `json:"deadline"`
}

func (a *API) antigravityNodeCommand(launch *life.Launch) string {
	if a.Prefs != nil && (launch.NodeCommand || launch.Command == "agy") {
		commands, _ := a.Prefs.get()["agentCommands"].(map[string]any)
		if saved, ok := commands["antigravity"].(string); ok && strings.TrimSpace(saved) != "" {
			return strings.TrimSpace(saved)
		}
	}
	return launch.Command
}

func (a *API) antigravityOutcomePath(attempt antigravityAttempt) string {
	return filepath.Join(a.Lifecycle.LockDir, "antigravity", attempt.ID)
}

// A failure receipt is written by the shell after the foreground relay has
// returned and released its tty. Retrying can then submit to that same shell.
const antigravityLaunchScript = `receipt=$1; shift; "$@"; status=$?; if [ "$status" -ne 0 ]; then umask 077; printf '%s' "$status" > "$receipt.pending" && mv -f "$receipt.pending" "$receipt"; fi`

func (a *API) lifecycleLaunchAntigravity(ctx context.Context, o life.Operation, native bool, bin string, args []string) (any, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	attempt := antigravityAttempt{ID: lifecycleID(), Deadline: time.Now().Add(agentstartup.StartupWait + 12*time.Second).UnixMilli()}
	path := a.antigravityOutcomePath(attempt)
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
	words := append([]string{"sh", "-c", antigravityLaunchScript, "roami-agy", path, executable, agentstartup.CommandName, path, bin}, args...)
	for i, word := range words {
		words[i] = shellQuote(word)
	}
	if err = a.submitLifecycleLaunch(ctx, o.ResourceID, attempt.ID, native, strings.Join(words, " ")); err != nil {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	return a.waitAntigravityLaunch(ctx, o)
}

func (a *API) waitAntigravityLaunch(ctx context.Context, o life.Operation) (any, error) {
	var attempt antigravityAttempt
	if o.Receipt("launch-intent", &attempt) != nil || attempt.ID == "" {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(attempt.Deadline))
	defer cancel()
	poll := time.NewTicker(125 * time.Millisecond)
	defer poll.Stop()
	checkCancel := time.NewTicker(time.Second)
	defer checkCancel.Stop()
	path := a.antigravityOutcomePath(attempt)
	for {
		outcome, err := agentstartup.ReadOutcome(path)
		if err == nil && outcome == agentstartup.Ready {
			return true, nil
		}
		if code := outcome.FailureCode(); err == nil && code != "" {
			return nil, &life.Failure{Code: code}
		}
		if err != nil || outcome != agentstartup.Pending {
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

func (a *API) canRetryAntigravityLaunch(o *life.Operation) bool {
	if o.Kind != "create" || o.Stage != "launch" || o.Intent.Launch == nil || o.Intent.Launch.Agent != "antigravity" {
		return false
	}
	var attempt antigravityAttempt
	if o.Receipt("launch-intent", &attempt) != nil || attempt.ID == "" {
		return false
	}
	outcome, err := agentstartup.ReadOutcome(a.antigravityOutcomePath(attempt))
	return err == nil && outcome.FailureCode() != "" && outcome.FailureCode() == o.ErrorCode
}
