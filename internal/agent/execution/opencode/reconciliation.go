package opencode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

// ReconcileCompletion settles a stopped OpenCode turn when its terminal callback was lost.
func (s Session) ReconcileCompletion(key string, status execrecord.Status, state *execrecord.Lifecycle, path string) (execrecord.Status, bool, error) {
	if state.Executor != "opencode" || (state.State != "unknown" && state.State != "busy") || state.LaunchKey != key || state.ProviderConflict != nil || status.Binding == nil || state.Binding.ProviderID != status.Binding.ProviderID {
		return status, false, nil
	}
	dir, err := s.Host.Directory(key)
	if err != nil {
		return status, false, nil
	}
	var spec execrecord.Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Executor != "opencode" {
		return status, false, nil
	}
	if state.TurnID == "" || execrecord.Hash(execrecord.SessionPrompt(dir, spec)) != state.PromptHash {
		return status, false, nil
	}
	switch state.UnknownReason {
	case "", "SESSION_INTERRUPTED", "SESSION_STOP_UNCONFIRMED", "SESSION_COMPLETION_MISMATCH":
	default:
		return status, false, nil
	}
	_, cancelErr := os.Stat(filepath.Join(dir, "cancel.json"))
	cancelled := cancelErr == nil
	result, evidence, commands := observedTerminal(*status.Binding, state.TurnID, state.PromptHash, cancelled, false)
	if result == nil || !process.Stopped(*status.Binding) {
		return status, false, nil
	}
	if !trackedToolsCompleted(state.Tools, commands, result.FinishedMS) {
		return status, false, nil
	}

	stopped := true
	result.InputStopped, result.OutcomeKnown = &stopped, &stopped
	if cancelled {
		result.State, result.Summary = "cancelled", "Session task stopped after cancellation request"
	}
	proof := execrecord.CompletionSource{
		ProviderID:       state.Binding.ProviderID,
		TurnID:           state.TurnID,
		TranscriptSHA256: evidence,
		FinishedMS:       result.FinishedMS,
	}
	proofPath := filepath.Join(dir, "completion-source.json")
	var prior execrecord.CompletionSource
	if err := journal.Read(proofPath, &prior); errors.Is(err, os.ErrNotExist) {
		if err := journal.Write(proofPath, proof); err != nil {
			return status, false, err
		}
	} else if err != nil {
		return status, false, err
	} else if prior != proof {
		return status, false, fmt.Errorf("SESSION_COMPLETION_EVIDENCE_CHANGED")
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return status, false, err
	}
	state.State, state.UnknownReason, state.LaunchKey, state.Tools = "idle", "", "", map[string]bool{}
	state.CompletedKey, state.EndedIdle = key, false
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(path, state); err != nil {
		return status, false, err
	}
	status.State, status.Result = result.State, result
	return status, true, nil
}

// Reconcile settles an uncertain OpenCode session only when SQLite and process checks prove stop evidence.
func (s Session) Reconcile(ctx context.Context, key, dir, path string, spec execrecord.Spec, receipt execrecord.Receipt, binding execrecord.SessionBinding, state *execrecord.Lifecycle, previous execrecord.Result, hasResult bool) (execrecord.Status, error) {
	empty := execrecord.Status{}
	if state.Executor != "opencode" || state.State != "unknown" || state.LaunchKey != key || state.ProviderConflict != nil ||
		state.Binding.ProviderID != receipt.Binding.ProviderID ||
		state.Binding.ResourceID() != binding.ResourceID() ||
		state.Binding.PID != binding.PID ||
		state.Binding.Directory != binding.Directory ||
		state.TurnID == "" ||
		state.PromptHash != execrecord.Hash(execrecord.SessionPrompt(dir, spec)) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	reconcileInput := state.UnknownReason == "SESSION_PROMPT_MISMATCH"
	if !reconcileInput {
		switch state.UnknownReason {
		case "SESSION_INTERRUPTED", "SESSION_COMPLETION_MISMATCH", "SESSION_STOP_UNCONFIRMED", "SESSION_TOOL_EVENT_MISMATCH":
		default:
			return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	_, cancelErr := os.Stat(filepath.Join(dir, "cancel.json"))
	cancelled := cancelErr == nil
	observe := func() (*execrecord.Result, string, map[string]int64) {
		return observedTerminal(state.Binding, state.TurnID, state.PromptHash, cancelled, reconcileInput)
	}
	result, evidence, commands := observe()
	if result == nil || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	if hasResult && previous.StopEvidence != evidence {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if !trackedToolsCompleted(state.Tools, commands, result.FinishedMS) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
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
	receipt.State = result.State
	return execrecord.Status{Receipt: receipt, Result: result}, nil
}

func trackedToolsCompleted(tools map[string]bool, completed map[string]int64, finishedMS int64) bool {
	for tool := range tools {
		if strings.HasPrefix(tool, "subagent:") || completed[tool] <= 0 || completed[tool] > finishedMS {
			return false
		}
	}
	return true
}
