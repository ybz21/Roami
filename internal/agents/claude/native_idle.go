package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// A human conversation may settle without a managed launch key.
func claudeNativeIdleEvidence(data []byte, state record.Lifecycle) bool {
	return readClaudeNativeIdle(bytes.NewReader(data), state)
}

func readClaudeNativeIdle(input io.Reader, state record.Lifecycle) bool {
	lines := transcriptLines(input)
	stop := state.ClaudeStop
	if state.Executor != "claude" || state.State != "idle" || state.LaunchKey != "" || state.CompletedKey != "" || state.UnknownReason != "" || state.ProviderConflict != nil || state.EndedIdle || len(state.Tools) != 0 || stop == nil || !stop.Idle || stop.PromptID == "" || stop.PromptID != state.TurnID || stop.PromptHash == "" || stop.PromptHash != state.PromptHash || stop.Summary == "" {
		return false
	}
	matched, final := false, false
	for lines.Scan() {
		line := lines.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var r struct {
			claudeInterruptedRecord
			Message struct {
				Content    json.RawMessage `json:"content"`
				Model      string          `json:"model"`
				StopReason string          `json:"stop_reason"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &r) != nil || r.Sidechain {
			return false
		}
		if !matched {
			if r.Type == "user" && !r.Meta && !r.Compact && r.PromptID == state.TurnID && ClaudeInputHash(claudeReportText(r.Message.Content), state.PromptHash) == state.PromptHash {
				if r.SessionID != state.Binding.ProviderID || r.Cwd != state.Binding.Directory {
					return false
				}
				matched = true
			}
			continue
		}
		if r.SessionID != "" && r.SessionID != state.Binding.ProviderID || r.Cwd != "" && r.Cwd != state.Binding.Directory {
			return false
		}
		switch r.Type {
		case "api-request", "api-request-blob", "api-request-shape", "api-request-route":
			if final {
				return false
			}
		case "assistant":
			if final || strings.TrimPrefix(r.Message.Model, "roami-claude/") != strings.TrimPrefix(state.ClaudeTranscriptModel(), "roami-claude/") {
				return false
			}
			if claudeReportText(r.Message.Content) == stop.Summary && r.Message.StopReason == "end_turn" {
				final = true
			}
		case "user":
			var blocks []claudeInterruptedBlock
			if final || json.Unmarshal(r.Message.Content, &blocks) != nil || len(blocks) == 0 {
				return false
			}
			for _, b := range blocks {
				if b.Type != "tool_result" {
					return false
				}
			}
		case "system":
			if r.Subtype != "stop_hook_summary" && r.Subtype != "turn_duration" {
				return false
			}
		case "attachment", "file-history-snapshot", "last-prompt", "ai-title", "mode", "permission-mode", "atis-latch", "cost-state":
		default:
			return false
		}
	}
	return lines.Err() == nil && matched && final
}

func ProvenClaudeNativeIdle(state record.Lifecycle) bool {
	path, info := ownedClaudeTranscriptPath(state.Binding)
	if info == nil {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !sameClaudeInputFile(info, opened) {
		return false
	}
	return readClaudeNativeIdle(io.NewSectionReader(f, 0, info.Size()), state) &&
		stableClaudeTranscript(path, f, info)
}
