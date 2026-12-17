package mcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	provider "github.com/ybz21/Roami/internal/agent/mcode"
)

func eligible(key string, state *record.Lifecycle, binding *record.SessionBinding) bool {
	return state.Executor == "mcode" && state.LaunchKey == key && !state.Structured &&
		state.ProviderConflict == nil && binding != nil && bindingsMatch(state.Binding, *binding)
}

func (s Session) ReconcileStatus(key string, status record.Status, state *record.Lifecycle, path string) (record.Status, bool, error) {
	isPromptMismatch := state.State == "unknown" && state.UnknownReason == "SESSION_PROMPT_MISMATCH"
	if (state.State != "busy" && !isPromptMismatch) || !eligible(key, state, status.Binding) {
		return status, false, nil
	}
	dir, err := s.Host.Directory(key)
	if err != nil {
		return status, false, err
	}
	var spec record.Spec
	if err := journal.Read(filepath.Join(dir, "spec.json"), &spec); err != nil {
		return status, false, err
	}
	if spec.Key != key || spec.Executor != "mcode" {
		return status, false, nil
	}
	expectedHash := record.Hash(record.SessionPrompt(dir, spec))
	if state.PromptHash == expectedHash {
		return s.settle(key, dir, status, state, path)
	}
	if !isPromptMismatch {
		return status, false, nil
	}
	matchedTurn, ok := provider.FindSubmittedTurnAfter(
		state.Binding.ProviderHome, state.Binding.ProviderID, state.Binding.Directory, state.TurnID, expectedHash,
	)
	if !ok {
		return status, false, nil
	}
	candidate := *state
	candidate.TurnID, candidate.PromptHash = matchedTurn, expectedHash
	settledStatus, settled, err := s.settle(key, dir, status, &candidate, path)
	if settled {
		*state = candidate
	}
	return settledStatus, settled, err
}

func (s Session) Reconcile(ctx context.Context, key, dir, path string, spec record.Spec, receipt record.Receipt, binding record.SessionBinding, state *record.Lifecycle, hasResult bool) (record.Status, error) {
	if hasResult || state.State != "unknown" || !eligible(key, state, receipt.Binding) ||
		binding.ResourceID() != state.Binding.ResourceID() || binding.PID != state.Binding.PID ||
		binding.Directory != state.Binding.Directory || binding.HostProof != state.Binding.HostProof ||
		binding.DirectoryProof != state.Binding.DirectoryProof ||
		spec.Key != key || spec.Executor != "mcode" {
		return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	expectedHash := record.Hash(record.SessionPrompt(dir, spec))
	candidate := *state
	if state.PromptHash != expectedHash {
		if state.UnknownReason != "SESSION_PROMPT_MISMATCH" {
			return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
		}
		matchedTurn, ok := provider.FindSubmittedTurnAfter(
			state.Binding.ProviderHome, state.Binding.ProviderID, state.Binding.Directory, state.TurnID, expectedHash,
		)
		if !ok {
			return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
		}
		candidate.TurnID, candidate.PromptHash = matchedTurn, expectedHash
	}
	if receipt.Workspace == nil || receipt.Workspace.Directory != binding.Directory {
		return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_REQUIRED")
	}
	root, release, err := s.Host.LockWorkspaceWriter(ctx, binding.Directory)
	if err != nil {
		return record.Status{}, err
	}
	defer release()
	var writer struct {
		Key string `json:"key"`
	}
	if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || writer.Key != key {
		return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return record.Status{}, err
	}
	status, settled, err := s.settle(key, dir, record.Status{Receipt: receipt}, &candidate, path)
	if settled {
		*state = candidate
	}
	if err == nil && !settled {
		err = fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	return status, err
}

func (s Session) settle(key, dir string, status record.Status, state *record.Lifecycle, path string) (record.Status, bool, error) {
	outcome, ok := Observe(state.Binding, state.TurnID, state.PromptHash)
	if !ok || !s.stopConfirmed(state.Binding) ||
		!provider.AllToolsSettled(state.Binding.ProviderHome, state.Binding.ProviderID, state.Binding.Directory, state.TurnID, state.Tools) {
		return status, false, nil
	}
	release, err := journal.Lock(filepath.Join(dir, "cancel.lock"))
	if err != nil {
		return status, false, err
	}
	defer release()
	cancelPath := filepath.Join(dir, "cancel.json")
	info, err := os.Lstat(cancelPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return status, false, fmt.Errorf("SESSION_CANCEL_CHECK_FAILED")
	}
	// Revalidate after acquiring the same lock used to publish a cancellation.
	checked, ok := Observe(state.Binding, state.TurnID, state.PromptHash)
	if !ok || checked != outcome || !s.stopConfirmed(state.Binding) ||
		!provider.AllToolsSettled(state.Binding.ProviderHome, state.Binding.ProviderID, state.Binding.Directory, state.TurnID, state.Tools) {
		return status, false, nil
	}
	proof, err := json.Marshal(outcome)
	if err != nil {
		return status, false, err
	}
	evidence := record.Hash(state.Binding.ProviderID + "\x00" + state.TurnID + "\x00" + string(proof))
	stopped := true
	result := &record.Result{State: "succeeded", Summary: output.Truncate(outcome.Answer, 32000), FinishedMS: outcome.FinishedMS,
		InputStopped: &stopped, OutcomeKnown: &stopped, StopEvidence: evidence}
	if outcome.Reason == "aborted" {
		result.State, result.Summary = "failed", "MCODE_TURN_ABORTED"
	}
	if outcome.Reason == "error" {
		result.State, result.Summary = "failed", "MCODE_TURN_FAILED"
	}
	if info != nil {
		result.State, result.Summary = "cancelled", "Session task stopped after cancellation request"
	}
	source := record.CompletionSource{ProviderID: state.Binding.ProviderID, TurnID: state.TurnID, TranscriptSHA256: evidence, FinishedMS: outcome.FinishedMS}
	sourcePath := filepath.Join(dir, "completion-source.json")
	var previous record.CompletionSource
	err = journal.Read(sourcePath, &previous)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := journal.Write(sourcePath, source); err != nil {
			return status, false, err
		}
	case err != nil:
		return status, false, err
	case previous != source:
		return status, false, fmt.Errorf("SESSION_COMPLETION_EVIDENCE_CHANGED")
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return status, false, err
	}
	state.State, state.UnknownReason, state.LaunchKey, state.Tools = "idle", "", "", nil
	state.CompletedKey, state.EndedIdle, state.UpdatedMS = key, false, time.Now().UnixMilli()
	if err := journal.Write(path, *state); err != nil {
		return status, false, err
	}
	status.State, status.Result = result.State, result
	return status, true, nil
}

func Verify(b record.SessionBinding, state record.Lifecycle, dir string, result record.Result) bool {
	var source record.CompletionSource
	if !bindingsMatch(b, state.Binding) || journal.Read(filepath.Join(dir, "completion-source.json"), &source) != nil ||
		source.ProviderID != b.ProviderID || source.TurnID != state.TurnID ||
		source.TranscriptSHA256 != result.StopEvidence || source.FinishedMS != result.FinishedMS {
		return false
	}
	outcome, ok := Observe(b, source.TurnID, state.PromptHash)
	if !ok || result.State != "cancelled" && !(result.State == "succeeded" && outcome.Reason == "stop" ||
		result.State == "failed" && (outcome.Reason == "aborted" || outcome.Reason == "error")) {
		return false
	}
	raw, err := json.Marshal(outcome)
	return err == nil && record.Hash(b.ProviderID+"\x00"+source.TurnID+"\x00"+string(raw)) == result.StopEvidence
}
