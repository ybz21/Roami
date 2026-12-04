package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

const LegacyCompletionCode = "CLAUDE_LEGACY_STOP_RECONCILED"

func (r claudeReportRecord) legacyQueuedInput() bool {
	return r.Type == "queue-operation" || r.Type == "attachment" && r.Attachment.Type == "queued_command"
}

// LegacyCompletedOutcome checks the original submitted prompt and a complete provider turn.
func LegacyCompletedOutcome(dir string, spec record.Spec, receipt record.Receipt, state record.Lifecycle) (*record.Result, string, error) {
	if state.Binding.NativeProcess != "" || state.PromptHash != record.Hash(record.SessionPrompt(dir, spec)) {
		return nil, "", fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	since, err := storedClaudeSubmissionTime(dir, spec, receipt)
	if err != nil {
		return nil, "", err
	}
	policy := claudeCompletionPolicy{allowUnobservedLegacyStop: true}
	result, digest, completed := observeClaudeTerminalEvidence(state.Binding, state.TurnID, state.PromptHash, since, "", policy)
	for tool := range state.Tools {
		if completed[tool] == 0 {
			return nil, "", fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
		}
	}
	if result == nil {
		return nil, "", fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	return result, digest, nil
}

// LegacyRecoveryDigest uses the recorded terminal outcome's recovery proof and pins its transcript.
func (s Session) LegacyRecoveryDigest(dir string, spec record.Spec, receipt record.Receipt, state record.Lifecycle, result record.Result) string {
	path, info := ownedClaudeTranscriptPath(state.Binding)
	if info == nil {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	digest := sha256.New()
	if !stableClaudeTranscript(path, file, info) || !s.RecoveryTranscriptValid(dir, spec, spec, receipt, state, result, false) {
		return ""
	}
	lines := transcriptLines(io.TeeReader(file, digest))
	matched := false
	for lines.Scan() {
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 {
			continue
		}
		var row claudeReportRecord
		if json.Unmarshal(line, &row) != nil {
			return ""
		}
		if matched && row.legacyQueuedInput() {
			return ""
		}
		if row.Type == "user" && row.SessionID == state.Binding.ProviderID && row.PromptID == state.TurnID {
			matched = true
		}
	}
	if !matched || lines.Err() != nil || !stableClaudeTranscript(path, file, info) {
		return ""
	}
	return hex.EncodeToString(digest.Sum(nil))
}
