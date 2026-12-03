package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// A local model picker has its own prompt ID but does not execute another user turn.
func claudeSameModelSuffix(data []byte, binding record.SessionBinding, turn, promptHash, summary string, finished int64, models ...string) bool {
	if len(data) == 0 || data[len(data)-1] != '\n' || turn == "" || len(models) == 0 || summary == "" || finished <= 0 {
		return false
	}
	command := regexp.MustCompile(`^<command-name>/model</command-name>\n[ \t]*<command-message>model</command-message>\n[ \t]*<command-args>([^\r\n` + "`" + `]*)</command-args>$`)
	matched, terminal, phase := false, false, 0
	var localPrompt, argument, latestModel string
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var r claudeInterruptedRecord
		if json.Unmarshal(line, &r) != nil || r.Sidechain {
			return false
		}
		if r.SessionID != "" && r.SessionID != binding.ProviderID || r.Cwd != "" && r.Cwd != binding.Directory {
			return false
		}
		if !matched {
			if r.Type == "user" && !r.Meta && !r.Compact && r.PromptID == turn && ClaudeInputHash(claudeReportText(r.Message.Content), promptHash) == promptHash {
				matched = true
			}
			continue
		}
		if !terminal {
			if r.Type == "user" && !r.Meta && !r.Compact && r.PromptID != turn {
				return false
			}
			if r.Type == "assistant" && claudeReportText(r.Message.Content) == summary {
				stamp, err := time.Parse(time.RFC3339Nano, r.Timestamp)
				if err != nil || stamp.UnixMilli() > finished {
					return false
				}
				terminal = true
			}
			continue
		}
		switch r.Type {
		case "file-history-snapshot", "last-prompt", "mode", "permission-mode", "atis-latch", "cost-state", "ai-title":
		case "attachment":
			if latestModel != "" || phase != 0 || (r.Attachment.Type != "prompt_snapshot" && r.Attachment.Type != "hook_success") {
				return false
			}
		case "system":
			if r.Subtype != "stop_hook_summary" && r.Subtype != "turn_duration" {
				return false
			}
		case "user":
			if r.SessionID != binding.ProviderID || r.Cwd != binding.Directory || r.PromptID == "" || r.PromptID == turn {
				return false
			}
			var text string
			if json.Unmarshal(r.Message.Content, &text) != nil {
				return false
			}
			switch phase {
			case 0:
				if !r.Meta || text != ClaudeLocalCommandCaveat {
					return false
				}
				localPrompt = r.PromptID
				phase = 1
			case 1:
				match := command.FindStringSubmatch(text)
				if r.Meta || r.PromptID != localPrompt || match == nil {
					return false
				}
				argument, phase = match[1], 2
			case 2:
				modelReply, prefix := strings.CutPrefix(text, "<local-command-stdout>Set model to `")
				selected, _, quoted := strings.Cut(modelReply, "`")
				if r.Meta || r.PromptID != localPrompt || !prefix || !quoted || selected == "" ||
					argument != "" && selected != argument || !strings.HasSuffix(text, "</local-command-stdout>") {
					return false
				}
				latestModel, phase = selected, 0
			}
		default:
			return false
		}
	}
	return matched && terminal && latestModel != "" && slices.Contains(models, latestModel) && phase == 0
}

func (s Session) ClaudeCompletedModelRun(state record.Lifecycle) (record.Result, bool) {
	if state.Executor != "claude" || state.State != "unknown" || state.UnknownReason != "" || state.LaunchKey != "" || state.CompletedKey == "" || state.EndedIdle || state.ProviderConflict != nil || state.ModelSelection != nil || len(state.Tools) != 0 {
		return record.Result{}, false
	}
	dir, err := s.Host.Directory(state.CompletedKey)
	if err != nil {
		return record.Result{}, false
	}
	var spec record.Spec
	var receipt record.Receipt
	var result record.Result
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Key != state.CompletedKey || spec.Executor != "claude" || journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil || receipt.Binding == nil || !reflect.DeepEqual(*receipt.Binding, state.Binding) || journal.Read(filepath.Join(dir, "result.json"), &result) != nil || !ClaudeModelIdleResult(result) || state.PromptHash != record.Hash(record.SessionPrompt(dir, spec)) {
		return record.Result{}, false
	}
	return result, true
}

func (s Session) ProvenClaudeModelIdle(state record.Lifecycle) (record.Lifecycle, string, bool) {
	result, ok := s.ClaudeCompletedModelRun(state)
	if !ok {
		return state, "", false
	}
	if result.State == "succeeded" {
		models := []string{state.ClaudeTranscriptModel()}
		if state.SelectedModel != nil && state.SelectedModel.NativeDisplay != "" {
			models = append(models, state.SelectedModel.NativeDisplay)
		}
		if _, proof, ok := ClaudeObservedModelCheckpoint(state, result, models...); ok {
			state.State = "idle"
			return state, proof, true
		}
		return state, "", false
	}
	path, info := claudeTranscriptPath(state.Binding)
	if info == nil || info.Size() > 64<<20 {
		return state, "", false
	}
	file, err := os.Open(path)
	if err != nil {
		return state, "", false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(opened, info) {
		return state, "", false
	}
	data, err := io.ReadAll(io.LimitReader(file, (64<<20)+1))
	if err != nil || len(data) > 64<<20 || !claudeModelIdleTranscript(data, state, result) {
		return state, "", false
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(opened, after) || opened.Size() != after.Size() || !opened.ModTime().Equal(after.ModTime()) || int64(len(data)) != after.Size() || !process.Stopped(state.Binding) {
		return state, "", false
	}
	digest := sha256.Sum256(data)
	state.State = "idle"
	return state, hex.EncodeToString(digest[:]), true
}

func ClaudeModelIdleResult(result record.Result) bool {
	if result.InputStopped == nil || !*result.InputStopped || result.OutcomeKnown == nil || !*result.OutcomeKnown {
		return false
	}
	return result.State == "succeeded" || (result.State == "failed" && result.ErrorCode == "CLAUDE_COMPACTION_INPUT_REJECTED" && record.EvidenceDigest.MatchString(result.StopEvidence))
}

func claudeModelIdleTranscript(data []byte, state record.Lifecycle, result record.Result) bool {
	if result.State == "succeeded" {
		return claudeSameModelSuffix(data, state.Binding, state.TurnID, state.PromptHash, result.Summary, result.FinishedMS, state.Model)
	}
	return claudeLocalDiagnosticsAfterRefusal(data, state.Binding, result.StopEvidence)
}

func (s Session) ReconcileClaudeModelIdle(ctx context.Context, key string, receipt record.Receipt, result record.Result) (record.Status, error) {
	if receipt.Binding == nil {
		return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_BINDING_REQUIRED")
	}
	actual, err := s.Host.PaneBinding(receipt.Session, false)
	if err != nil || actual.ResourceID() != receipt.Binding.ResourceID() || actual.PID != receipt.Binding.PID || actual.Directory != receipt.Binding.Directory {
		return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_BINDING_CHANGED")
	}
	path, err := s.Host.LifecycleFile(actual)
	if err != nil {
		return record.Status{}, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return record.Status{}, err
	}
	defer unlock()
	var state record.Lifecycle
	if journal.Read(path, &state) != nil {
		return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if state.CompletedKey == "" {
		dir, _ := s.Host.Directory(key)
		var initial record.Spec
		current := record.Spec{Executor: "claude", SessionID: actual.ID, PreparedFrom: key}
		if journal.Read(filepath.Join(dir, "spec.json"), &initial) != nil || !record.PreparedOriginMatches(current, state, initial, receipt, result) {
			return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
		}
		reconciled, problem := ReconcileDirectClaudeCompletion(ctx, actual, &state, path)
		if problem != nil {
			return record.Status{}, problem
		}
		if !reconciled && !ConfirmedDirectClaudeIdle(actual, state, path) {
			return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
		}
		receipt.State = result.State
		return record.Status{Receipt: receipt, Result: &result}, nil
	}
	if state.CompletedKey != key {
		return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if state.State == "idle" && state.LaunchKey == "" && reflect.DeepEqual(state.Binding, *receipt.Binding) {
		receipt.State = result.State
		return record.Status{Receipt: receipt, Result: &result}, nil
	}
	next, digest, ok := s.ProvenClaudeModelIdle(state)
	if !ok {
		return record.Status{}, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	if err = ctx.Err(); err != nil {
		return record.Status{}, err
	}
	dir, _ := s.Host.Directory(key)
	if err = journal.Write(filepath.Join(dir, "model-idle-reconciliation.json"), map[string]any{"key": key, "providerId": state.Binding.ProviderID, "model": state.Model, "sourceSha256": digest, "checkedMs": time.Now().UnixMilli()}); err != nil {
		return record.Status{}, err
	}
	next.UpdatedMS = time.Now().UnixMilli()
	if err = journal.Write(path, next); err != nil {
		return record.Status{}, err
	}
	receipt.State = result.State
	return record.Status{Receipt: receipt, Result: &result}, nil
}
