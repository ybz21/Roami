package pi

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
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// ReconcileCompletion settles a lost callback or interrupted turn when the Pi JSONL settlement marker proves stop.
func (s Session) ReconcileCompletion(key string, status record.Status, state *record.Lifecycle, path string) (record.Status, bool, error) {
	if state.Structured || state.Executor != "pi" || (state.State != "unknown" && state.State != "busy") ||
		state.LaunchKey != key || state.TurnID == "" || state.Binding.ProviderID != status.Binding.ProviderID ||
		state.ProviderConflict != nil {
		return status, false, nil
	}
	dir, err := s.Host.Directory(key)
	if err != nil {
		return status, false, nil
	}
	var spec record.Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Executor != "pi" {
		return status, false, nil
	}
	if record.Hash(record.SessionPrompt(dir, spec)) != state.PromptHash {
		return status, false, nil
	}
	switch state.UnknownReason {
	case "", "SESSION_INTERRUPTED", "SESSION_STOP_UNCONFIRMED", "SESSION_COMPLETION_MISMATCH":
	default:
		return status, false, nil
	}
	_, cancelErr := os.Stat(filepath.Join(dir, "cancel.json"))
	cancelled := cancelErr == nil

	result, evidence, toolCompletedAt := observedTerminal(*status.Binding, state.TurnID, state.PromptHash, cancelled, false)
	if result == nil || !process.Stopped(*status.Binding) {
		return status, false, nil
	}
	if !toolsStopped(dir, *status.Binding, *state, result, toolCompletedAt) {
		return status, false, nil
	}

	stopped := true
	result.InputStopped, result.OutcomeKnown = &stopped, &stopped
	if cancelled {
		result.State, result.ErrorCode, result.Summary = "cancelled", "", "Session task stopped after cancellation request"
	}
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
	state.State, state.UnknownReason, state.LaunchKey = "idle", "", ""
	state.CompletedKey, state.Tools, state.EndedIdle = key, map[string]bool{}, false
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(path, state); err != nil {
		return status, false, err
	}
	status.State, status.Result = result.State, result
	return status, true, nil
}

// Reconcile explicitly resolves an uncertain Pi session after proving transcript settlement and process stop.
func (s Session) Reconcile(ctx context.Context, key, dir, path string, spec record.Spec, receipt record.Receipt, binding record.SessionBinding, state *record.Lifecycle, previous record.Result, hasResult bool) (record.Status, error) {
	empty := record.Status{}
	if state.Structured || state.Executor != "pi" || state.State != "unknown" || state.LaunchKey != key ||
		state.TurnID == "" || state.ProviderConflict != nil || state.Binding.ProviderID != receipt.Binding.ProviderID ||
		state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID ||
		state.Binding.Directory != binding.Directory ||
		state.PromptHash != record.Hash(record.SessionPrompt(dir, spec)) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	reconcileInput := false
	switch state.UnknownReason {
	case "SESSION_PROMPT_MISMATCH":
		reconcileInput = true
	case "SESSION_INTERRUPTED", "SESSION_STOP_UNCONFIRMED", "SESSION_COMPLETION_MISMATCH":
	default:
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	_, cancelErr := os.Stat(filepath.Join(dir, "cancel.json"))
	cancelled := !reconcileInput && cancelErr == nil

	observe := func() (*record.Result, string, map[string]int64) {
		return observedTerminal(state.Binding, state.TurnID, state.PromptHash, cancelled, reconcileInput)
	}
	result, evidence, toolCompletedAt := observe()
	if result == nil || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	if hasResult && previous.StopEvidence != evidence {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if !toolsStopped(dir, state.Binding, *state, result, toolCompletedAt) {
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
	return record.Status{Receipt: receipt, Result: result}, nil
}

// Nested tool calls do not create top-level toolResult rows in Pi JSONL; completion of the parent
// toolResult (whose nestedCalls already rejected any "unfinished" entry) proves their finish.
func toolCompletedBefore(tool string, finishedMS int64, toolCompletedAt map[string]int64) bool {
	if ts := toolCompletedAt[tool]; ts > 0 && ts <= finishedMS {
		return true
	}
	if rest, ok := strings.CutPrefix(tool, "nested:"); ok {
		if parent, _, hasChild := strings.Cut(rest, ":"); hasChild && parent != "" {
			if ts := toolCompletedAt[parent]; ts > 0 && ts <= finishedMS {
				return true
			}
		}
	}
	if parent, _, hasSlash := strings.Cut(tool, "/"); hasSlash && parent != "" {
		if ts := toolCompletedAt[parent]; ts > 0 && ts <= finishedMS {
			return true
		}
	}
	return false
}

func toolsStopped(dir string, binding record.SessionBinding, state record.Lifecycle, result *record.Result, toolCompletedAt map[string]int64) bool {
	if len(state.Tools) == 0 {
		return true
	}
	completed := true
	for tool := range state.Tools {
		if strings.HasPrefix(tool, "subagent:") {
			return false
		}
		if !toolCompletedBefore(tool, result.FinishedMS, toolCompletedAt) {
			completed = false
		}
	}
	if completed {
		return true
	}
	var interrupt record.Interrupt
	return result.State == "cancelled" &&
		journal.Read(filepath.Join(dir, "interrupt-request.json"), &interrupt) == nil &&
		interrupt.Delivered &&
		interrupt.ResourceID == binding.ResourceID() &&
		interrupt.ProviderID == state.Binding.ProviderID &&
		interrupt.TurnID == state.TurnID &&
		interrupt.PromptHash == state.PromptHash
}
