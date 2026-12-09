package codex

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func (s Session) Reconcile(ctx context.Context, key, dir, path string, spec record.Spec, receipt record.Receipt, binding record.SessionBinding, state *record.Lifecycle, previous record.Result, hasResult bool) (record.Status, error) {
	empty := record.Status{}
	// Child completion notifications are retained diagnostics, not root identity changes.
	conflict := state.ProviderConflict
	foreignActivity := conflict != nil && (conflict.Executor != "codex" || conflict.Hook != "" || conflict.Type != "agent-turn-complete")
	untracked := untrackedCodexLaunch(state, spec, key)
	if state.Executor != "codex" || state.State != "unknown" || (!untracked && state.UnknownReason != "SESSION_PROMPT_MISMATCH") || state.LaunchKey != key || foreignActivity || state.Binding.ProviderID != receipt.Binding.ProviderID || state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID || state.Binding.Directory != binding.Directory || (!untracked && state.PromptHash != record.Hash(record.SessionPrompt(dir, spec))) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	observe := func() (*record.Result, string, map[string]int64) {
		if untracked {
			return codexUntrackedLaunchStop(state.Binding, dir, spec)
		}
		return codexObservedTerminal(state.Binding, state.TurnID, state.PromptHash, false, false, true)
	}
	result, evidence, commands := observe()
	if result == nil || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	if hasResult && previous.StopEvidence != evidence {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	for tool := range state.Tools {
		if strings.HasPrefix(tool, "subagent:") || commands[tool] <= 0 || commands[tool] > result.FinishedMS {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
		}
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
	if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || !hasResult && writer.Key != key {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	checked, latest, _ := observe()
	if checked == nil || latest != evidence || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	stopped := true
	result.InputStopped, result.OutcomeKnown, result.StopEvidence = &stopped, &stopped, evidence
	if err = journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return empty, err
	}
	state.State, state.UnknownReason, state.LaunchKey = "idle", "", ""
	state.CompletedKey, state.Tools, state.EndedIdle = key, map[string]bool{}, false
	state.UpdatedMS = time.Now().UnixMilli()
	if err = journal.Write(path, *state); err != nil {
		return empty, err
	}
	receipt.State = "failed"
	return record.Status{Receipt: receipt, Result: result}, nil
}
