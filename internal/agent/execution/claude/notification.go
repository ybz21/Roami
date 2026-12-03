package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"os"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

// Claude also submits background task notices through UserPromptSubmit.
func ClaudeTaskNotification(state execrecord.Lifecycle, event execrecord.SessionEvent) bool {
	if state.Executor != "claude" || state.State != "busy" || state.LaunchKey == "" || state.ProviderConflict != nil || state.TurnID == "" || state.PromptHash == "" || event.ProviderID != state.Binding.ProviderID || event.TurnID != state.TurnID || event.Prompt == "" || execrecord.Hash(event.Prompt) == state.PromptHash {
		return false
	}
	path, info := ownedClaudeTranscriptPath(state.Binding)
	if info == nil {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return false
	}
	lines := transcriptLines(io.NewSectionReader(file, 0, info.Size()))
	matched, notification := false, false
	for lines.Scan() {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		var record struct {
			claudeReportRecord
			Attachment struct {
				Type        string `json:"type"`
				Prompt      string `json:"prompt"`
				CommandMode string `json:"commandMode"`
				Origin      struct {
					Kind     string `json:"kind"`
					Producer string `json:"producer"`
					Subkind  string `json:"subkind"`
				} `json:"origin"`
			} `json:"attachment"`
		}
		if err := json.Unmarshal(lines.Bytes(), &record); err != nil {
			return false
		}
		if record.Sidechain {
			return false
		}
		if record.Type == "user" || record.Type == "assistant" {
			if record.SessionID != state.Binding.ProviderID {
				return false
			}
			text := claudeReportText(record.Message.Content)
			if record.Type == "user" && text != "" {
				if !matched && record.PromptID != state.TurnID {
					continue
				}
				if matched || record.Meta || record.Compact || execrecord.Hash(text) != state.PromptHash || record.Cwd != state.Binding.Directory {
					return false
				}
				matched = true
			}
		}
		attachment := record.Attachment
		if matched && record.Type == "attachment" && attachment.Type == "queued_command" {
			if record.SessionID != state.Binding.ProviderID || record.Cwd != state.Binding.Directory || attachment.CommandMode != "task-notification" || attachment.Origin.Kind != "task-notification" || attachment.Origin.Producer != "session-task" || attachment.Origin.Subkind != "" {
				return false
			}
			notification = notification || attachment.Prompt == event.Prompt
		}
	}
	return notification && lines.Err() == nil && stableClaudeTranscript(path, file, info)
}
