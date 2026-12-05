package claude

import (
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// RecoveryTranscriptValid checks the proof matching the recorded outcome.
func (s Session) RecoveryTranscriptValid(dir string, spec, prior record.Spec, receipt record.Receipt, state record.Lifecycle, result record.Result, localModelOnly bool) bool {
	binding := *receipt.Binding
	if localModelOnly {
		var anchor ClaudeUnsubmittedModelSource
		if !state.EndedIdle || spec.Model == "" || spec.AllowMetered || result.ExecutionStarted == nil || *result.ExecutionStarted ||
			!record.EvidenceDigest.MatchString(result.StopEvidence) ||
			journal.Read(filepath.Join(dir, ClaudeUnsubmittedModelSourceFile), &anchor) != nil ||
			s.unsubmittedModelEvidence(dir, prior, receipt, state, anchor) != result.StopEvidence {
			return false
		}
	} else if result.ErrorCode == ClaudeReadonlyLossCode {
		if !s.ReadonlyLossRecoveryProven(state, dir, prior, receipt, result) {
			return false
		}
	} else if result.ErrorCode == LegacyCompletionCode {
		terminal, digest, err := LegacyCompletedOutcome(dir, prior, receipt, state)
		if err != nil || !record.EvidenceDigest.MatchString(result.StopEvidence) || digest != result.StopEvidence || terminal.FinishedMS != result.FinishedMS {
			return false
		}
	} else if result.ErrorCode == "CLAUDE_SESSION_INTERRUPTED" {
		if !claudeInterruptedRecoveryProven(state, dir, result) {
			return false
		}
	} else if result.ErrorCode == "CLAUDE_MODEL_REQUEST_FAILED_AFTER_TOOLS" || result.ErrorCode == ClaudeToolPermissionDenied {
		if !claudeToolFailureRecoveryProven(state, dir, prior, receipt, result) {
			return false
		}
	} else if progress, _, _ := claudeReportWithExit(binding, state.TurnID, state.PromptHash, dir, state.EndedIdle); progress == nil && !claudeSuccessfulRecoveryProven(state, dir, prior, receipt, result) &&
		!claudeAdmissionRecoveryProven(state, dir, result) {
		observed, digest := claudeExplicitRejectionEvidence(binding, state.TurnID, state.PromptHash)
		if result.ErrorCode != "CLAUDE_API_REQUEST_FAILED" || observed == nil || !record.EvidenceDigest.MatchString(result.StopEvidence) || result.StopEvidence != digest {
			return false
		}
	}
	return true
}
