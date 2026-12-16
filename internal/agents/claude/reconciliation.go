package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// Changed input is reconciled explicitly as failure, never as the old task's success.
func (s Session) reconcileClaudeChangedInput(ctx context.Context, key, dir, statePath string, spec record.Spec, receipt record.Receipt, binding record.SessionBinding, state *record.Lifecycle, previous record.Result, hasResult bool) (record.Status, error) {
	empty := record.Status{}
	if receipt.Binding == nil || state.Executor != "claude" || state.Structured || state.State != "unknown" || (state.UnknownReason != "SESSION_PROMPT_MISMATCH" && state.UnknownReason != "") || state.ProviderConflict != nil || state.LaunchKey != key || state.Binding.ProviderID != receipt.Binding.ProviderID || state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID || state.Binding.Directory != binding.Directory || state.PromptHash != record.Hash(record.SessionPrompt(dir, spec)) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	observe := func() (*record.Result, string) {
		if len(state.Tools) != 0 {
			return nil, ""
		}
		return claudeRejectedWindow(state.Binding, state.TurnID, state.PromptHash, true)
	}
	result, digest := observe()
	if result == nil && (state.UnknownReason == "SESSION_PROMPT_MISMATCH" || len(state.Tools) != 0) {
		if state.UnknownReason != "SESSION_PROMPT_MISMATCH" || state.EndedIdle || !reflect.DeepEqual(state.Binding, *receipt.Binding) {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
		}
		since, err := storedClaudeSubmissionTime(dir, spec, receipt)
		if err != nil {
			return empty, err
		}
		observe = func() (*record.Result, string) {
			return claudeChangedInputEvidence(*state, since)
		}
		result, digest = observe()
	}
	if result == nil || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	if hasResult && previous.StopEvidence != digest {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if receipt.Workspace == nil || receipt.Workspace.Directory != binding.Directory {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_REQUIRED")
	}
	root, release, err := s.Host.LockWorkspaceWriter(ctx, binding.Directory)
	if err != nil {
		return empty, err
	}
	defer release()
	var writer struct {
		Key string `json:"key"`
	}
	if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || (!hasResult && writer.Key != key) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	checked, again := observe()
	if checked == nil || again != digest || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	stopped := true
	result.State, result.Summary, result.ExitCode = "failed", "SESSION_SCOPE_CHANGED_STOPPED", -1
	result.InputStopped, result.OutcomeKnown, result.StopEvidence = &stopped, &stopped, digest
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return empty, err
	}
	state.State, state.UnknownReason, state.LaunchKey, state.CompletedKey, state.EndedIdle = "idle", "", "", key, false
	state.Tools, state.ClaudeStop = nil, nil
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(statePath, state); err != nil {
		return empty, err
	}
	receipt.State = "failed"
	return record.Status{Receipt: receipt, Result: result}, nil
}

// Reconcile checks alternative Claude stop evidence in order while the host holds the lifecycle lock.
func (s Session) Reconcile(ctx context.Context, key, dir, path string, spec record.Spec, receipt record.Receipt, binding record.SessionBinding, state *record.Lifecycle, previous record.Result, hasResult bool) (record.Status, error) {
	if recovered, handled, problem := s.reconcileClaudeAdmissionRejection(ctx, key, dir, path, spec, receipt, state); handled || problem != nil {
		return recovered, problem
	}
	if state.UnknownReason == "SESSION_TOOL_EVENT_MISMATCH" && state.LaunchKey == key {
		return s.reconcileClaudeMissedSubmit(ctx, key, dir, path, spec, receipt, state)
	}
	if state.UnknownReason == "SESSION_START_UNTRACKED" && state.LaunchKey == key {
		return s.reconcileClaudeUntrackedStart(ctx, key, dir, path, spec, receipt, state)
	}
	if state.UnknownReason == "SESSION_PROMPT_MISMATCH" && state.LaunchKey == key {
		if len(state.Tools) == 0 && spec.PreparedFrom != "" && state.PromptHash != record.Hash(record.SessionPrompt(dir, spec)) {
			return s.reconcileClaudePastedCompletion(ctx, key, dir, path, spec, receipt, state)
		}
		return s.reconcileClaudeChangedInput(ctx, key, dir, path, spec, receipt, binding, state, previous, hasResult)
	}
	status := record.Status{Receipt: receipt}
	if recovered, ok, problem := s.ReconcileClaudeCompletion(key, status, state, path, true); ok || problem != nil {
		return recovered, problem
	}
	if _, err := os.Stat(filepath.Join(dir, "interrupt-request.json")); err == nil {
		return s.reconcileClaudeInterrupted(ctx, key, dir, path, spec, receipt, binding, state, previous, hasResult)
	}
	if state.UnknownReason == "" && len(state.Tools) > 0 {
		return s.reconcileClaudeToolCompletion(ctx, key, dir, path, spec, receipt, state)
	}
	return s.reconcileClaudeChangedInput(ctx, key, dir, path, spec, receipt, binding, state, previous, hasResult)
}
