package claude

import (
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// A matched Stop/idle pair may arrive before the final child process exits.
func (s Session) ReconcileClaudeCompletion(key string, status record.Status, state *record.Lifecycle, statePath string, explicit bool) (record.Status, bool, error) {
	if state.Executor != "claude" || state.Structured || state.State != "unknown" || state.UnknownReason != "SESSION_STOP_UNCONFIRMED" || state.ProviderConflict != nil || state.LaunchKey != key || len(state.Tools) != 0 || state.Binding.ProviderID != status.Binding.ProviderID || state.Binding.ResourceID() != status.Binding.ResourceID() || state.Binding.PID != status.Binding.PID || state.Binding.Directory != status.Binding.Directory {
		return status, false, nil
	}
	candidate := state.ClaudeStop
	matched := candidate != nil && candidate.Idle && candidate.PromptID == state.TurnID && candidate.PromptHash == state.PromptHash
	if !matched && (!explicit || candidate != nil) {
		return status, false, nil
	}
	dir, _ := s.Host.Directory(key)
	var spec record.Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Executor != "claude" || record.Hash(record.SessionPrompt(dir, spec)) != state.PromptHash {
		return status, false, nil
	}
	var summary, digest string
	if matched {
		summary = candidate.Summary
		digest = record.Hash(key + "\x00" + state.Binding.ProviderID + "\x00" + candidate.PromptID + "\x00" + candidate.PromptHash + "\x00" + summary)
	} else {
		// Older hosts retained the matched-idle reason, but discarded its summary.
		progress, _, _ := claudeReportWithExit(state.Binding, state.TurnID, state.PromptHash, dir, false)
		if progress == nil {
			return status, false, nil
		}
		// Metadata writes change mtime without starting another provider action.
		activityMS := progress.ActivityMS
		if activityMS == 0 {
			activityMS = progress.ObservedMS
		}
		if activityMS > state.UpdatedMS || !process.Stopped(state.Binding) {
			return status, false, nil
		}
		checked, _, _ := claudeReportWithExit(state.Binding, state.TurnID, state.PromptHash, dir, false)
		if checked == nil || checked.SourceDigest != progress.SourceDigest {
			return status, false, nil
		}
		summary, digest = progress.Summary, progress.SourceDigest
	}
	if !process.Stopped(state.Binding) {
		return status, false, nil
	}
	stopped := true
	result := &record.Result{State: "succeeded", Summary: summary, FinishedMS: state.UpdatedMS, InputStopped: &stopped, OutcomeKnown: &stopped, StopEvidence: digest}
	if _, err := os.Stat(filepath.Join(dir, "cancel.json")); err == nil {
		result.State = "cancelled"
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return status, false, err
	}
	state.State, state.LaunchKey, state.UnknownReason, state.CompletedKey = "idle", "", "", key
	state.ClaudeStop = nil
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(statePath, state); err != nil {
		return status, false, err
	}
	status.State, status.Result, status.Progress, status.ObservationErrorCode = result.State, result, nil, ""
	return status, true, nil
}
