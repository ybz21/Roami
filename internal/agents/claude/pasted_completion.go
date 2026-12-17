package claude

import (
	"bufio"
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
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

type claudeCompletionRecord struct {
	SourceToolUseID string          `json:"sourceToolUseID"`
	TurnCompanion   bool            `json:"turnCompanion"`
	OwnNote         bool            `json:"ownNote"`
	ToolUseResult   json.RawMessage `json:"toolUseResult"`
	DurationMS      *int64          `json:"durationMs"`
	claudeInterruptedRecord
	SnakeSessionID        string             `json:"session_id"`
	PreventedContinuation *bool              `json:"preventedContinuation"`
	HookErrors            *[]json.RawMessage `json:"hookErrors"`
	FailedHooks           *[]json.RawMessage `json:"failedHookErrorIndexes"`
	AddedContext          *[]json.RawMessage `json:"hookAdditionalContext"`
	APIError              bool               `json:"isApiErrorMessage"`
	APIStatus             int                `json:"apiErrorStatus"`
	APIType               string             `json:"apiErrorType"`
	APIFailure            string             `json:"error"`
	NoToolCall            bool               `json:"failedResponseHadNoToolCall"`
	ToolDenialBeforeRun   bool               `json:"toolDenialBeforeRun"`
	ToolDenialKind        string             `json:"toolDenialKind"`
	SourceToolAssistant   string             `json:"sourceToolAssistantUUID"`
	RowSource             string             `json:"rowSource"`
}

const ClaudeToolPermissionDenied = "CLAUDE_TOOL_PERMISSION_DENIED"

const claudeNoVisibleResponseNote = "[Your previous response had no visible output. Please continue and produce a user-visible response.]"

type claudeTerminalMode int

const (
	claudeStopHook claudeTerminalMode = iota
	claudeToolCompletion
)

func claudeCompletedEvidence(binding execrecord.SessionBinding, turn, promptHash string, since int64) (*execrecord.Result, string, map[string]int64) {
	return claudeCompletedEvidenceForModel(binding, turn, promptHash, since, "")
}

func claudeCompletedEvidenceForModel(binding execrecord.SessionBinding, turn, promptHash string, since int64, model string) (*execrecord.Result, string, map[string]int64) {
	return claudeTerminalEvidence(binding, turn, promptHash, since, model, claudeStopHook)
}

func claudeTerminalEvidence(binding execrecord.SessionBinding, turn, promptHash string, since int64, model string, mode claudeTerminalMode) (*execrecord.Result, string, map[string]int64) {
	path, info := ownedClaudeTranscriptPath(binding)
	if info == nil || turn == "" || promptHash == "" || since <= 0 {
		return nil, "", nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", nil
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, "", nil
	}
	digest := sha256.New()
	result, completed := readClaudeTerminalOutcome(binding, turn, promptHash, since, model, mode, io.TeeReader(file, digest))
	if result == nil || !stableClaudeTranscript(path, file, info) {
		return nil, "", nil
	}
	return result, hex.EncodeToString(digest.Sum(nil)), completed
}

func readClaudeTerminalOutcome(binding execrecord.SessionBinding, turn, promptHash string, since int64, model string, mode claudeTerminalMode, input io.Reader) (*execrecord.Result, map[string]int64) {
	// Bound each record so long-lived sessions can retain their original proof.
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	matched, terminal, compact, terminalAtisLatch := false, false, false, false
	companions := newClaudeCompanions(binding)
	reachable := map[string]bool{}
	pending := map[string]string{}
	completed := map[string]int64{}
	var permissionDenial string
	var denialAt int64
	finished := int64(0)
	finalText, failureCode, refusal, unseenResponse := "", "", "", ""
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var record claudeCompletionRecord
		if json.Unmarshal(line, &record) != nil || record.Sidechain {
			return nil, nil
		}
		normal := record.Type == "user" || record.Type == "assistant"
		var blocks []claudeInterruptedBlock
		content := bytes.TrimSpace(record.Message.Content)
		if normal && len(content) > 0 && content[0] == '[' {
			if json.Unmarshal(record.Message.Content, &blocks) != nil {
				return nil, nil
			}
		}
		// Earlier deferred work must not disappear behind the selected prompt or compaction.
		if record.Type == "assistant" {
			for _, block := range blocks {
				if !companions.call(block) {
					return nil, nil
				}
			}
		}
		text := claudeReportText(record.Message.Content)
		companions.observe(record, blocks)
		if !matched {
			if record.Type == "user" && record.Meta {
				companions.accept(record, record.PromptID)
			}
			if record.Type != "user" || record.Meta || record.Compact || record.PromptID != turn || ClaudeInputHash(text, promptHash) != promptHash {
				continue
			}
			stamp, err := time.Parse(time.RFC3339Nano, record.Timestamp)
			_, directoryOK := reportDirectory(binding.Directory, record.Cwd)
			if err != nil || stamp.UnixMilli() < since || record.SessionID != binding.ProviderID || record.UUID == "" || !filepath.IsAbs(record.Cwd) || !directoryOK {
				return nil, nil
			}
			matched, reachable[record.UUID] = true, true
			continue
		}
		if record.SessionID != "" && record.SessionID != binding.ProviderID {
			return nil, nil
		}
		if record.Cwd != "" {
			if _, ok := reportDirectory(binding.Directory, record.Cwd); !ok {
				return nil, nil
			}
		}
		if terminal {
			switch record.Type {
			case "atis-latch":
				terminalAtisLatch = true
				continue
			case "api-request-route":
				// Claude Code flushes a trailing session footer (last-prompt..atis-latch..api-request-route) after stop.
				if terminalAtisLatch {
					terminalAtisLatch = false
					continue
				}
				return nil, nil
			case "cost-state", "ai-title", "last-prompt", "mode", "permission-mode", "tools-used", "file-history-snapshot", "file-history-delta":
				terminalAtisLatch = false
				continue
			}
			if record.Type == "system" && record.Subtype == "turn_duration" {
				terminalAtisLatch = false
				continue
			}
			return nil, nil
		}
		if record.Type == "api-request-route" {
			if finalText != "" {
				return nil, nil
			}
			continue
		}
		linked := reachable[record.Parent] || reachable[record.LogicalParent]
		if record.UUID != "" && linked {
			if reachable[record.UUID] {
				return nil, nil
			}
			reachable[record.UUID] = true
		}
		if !normal {
			switch record.Type {
			case "system":
				if record.Subtype == "stop_hook_summary" {
					if !linked || finalText == "" || len(pending) != 0 || !companions.settled() || record.SnakeSessionID != binding.ProviderID || record.PreventedContinuation == nil || *record.PreventedContinuation || record.HookErrors == nil || len(*record.HookErrors) != 0 || record.FailedHooks == nil || len(*record.FailedHooks) != 0 || record.AddedContext == nil || len(*record.AddedContext) != 0 {
						return nil, nil
					}
					stamp, problem := time.Parse(time.RFC3339Nano, record.Timestamp)
					if problem != nil || stamp.UnixMilli() < since || stamp.After(time.Now().Add(time.Second)) {
						return nil, nil
					}
					terminal, finished = true, stamp.UnixMilli()
				}
				if record.Subtype == "compact_boundary" {
					if !linked || len(pending) != 0 || record.SessionID != binding.ProviderID || record.Cwd != binding.Directory {
						return nil, nil
					}
					compact = true
				}
			case "attachment", "last-prompt", "mode", "permission-mode", "atis-latch", "tools-used", "api-request-blob", "api-request", "api-request-shape", "api-request-route", "file-history-snapshot", "file-history-delta", "cost-state", "ai-title":
			default:
				return nil, nil
			}
			continue
		}
		if !linked || record.UUID == "" || record.SessionID != binding.ProviderID || record.PromptID != "" && record.PromptID != turn {
			return nil, nil
		}
		stamp, err := time.Parse(time.RFC3339Nano, record.Timestamp)
		if err != nil {
			return nil, nil
		}
		if record.Type == "assistant" {
			if mode == claudeToolCompletion && record.APIError {
				if finalText != "" || compact || len(pending) != 0 || len(completed) == 0 || !companions.settled() || stamp.UnixMilli() < since || stamp.After(time.Now().Add(time.Second)) {
					return nil, nil
				}
				refusal = claudeFinalGatewayRefusal(record, blocks, text)
				if refusal == "" {
					return nil, nil
				}
				failureCode = "CLAUDE_MODEL_REQUEST_FAILED_AFTER_TOOLS"
				terminal, finished = true, stamp.UnixMilli()
				continue
			}
			permissionDenial = ""
			if finalText != "" || model != "" && strings.TrimPrefix(record.Message.Model, "roami-claude/") != strings.TrimPrefix(model, "roami-claude/") {
				return nil, nil
			}
			thinkingOnly := len(blocks) > 0
			unseenResponse = ""
			for _, block := range blocks {
				switch block.Type {
				case "text":
					thinkingOnly = false
				case "thinking", "redacted_thinking":
				case "tool_use":
					thinkingOnly = false
					if block.ID == "" || pending[block.ID] != "" || completed[block.ID] != 0 {
						return nil, nil
					}
					pending[block.ID] = record.UUID
				default:
					return nil, nil
				}
			}
			if record.Message.StopReason == "end_turn" && len(pending) == 0 {
				finalText = text
				if thinkingOnly {
					unseenResponse = record.UUID
				}
			}
			continue
		}
		if record.PromptID != turn {
			return nil, nil
		}
		if record.Compact {
			if !compact || !record.VisibleOnly || len(pending) != 0 {
				return nil, nil
			}
			compact = false
			continue
		}

		if companions.accept(record, turn) {
			continue
		}
		if unseenResponse != "" && record.Parent == unseenResponse && record.Cwd != "" &&
			record.Meta && record.TurnCompanion && record.OwnNote && record.SourceToolUseID == "" &&
			len(blocks) == 0 && text == claudeNoVisibleResponseNote &&
			stamp.UnixMilli() >= since && !stamp.After(time.Now().Add(time.Second)) {
			unseenResponse = ""
			continue
		}
		if mode == claudeToolCompletion && text == "[Request interrupted by user for tool use]" {
			if permissionDenial == "" || record.Parent != permissionDenial || record.Meta ||
				record.RowSource != "harness" || record.Cwd != binding.Directory ||
				finalText != "" || compact || len(pending) != 0 || !companions.settled() ||
				stamp.UnixMilli() < denialAt || stamp.After(time.Now().Add(time.Second)) {
				return nil, nil
			}
			failureCode, refusal = ClaudeToolPermissionDenied, ClaudeToolPermissionDenied
			terminal, finished = true, stamp.UnixMilli()
			continue
		}
		if text != "" || len(blocks) == 0 {
			return nil, nil
		}
		permissionDenial = ""
		for _, block := range blocks {
			toolParent := pending[block.ToolUseID]
			if block.Type != "tool_result" || toolParent == "" || stamp.UnixMilli() > time.Now().Add(time.Second).UnixMilli() {
				return nil, nil
			}
			if mode == claudeToolCompletion && len(blocks) == 1 && block.IsError && !record.Meta &&
				record.ToolDenialBeforeRun && record.ToolDenialKind == "user-rejected" &&
				record.SourceToolAssistant == toolParent && record.Parent == toolParent &&
				record.Cwd == binding.Directory && string(record.ToolUseResult) == `"User rejected tool use"` &&
				stamp.UnixMilli() >= since {
				permissionDenial, denialAt = record.UUID, stamp.UnixMilli()
			}
			delete(pending, block.ToolUseID)
			completed[block.ToolUseID] = stamp.UnixMilli()
		}
	}
	if scanner.Err() != nil || !matched || !terminal {
		return nil, nil
	}
	for _, stamp := range completed {
		if stamp > finished {
			return nil, nil
		}
	}
	result := &execrecord.Result{State: "succeeded", Summary: finalText, ExitCode: 0, FinishedMS: finished}
	if failureCode != "" {
		// Partial execution must not trigger a no-work retry.
		result.State, result.ErrorCode, result.Summary, result.ExitCode = "failed", failureCode, refusal, -1
	}
	return result, completed
}

func ownedClaudePastedTurn(binding execrecord.SessionBinding, promptHash string, since int64) string {
	return OwnedClaudePromptTurn(binding, promptHash, since, true)
}

func OwnedClaudePromptTurn(binding execrecord.SessionBinding, promptHash string, since int64, pastedOnly bool) string {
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
	lines := transcriptLines(io.NewSectionReader(file, 0, info.Size()))
	turn := ""
	for lines.Scan() {
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 {
			continue
		}
		var r claudeInterruptedRecord
		if json.Unmarshal(line, &r) != nil || r.Sidechain {
			return ""
		}
		text := claudeReportText(r.Message.Content)
		if r.Type != "user" || r.Meta || r.Compact || (pastedOnly && execrecord.Hash(text) == promptHash) || ClaudeInputHash(text, promptHash) != promptHash {
			continue
		}
		stamp, problem := time.Parse(time.RFC3339Nano, r.Timestamp)
		_, directoryOK := reportDirectory(binding.Directory, r.Cwd)
		if problem != nil || stamp.UnixMilli() < since || r.SessionID != binding.ProviderID || !filepath.IsAbs(r.Cwd) || !directoryOK || r.PromptID == "" || turn != "" {
			return ""
		}
		turn = r.PromptID
	}
	if lines.Err() != nil || !stableClaudeTranscript(path, file, info) {
		return ""
	}
	return turn
}

func (s Session) reconcileClaudePastedCompletion(ctx context.Context, key, dir, path string, spec execrecord.Spec, receipt execrecord.Receipt, state *execrecord.Lifecycle) (execrecord.Status, error) {
	empty := execrecord.Status{}
	if spec.PreparedFrom == "" || spec.SessionID == "" || receipt.Binding == nil || receipt.Workspace == nil || state.Executor != "claude" || state.Structured || state.State != "unknown" || state.UnknownReason != "SESSION_PROMPT_MISMATCH" || state.LaunchKey != key || state.ProviderConflict != nil || !reflect.DeepEqual(state.Binding, *receipt.Binding) || state.EndedIdle || len(state.Tools) != 0 {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if err := s.Host.PreparedContinuation(spec, *state); err != nil {
		return empty, err
	}
	since, err := storedClaudeSubmissionTime(dir, spec, receipt)
	if err != nil {
		return empty, err
	}
	hash := execrecord.Hash(execrecord.SessionPrompt(dir, spec))
	turn := ownedClaudePastedTurn(state.Binding, hash, since)
	if turn == "" {
		if status, err := s.reconcileClaudeChangedContinuation(ctx, key, dir, path, receipt, state, since, hash); err == nil {
			return status, nil
		}
		return s.reconcileDisplacedClaudeWriter(ctx, key, dir, path, spec, receipt, state, since, hash)
	}
	return s.settleClaudeRecordedCompletion(ctx, key, dir, path, receipt, state, turn, hash, since)
}

// A prepared continuation combined with leftover user draft text in the pane settles as changed-input failure once stopped.
func (s Session) reconcileClaudeChangedContinuation(ctx context.Context, key, dir, path string, receipt execrecord.Receipt, state *execrecord.Lifecycle, since int64, expectedHash string) (execrecord.Status, error) {
	empty := execrecord.Status{}
	result, digest, changedTurn := claudeChangedContinuationEvidence(*state, expectedHash, since)
	if result == nil || changedTurn == "" || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	root, release, err := s.Host.LockWorkspaceWriter(ctx, state.Binding.Directory)
	if err != nil {
		return empty, err
	}
	defer release()
	var writer struct {
		Key string `json:"key"`
	}
	if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || writer.Key != key {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	checked, again, againTurn := claudeChangedContinuationEvidence(*state, expectedHash, since)
	if checked == nil || again != digest || againTurn != changedTurn || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	stopped := true
	result.State, result.Summary, result.ExitCode = "failed", "SESSION_SCOPE_CHANGED_STOPPED", -1
	result.InputStopped, result.OutcomeKnown, result.StopEvidence = &stopped, &stopped, digest
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return empty, err
	}
	state.State, state.UnknownReason, state.LaunchKey, state.CompletedKey, state.EndedIdle = "idle", "", "", key, false
	state.TurnID, state.PromptHash, state.Tools, state.ClaudeStop = changedTurn, "", map[string]bool{}, nil
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(path, *state); err != nil {
		return empty, err
	}
	receipt.State = result.State
	return execrecord.Status{Receipt: receipt, Result: result}, nil
}

func (s Session) reconcileClaudeUntrackedStart(ctx context.Context, key, dir, path string, spec execrecord.Spec, receipt execrecord.Receipt, state *execrecord.Lifecycle) (execrecord.Status, error) {
	empty := execrecord.Status{}
	if spec.PreparedFrom == "" || spec.SessionID == "" || receipt.Binding == nil || receipt.Workspace == nil || state.Executor != "claude" || state.Structured || state.State != "unknown" || state.UnknownReason != "SESSION_START_UNTRACKED" || state.LaunchKey != key || state.ProviderConflict != nil || !reflect.DeepEqual(state.Binding, *receipt.Binding) || state.EndedIdle || len(state.Tools) != 0 {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if err := s.Host.PreparedContinuation(spec, *state); err != nil {
		return empty, err
	}
	since, err := storedClaudeSubmissionTime(dir, spec, receipt)
	if err != nil {
		return empty, err
	}
	hash := execrecord.Hash(execrecord.SessionPrompt(dir, spec))
	turn := OwnedClaudePromptTurn(state.Binding, hash, since, false)
	if turn == "" {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	return s.settleClaudeRecordedCompletion(ctx, key, dir, path, receipt, state, turn, hash, since)
}

func (s Session) settleClaudeRecordedCompletion(ctx context.Context, key, dir, path string, receipt execrecord.Receipt, state *execrecord.Lifecycle, turn, hash string, since int64) (execrecord.Status, error) {
	return s.settleClaudeObservedOutcome(ctx, key, dir, path, receipt, state, turn, hash, func() (*execrecord.Result, string, map[string]int64) {
		return claudeCompletedEvidence(state.Binding, turn, hash, since)
	})
}

func (s Session) settleClaudeObservedOutcome(ctx context.Context, key, dir, path string, receipt execrecord.Receipt, state *execrecord.Lifecycle, turn, hash string, observe func() (*execrecord.Result, string, map[string]int64)) (execrecord.Status, error) {
	empty := execrecord.Status{}
	result, digest, completed := observe()
	for tool := range state.Tools {
		if completed[tool] == 0 {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
		}
	}
	if result == nil || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	root, release, err := s.Host.LockWorkspaceWriter(ctx, state.Binding.Directory)
	if err != nil {
		return empty, err
	}
	defer release()
	var writer struct {
		Key string `json:"key"`
	}
	if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || writer.Key != key {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	checked, again, confirmed := observe()
	for tool := range state.Tools {
		if confirmed[tool] == 0 {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
		}
	}
	if checked == nil || again != digest || !process.Stopped(state.Binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	if _, err := os.Stat(filepath.Join(dir, "cancel.json")); err == nil {
		result.State = "cancelled"
	}
	yes := true
	result.InputStopped, result.StopEvidence = &yes, digest
	if result.OutcomeKnown == nil {
		result.OutcomeKnown = &yes
	}
	if err = journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return empty, err
	}
	state.State, state.UnknownReason, state.LaunchKey, state.CompletedKey = "idle", "", "", key
	state.TurnID, state.PromptHash, state.ClaudeStop = turn, hash, nil
	state.Tools = map[string]bool{}
	state.UpdatedMS = time.Now().UnixMilli()
	if err = journal.Write(path, *state); err != nil {
		return empty, err
	}
	receipt.State = result.State
	return execrecord.Status{Receipt: receipt, Result: result}, nil
}
