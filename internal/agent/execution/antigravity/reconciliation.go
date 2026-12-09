package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// ReconcileCompletion settles a busy Antigravity turn when a Stop callback was lost,
// requiring both process stop proof and verified transcript completion.
func (s Session) ReconcileCompletion(key string, status record.Status, state *record.Lifecycle, statePath string) (record.Status, bool, error) {
	if status.Binding == nil || state.Executor != "antigravity" || state.LaunchKey != key || state.State != "busy" ||
		state.TurnID == "" || state.PromptHash == "" || len(state.Tools) != 0 || state.ProviderConflict != nil ||
		state.Binding.ProviderID == "" || state.Binding.ProviderID != status.Binding.ProviderID ||
		state.Binding.ResourceID() != status.Binding.ResourceID() || state.Binding.PID != status.Binding.PID ||
		state.Binding.Directory != status.Binding.Directory {
		return status, false, nil
	}
	dir, err := s.Host.Directory(key)
	if err != nil {
		return status, false, nil
	}
	var spec record.Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Executor != "antigravity" ||
		record.Hash(record.SessionPrompt(dir, spec)) != state.PromptHash {
		return status, false, nil
	}
	_, cancelErr := os.Stat(filepath.Join(dir, "cancel.json"))
	cancelled := cancelErr == nil
	result, evidence := TranscriptOutcome(*status.Binding, state.TurnID, state.PromptHash, cancelled)
	if result == nil || !process.Stopped(*status.Binding) {
		return status, false, nil
	}
	stopped := true
	result.InputStopped, result.OutcomeKnown, result.StopEvidence = &stopped, &stopped, evidence
	proof := record.CompletionSource{
		ProviderID:       state.Binding.ProviderID,
		TurnID:           state.TurnID,
		TranscriptSHA256: evidence,
		FinishedMS:       result.FinishedMS,
	}
	proofPath := filepath.Join(dir, "completion-source.json")
	var prior record.CompletionSource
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
	state.State, state.LaunchKey, state.Tools = "idle", "", map[string]bool{}
	state.CompletedKey, state.EndedIdle = key, false
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(statePath, *state); err != nil {
		return status, false, err
	}
	status.State, status.Result = result.State, result
	return status, true, nil
}

// Reconcile settles an unknown Antigravity execution only after double-checking stop proof,
// transcript evidence stability, and workspace writer ownership.
func (s Session) Reconcile(ctx context.Context, key, dir, statePath string, spec record.Spec, receipt record.Receipt, binding record.SessionBinding, state *record.Lifecycle, previous record.Result, hasResult bool) (record.Status, error) {
	empty := record.Status{}
	if state.Executor != "antigravity" || state.State != "unknown" || state.LaunchKey != key ||
		state.ProviderConflict != nil || state.TurnID == "" || len(state.Tools) != 0 ||
		receipt.Binding == nil || state.Binding.ProviderID != receipt.Binding.ProviderID ||
		state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID ||
		state.Binding.Directory != binding.Directory ||
		state.PromptHash != record.Hash(record.SessionPrompt(dir, spec)) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	_, cancelErr := os.Stat(filepath.Join(dir, "cancel.json"))
	cancelled := cancelErr == nil
	observe := func() (*record.Result, string) {
		return TranscriptOutcome(state.Binding, state.TurnID, state.PromptHash, cancelled)
	}
	result, evidence := observe()
	if result == nil || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	if hasResult && previous.StopEvidence != evidence {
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
	if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || !hasResult && writer.Key != key {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	checked, latest := observe()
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
	if err = journal.Write(statePath, *state); err != nil {
		return empty, err
	}
	receipt.State = result.State
	return record.Status{Receipt: receipt, Result: result}, nil
}
