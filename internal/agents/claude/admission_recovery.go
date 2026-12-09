package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	execoutput "github.com/ybz21/Roami/internal/agent/execution/output"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

const claudeAdmissionRecoverySuffixLimit = 64 << 10

func claudeAdmissionRecoveryProven(state execrecord.Lifecycle, dir string, result execrecord.Result) bool {
	spec, err := os.Stat(filepath.Join(dir, "spec.json"))
	if err != nil {
		return false
	}
	return verifyClaudeRecoveryPrefix(state, result, func(input io.Reader) bool {
		refusal := readClaudeAdmissionRejection(state.Binding, state.TurnID, state.PromptHash, spec.ModTime().UnixMilli(), input)
		return refusal != nil && refusal.ErrorCode == result.ErrorCode && refusal.FinishedMS == result.FinishedMS
	})
}

func claudeToolFailureRecoveryProven(state execrecord.Lifecycle, dir string, spec execrecord.Spec, receipt execrecord.Receipt, result execrecord.Result) bool {
	since, err := storedClaudeSubmissionTime(dir, spec, receipt)
	if err != nil {
		return false
	}
	return verifyClaudeRecoveryPrefix(state, result, func(input io.Reader) bool {
		refusal, _ := readClaudeTerminalOutcome(state.Binding, state.TurnID, state.PromptHash, since, "", claudeToolCompletion, input)
		return refusal != nil && refusal.State == result.State && refusal.ErrorCode == result.ErrorCode &&
			refusal.Summary == result.Summary && refusal.FinishedMS == result.FinishedMS
	})
}

func claudeInterruptedRecoveryProven(state execrecord.Lifecycle, dir string, result execrecord.Result) bool {
	intent, ok := matchingClaudeInterrupt(dir, state.Binding, state.TurnID, state.PromptHash)
	if !ok {
		return false
	}
	return verifyClaudeRecoveryPrefix(state, result, func(input io.Reader) bool {
		terminal, digest, _ := readClaudeInterruptedEvidence(state.Binding, state.TurnID, state.PromptHash, intent.CreatedMS, input)
		return terminal != nil && digest == result.StopEvidence && terminal.FinishedMS == result.FinishedMS
	})
}

func claudeSuccessfulRecoveryProven(state execrecord.Lifecycle, dir string, spec execrecord.Spec, receipt execrecord.Receipt, result execrecord.Result) bool {
	if result.State != "succeeded" || result.ErrorCode != "" || result.ExitCode != 0 || result.FinishedMS <= 0 {
		return false
	}
	since, err := storedClaudeSubmissionTime(dir, spec, receipt)
	if err != nil {
		return false
	}
	return verifyClaudeRecoveryTranscriptPrefix(state, result, func(input io.Reader) bool {
		finished, _ := readClaudeTerminalOutcome(state.Binding, state.TurnID, state.PromptHash, since, "", claudeStopHook, input)
		return finished != nil && finished.State == result.State && finished.FinishedMS == result.FinishedMS &&
			execoutput.Truncate(finished.Summary, 32000) == result.Summary
	})
}

func verifyClaudeRecoveryPrefix(state execrecord.Lifecycle, result execrecord.Result, verify func(io.Reader) bool) bool {
	return result.State == "failed" && verifyClaudeRecoveryTranscriptPrefix(state, result, verify)
}

// Local receipts can follow the recorded stop without modifying its evidence.
func verifyClaudeRecoveryTranscriptPrefix(state execrecord.Lifecycle, result execrecord.Result, verify func(io.Reader) bool) bool {
	if !execrecord.EvidenceDigest.MatchString(result.StopEvidence) {
		return false
	}
	binding := state.Binding
	path, info := ownedClaudeTranscriptPath(binding)
	if info == nil {
		return false
	}
	file, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameClaudeInputFile(info, opened) {
		return false
	}
	offset, suffix := claudeRecoveryPrefix(file, info.Size(), result.StopEvidence)
	if offset == 0 {
		return false
	}
	if !verify(io.NewSectionReader(file, 0, offset)) {
		return false
	}
	if !validClaudeRecoverySuffix(suffix, binding, state, result.ErrorCode == "CLAUDE_SESSION_INTERRUPTED") &&
		!(result.State == "failed" && boundClaudeRejectionTail(io.NewSectionReader(file, 0, offset), suffix, binding, result.FinishedMS)) {
		return false
	}
	after, err := file.Stat()
	current, problem := os.Lstat(path)
	return err == nil && problem == nil && sameClaudeInputFile(info, after) && sameClaudeInputFile(info, current)
}

func boundClaudeRejectionTail(prefix io.Reader, suffix []byte, binding execrecord.SessionBinding, finishedMS int64) bool {
	if len(suffix) == 0 || suffix[len(suffix)-1] != '\n' {
		return false
	}
	tail := json.NewDecoder(bytes.NewReader(suffix))
	type metadata struct {
		claudeInterruptedRecord
		Leaf string `json:"leafUuid"`
	}
	owned := func(entry metadata) bool {
		return entry.SessionID == binding.ProviderID && entry.Cwd == "" && entry.PromptID == "" &&
			entry.UUID == "" && !entry.Meta && !entry.Sidechain && !entry.Compact
	}
	var last, cost metadata
	var extra json.RawMessage
	if tail.Decode(&last) != nil || last.Type != "last-prompt" || !owned(last) ||
		!execrecord.ConversationID.MatchString(last.Leaf) || tail.Decode(&cost) != nil || cost.Type != "cost-state" ||
		cost.Leaf != "" || !owned(cost) || tail.Decode(&extra) != io.EOF {
		return false
	}
	// The UI cursor must point to the already verified rejection, not a later input.
	records := json.NewDecoder(prefix)
	for {
		var record claudeFailureRecord
		if records.Decode(&record) != nil {
			return false
		}
		if record.UUID != last.Leaf {
			continue
		}
		stamp, err := time.Parse(time.RFC3339Nano, record.Timestamp)
		return err == nil && stamp.UnixMilli() == finishedMS && record.Type == "assistant" &&
			record.SessionID == binding.ProviderID && record.APIError && !record.Sidechain
	}
}

func claudeRecoveryPrefix(file *os.File, size int64, evidence string) (int64, []byte) {
	start := max(0, size-claudeAdmissionRecoverySuffixLimit)
	digest := sha256.New()
	if _, err := io.CopyN(digest, file, start); err != nil {
		return 0, nil
	}
	tail, err := io.ReadAll(io.LimitReader(file, claudeAdmissionRecoverySuffixLimit+1))
	if err != nil || int64(len(tail)) != size-start {
		return 0, nil
	}
	expected, _ := hex.DecodeString(evidence)
	for len(tail) != 0 {
		length := bytes.IndexByte(tail, '\n') + 1
		if length == 0 {
			length = len(tail)
		}
		digest.Write(tail[:length])
		start += int64(length)
		tail = tail[length:]
		if bytes.Equal(digest.Sum(nil), expected) {
			return start, tail
		}
	}
	return 0, nil
}

type claudeAdmissionLocalRecord struct {
	claudeInterruptedRecord
	Content string `json:"content"`
	Run     *struct {
		Name string  `json:"command"`
		Args *string `json:"args"`
	} `json:"commandRun"`
}

func (r claudeAdmissionLocalRecord) ownedBy(binding execrecord.SessionBinding) bool {
	return r.SessionID == binding.ProviderID && r.Cwd != "" &&
		execrecord.ConversationID.MatchString(r.UUID) && claudeInputDirectory(binding, r.Cwd)
}

var claudeModelDefaultNotice = regexp.MustCompile(`^\n     ANTHROPIC_MODEL is set to ` + "`[a-zA-Z0-9._:/-]+`" + ` — new sessions use that while it is set$`)

func claudeSameDefaultModelReceipt(value, model string) bool {
	if model == "" {
		return false
	}
	value = strings.NewReplacer("\x1b[2m", "", "\x1b[22m", "").Replace(value)
	value, ok := strings.CutPrefix(value, "<local-command-stdout>Set model to `"+model+"` and saved as your default for new sessions")
	if !ok {
		return false
	}
	value, ok = strings.CutSuffix(value, "</local-command-stdout>")
	return ok && (value == "" || claudeModelDefaultNotice.MatchString(value))
}

func validClaudeRecoverySuffix(suffix []byte, binding execrecord.SessionBinding, state execrecord.Lifecycle, interrupted bool) bool {
	if len(suffix) == 0 {
		return true
	}
	if !state.EndedIdle || suffix[len(suffix)-1] != '\n' {
		return false
	}
	suffix = withoutVerifiedClaudeModelSelection(suffix, binding, state.SelectedModel)
	decoder := json.NewDecoder(bytes.NewReader(suffix))
	requiresExit, closed := false, false
	for {
		var entry claudeAdmissionLocalRecord
		if err := decoder.Decode(&entry); err == io.EOF {
			return closed || !requiresExit
		} else if err != nil || entry.Sidechain || entry.Compact || entry.SessionID != "" && entry.SessionID != binding.ProviderID ||
			entry.Cwd != "" && !claudeInputDirectory(binding, entry.Cwd) {
			return false
		}
		switch entry.Type {
		case "file-history-snapshot", "last-prompt", "mode", "permission-mode", "atis-latch", "cost-state", "ai-title":
			continue
		case "system":
			// Older Claude exits can leave bookkeeping only after a cancelled model picker.
			requiresExit = requiresExit || !interrupted
			var output claudeAdmissionLocalRecord
			if closed || !entry.ownedBy(binding) || entry.Subtype != "local_command" || entry.Meta ||
				entry.Run != nil || !claudeModelPickerCommand.MatchString(entry.Content) ||
				decoder.Decode(&output) != nil || output.Type != "system" || output.Subtype != "local_command" ||
				output.Sidechain || output.Meta || output.Compact || !output.ownedBy(binding) ||
				output.Parent != entry.UUID || output.UUID == entry.UUID || output.Cwd != entry.Cwd ||
				output.Run == nil || output.Run.Name != "model" || output.Run.Args == nil || *output.Run.Args != "" ||
				output.Content != "<local-command-stdout>Kept model as `"+state.ConfiguredModel()+"`</local-command-stdout>" {
				return false
			}
		case "user":
			if closed {
				return false
			}
			requiresExit = true
			command, output := claudeAdmissionLocalCommand(decoder, entry, binding)
			switch {
			case claudeLocalExitCommand.MatchString(command) && claudeLocalExitReceipt(output):
				closed = true
			case claudeModelPickerCommand.MatchString(command) && claudeSameDefaultModelReceipt(output, state.ConfiguredModel()):
			default:
				return false
			}
		default:
			return false
		}
	}
}

// The model controller saves this digest only after verifying a session-only selection.
func withoutVerifiedClaudeModelSelection(suffix []byte, binding execrecord.SessionBinding, selected *execrecord.ClaudeModelSelection) []byte {
	if selected == nil || selected.SessionID != binding.ID || selected.ProviderID != binding.ProviderID || selected.Proof.PromptID == "" || !execrecord.EvidenceDigest.MatchString(selected.Proof.Digest) {
		return suffix
	}
	expected, _ := hex.DecodeString(selected.Proof.Digest)
	digest := sha256.New()
	for rest := suffix; len(rest) != 0; {
		length := bytes.IndexByte(rest, '\n') + 1
		if length == 0 {
			break
		}
		digest.Write(rest[:length])
		rest = rest[length:]
		if bytes.Equal(digest.Sum(nil), expected) {
			return rest
		}
	}
	return suffix
}

func claudeAdmissionLocalCommand(decoder *json.Decoder, caveat claudeAdmissionLocalRecord, binding execrecord.SessionBinding) (string, string) {
	if !caveat.ownedBy(binding) || !caveat.Meta || caveat.PromptID == "" || claudeReportText(caveat.Message.Content) != ClaudeLocalCommandCaveat {
		return "", ""
	}
	previous := caveat
	var text [2]string
	for index := range text {
		var entry claudeAdmissionLocalRecord
		if decoder.Decode(&entry) != nil || entry.Type != "user" || !entry.ownedBy(binding) ||
			entry.Meta || entry.Sidechain || entry.Compact || entry.UUID == previous.UUID ||
			entry.Parent != previous.UUID || entry.PromptID != caveat.PromptID || entry.Cwd != caveat.Cwd ||
			json.Unmarshal(entry.Message.Content, &text[index]) != nil {
			return "", ""
		}
		previous = entry
	}
	return text[0], text[1]
}
