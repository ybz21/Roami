package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func claudeRejectedSubmit(binding execrecord.SessionBinding, turn, hash string, since int64) bool {
	path, info := ownedClaudeTranscriptPath(binding)
	if info == nil {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameClaudeInputFile(info, opened) {
		return false
	}
	lines := transcriptLines(io.NewSectionReader(file, 0, info.Size()))
	root := ""
	for lines.Scan() {
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 {
			continue
		}
		var record struct {
			claudeInterruptedRecord
			Attachment struct {
				Type     string `json:"type"`
				HookName string `json:"hookName"`
				Event    string `json:"hookEvent"`
				Stderr   string `json:"stderr"`
				ExitCode int    `json:"exitCode"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &record) != nil || record.Sidechain {
			return false
		}
		if record.Type == "user" && record.PromptID == turn && record.SessionID == binding.ProviderID && record.Cwd == binding.Directory && !record.Meta && !record.Compact && ClaudeInputHash(claudeReportText(record.Message.Content), hash) == hash {
			root = record.UUID
		}
		failure := record.Attachment
		if root == "" || record.Type != "attachment" || record.Parent != root || record.SessionID != binding.ProviderID || record.Cwd != binding.Directory || failure.Type != "hook_non_blocking_error" || failure.HookName != "UserPromptSubmit" || failure.Event != "UserPromptSubmit" || failure.ExitCode != 1 || !strings.HasSuffix(failure.Stderr, "INVALID_SESSION_EVENT") {
			continue
		}
		stamp, err := time.Parse(time.RFC3339Nano, record.Timestamp)
		return err == nil && stamp.UnixMilli() >= since && !stamp.After(time.Now().Add(time.Second)) && stableClaudeTranscript(path, file, info)
	}
	return false
}

// A rejected start hook needs the original complete input and terminal transcript, not a replay.
func (s Session) reconcileClaudeMissedSubmit(ctx context.Context, key, dir, path string, spec execrecord.Spec, receipt execrecord.Receipt, state *execrecord.Lifecycle) (execrecord.Status, error) {
	empty := execrecord.Status{}
	if spec.PreparedFrom == "" || spec.SessionID == "" || len(spec.Prompt) <= 100000 || receipt.Binding == nil || receipt.Workspace == nil || state.Executor != "claude" || state.Structured || state.State != "unknown" || state.UnknownReason != "SESSION_TOOL_EVENT_MISMATCH" || state.LaunchKey != key || state.ProviderConflict != nil || state.EndedIdle || !reflect.DeepEqual(state.Binding, *receipt.Binding) || receipt.Workspace.Directory != state.Binding.Directory {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if err := s.Host.PreparedContinuation(spec, *state); err != nil {
		return empty, err
	}
	info, err := os.Stat(filepath.Join(dir, "spec.json"))
	if err != nil {
		return empty, err
	}
	since := info.ModTime().UnixMilli()
	hash := execrecord.Hash(execrecord.SessionPrompt(dir, spec))
	turn := OwnedClaudePromptTurn(state.Binding, hash, since, false)
	if turn == "" || !claudeRejectedSubmit(state.Binding, turn, hash, since) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	return s.settleClaudeRecordedCompletion(ctx, key, dir, path, receipt, state, turn, hash, since)
}
