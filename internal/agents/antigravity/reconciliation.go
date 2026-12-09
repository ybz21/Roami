package antigravity

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func checkCancelMarker(dir string) (bool, error) {
	info, err := os.Stat(filepath.Join(dir, "cancel.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("SESSION_CANCEL_CHECK_FAILED: %w", err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("SESSION_CANCEL_CHECK_FAILED")
	}
	return true, nil
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// bindingsMatch verifies all security identity fields between two recorded session bindings.
func bindingsMatch(a, b record.SessionBinding) bool {
	if a.Name != b.Name || a.ID != b.ID || a.TmuxID != b.TmuxID || a.NativeProcess != b.NativeProcess ||
		a.Created != b.Created || a.Server != b.Server || a.Pane != b.Pane || a.PID <= 0 || a.PID != b.PID ||
		a.Directory == "" || a.Directory != b.Directory ||
		a.ProviderID == "" || a.ProviderID != b.ProviderID ||
		a.HostProof == "" || a.HostProof != b.HostProof ||
		a.DirectoryProof == "" || a.DirectoryProof != b.DirectoryProof ||
		a.ProviderHome == "" || a.ProviderHome != b.ProviderHome ||
		a.ProviderHomeProof == "" || a.ProviderHomeProof != b.ProviderHomeProof ||
		!boolPtrEqual(a.ProviderHomeExplicit, b.ProviderHomeExplicit) ||
		a.Scope == "" || a.Scope != b.Scope ||
		a.ResourceID() != b.ResourceID() {
		return false
	}
	if a.Processes[a.PID] == "" || !maps.Equal(a.Processes, b.Processes) || !maps.Equal(a.ForeignProcesses, b.ForeignProcesses) {
		return false
	}
	return true
}

// ReconcileCompletion settles a busy Antigravity turn when a Stop callback was lost,
// requiring full binding identity equality, process stop proof, fail-closed cancel checks,
// and verified transcript completion.
func (s Session) ReconcileCompletion(key string, status record.Status, state *record.Lifecycle, statePath string) (record.Status, bool, error) {
	if status.Binding == nil || state.Executor != "antigravity" || state.LaunchKey != key || state.State != "busy" ||
		state.TurnID == "" || state.PromptHash == "" || len(state.Tools) != 0 || state.ProviderConflict != nil ||
		!bindingsMatch(state.Binding, *status.Binding) {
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
	cancelled, err := checkCancelMarker(dir)
	if err != nil {
		return status, false, err
	}
	result, evidence := TranscriptOutcome(state.Binding, state.TurnID, state.PromptHash, cancelled)
	if result == nil || !process.Stopped(state.Binding) {
		return status, false, nil
	}
	// Serialize final cancel check and terminal publication against cancelSession via leaf cancel.lock.
	cancelUnlock, err := journal.Lock(filepath.Join(dir, "cancel.lock"))
	if err != nil {
		return status, false, err
	}
	cancelledNow, err := checkCancelMarker(dir)
	if err != nil {
		cancelUnlock()
		return status, false, err
	}
	if cancelledNow != cancelled {
		cancelUnlock()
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
			cancelUnlock()
			return status, false, err
		}
	} else if err != nil {
		cancelUnlock()
		return status, false, err
	} else if prior != proof {
		cancelUnlock()
		return status, false, fmt.Errorf("SESSION_COMPLETION_EVIDENCE_CHANGED")
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		cancelUnlock()
		return status, false, err
	}
	cancelUnlock()
	state.State, state.LaunchKey, state.Tools = "idle", "", map[string]bool{}
	state.CompletedKey, state.EndedIdle = key, false
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(statePath, *state); err != nil {
		return status, false, err
	}
	status.State, status.Result = result.State, result
	return status, true, nil
}

// Reconcile settles an unknown Antigravity execution only after double-checking binding equality,
// stop proof, transcript evidence stability, fail-closed cancel status, and workspace writer ownership.
func (s Session) Reconcile(ctx context.Context, key, dir, statePath string, spec record.Spec, receipt record.Receipt, binding record.SessionBinding, state *record.Lifecycle, previous record.Result, hasResult bool) (record.Status, error) {
	empty := record.Status{}
	if state.Executor != "antigravity" || state.State != "unknown" || state.LaunchKey != key ||
		state.ProviderConflict != nil || state.TurnID == "" || len(state.Tools) != 0 ||
		receipt.Binding == nil || !bindingsMatch(state.Binding, *receipt.Binding) ||
		state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID ||
		state.Binding.Directory != binding.Directory ||
		state.Binding.HostProof != binding.HostProof ||
		state.Binding.DirectoryProof != binding.DirectoryProof ||
		state.PromptHash != record.Hash(record.SessionPrompt(dir, spec)) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	cancelled, err := checkCancelMarker(dir)
	if err != nil {
		return empty, err
	}
	observe := func(wantCancelled bool) (*record.Result, string) {
		return TranscriptOutcome(state.Binding, state.TurnID, state.PromptHash, wantCancelled)
	}
	result, evidence := observe(cancelled)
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
	// Finish all transcript and stop verification before acquiring leaf cancel.lock.
	checked, latest := observe(cancelled)
	if checked == nil || latest != evidence || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	cancelUnlock, err := journal.Lock(filepath.Join(dir, "cancel.lock"))
	if err != nil {
		return empty, err
	}
	cancelledNow, err := checkCancelMarker(dir)
	if err != nil {
		cancelUnlock()
		return empty, err
	}
	if cancelledNow != cancelled {
		cancelUnlock()
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	stopped := true
	result.InputStopped, result.OutcomeKnown, result.StopEvidence = &stopped, &stopped, evidence
	if err = journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		cancelUnlock()
		return empty, err
	}
	cancelUnlock()
	state.State, state.UnknownReason, state.LaunchKey = "idle", "", ""
	state.CompletedKey, state.Tools, state.EndedIdle = key, map[string]bool{}, false
	state.UpdatedMS = time.Now().UnixMilli()
	if err = journal.Write(statePath, *state); err != nil {
		return empty, err
	}
	receipt.State = result.State
	return record.Status{Receipt: receipt, Result: result}, nil
}
