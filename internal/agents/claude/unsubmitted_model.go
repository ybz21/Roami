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

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

const ClaudeUnsubmittedModelCode = "CLAUDE_LOCAL_MODEL_INPUT_NOT_EXECUTED"

const ClaudeUnsubmittedModelSourceFile = "local-model-submission-source.json"

type ClaudeUnsubmittedModelSource struct {
	Previous string `json:"previousLaunchKey"`
}

var claudeDefaultModelOutput = regexp.MustCompile("^<local-command-stdout>Set model to " + "`([A-Za-z0-9._:/-]+)`")

func (s Session) unsubmittedModelEvidence(dir string, spec record.Spec, receipt record.Receipt, state record.Lifecycle, source ClaudeUnsubmittedModelSource) string {
	if receipt.State != "submitting" || receipt.Binding == nil || receipt.Workspace == nil ||
		!spec.Persistent || spec.SessionID != receipt.Session || spec.PreparedFrom == "" ||
		state.InitialLaunch || state.TurnID == "" || state.PromptHash == record.Hash(record.SessionPrompt(dir, spec)) ||
		source.Previous == "" || source.Previous == spec.Key || !record.SamePreparedProvider(state.Binding, *receipt.Binding) {
		return ""
	}
	since, err := storedClaudeSubmissionTime(dir, spec, receipt)
	priorDir, priorErr := s.Host.Directory(source.Previous)
	if err != nil || priorErr != nil {
		return ""
	}
	var prior record.Spec
	var previous record.Receipt
	var stopped record.Result
	if journal.Read(filepath.Join(priorDir, "spec.json"), &prior) != nil || prior.Key != source.Previous ||
		prior.Executor != "claude" || !prior.Persistent || prior.PreparedFrom != spec.PreparedFrom ||
		prior.SessionID != spec.SessionID || state.PromptHash != record.Hash(record.SessionPrompt(priorDir, prior)) ||
		journal.Read(filepath.Join(priorDir, "receipt.json"), &previous) != nil || previous.Binding == nil ||
		previous.Session != receipt.Session || !record.SamePreparedProvider(*previous.Binding, *receipt.Binding) ||
		previous.Workspace == nil || *previous.Workspace != *receipt.Workspace ||
		journal.Read(filepath.Join(priorDir, "result.json"), &stopped) != nil ||
		stopped.State != "failed" || stopped.ErrorCode != "MODEL_ROUTE_NO_AVAILABLE_MEMBER" ||
		stopped.InputStopped == nil || !*stopped.InputStopped || stopped.OutcomeKnown == nil || !*stopped.OutcomeKnown ||
		stopped.FinishedMS <= 0 || stopped.FinishedMS > since || !record.EvidenceDigest.MatchString(stopped.StopEvidence) {
		return ""
	}
	binding := state.Binding
	path, info := ownedClaudeTranscriptPath(binding)
	if info == nil {
		return ""
	}
	file, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameClaudeInputFile(info, opened) {
		return ""
	}
	offset, suffix := claudeRecoveryPrefix(file, info.Size(), stopped.StopEvidence)
	if offset == 0 || !claudeUnsubmittedModelSuffix(suffix, binding, since) {
		return ""
	}
	priorSpec, err := os.Stat(filepath.Join(priorDir, "spec.json"))
	if err != nil {
		return ""
	}
	refusal := readClaudeAdmissionRejection(binding, state.TurnID, state.PromptHash, priorSpec.ModTime().UnixMilli(), io.NewSectionReader(file, 0, offset))
	if refusal == nil || refusal.ErrorCode != stopped.ErrorCode || refusal.FinishedMS != stopped.FinishedMS {
		return ""
	}
	after, err := file.Stat()
	current, problem := os.Lstat(path)
	if err != nil || problem != nil || !sameClaudeInputFile(info, after) || !sameClaudeInputFile(info, current) {
		return ""
	}
	// The prior receipt authenticates the prefix. The suffix must contain only local UI records.
	digest := sha256.New()
	digest.Write([]byte(stopped.StopEvidence))
	digest.Write(suffix)
	return hex.EncodeToString(digest.Sum(nil))
}

func claudeUnsubmittedModelSuffix(suffix []byte, binding record.SessionBinding, since int64) bool {
	if len(suffix) == 0 || suffix[len(suffix)-1] != '\n' {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(suffix))
	selected, exited := false, false
	for {
		var entry claudeAdmissionLocalRecord
		if err := decoder.Decode(&entry); err == io.EOF {
			return selected
		} else if err != nil || entry.Sidechain || entry.Compact ||
			entry.SessionID != "" && entry.SessionID != binding.ProviderID ||
			entry.Cwd != "" && !claudeInputDirectory(binding, entry.Cwd) {
			return false
		}
		switch entry.Type {
		case "file-history-snapshot", "last-prompt", "mode", "permission-mode", "atis-latch", "cost-state", "ai-title":
			continue
		case "user":
			stamp, err := time.Parse(time.RFC3339Nano, entry.Timestamp)
			if exited || err != nil || stamp.UnixMilli() < since || stamp.After(time.Now().Add(time.Second)) {
				return false
			}
			command, output := claudeAdmissionLocalCommand(decoder, entry, binding)
			value := strings.NewReplacer("\x1b[2m", "", "\x1b[22m", "").Replace(output)
			model := claudeDefaultModelOutput.FindStringSubmatch(value)
			switch {
			case !selected && claudeModelPickerCommand.MatchString(command) && model != nil &&
				claudeSameDefaultModelReceipt(output, model[1]):
				selected = true
			case selected && claudeLocalExitCommand.MatchString(command) && claudeLocalExitReceipt(output):
				exited = true
			default:
				return false
			}
		default:
			return false
		}
	}
}
