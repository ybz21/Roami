package claude

import (
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// Stop can be blocked by another hook. Only a later matching idle notification settles it.
func ObserveClaudeStop(state *record.Lifecycle, event *record.SessionEvent) (handled, completed bool) {
	if state.State == "unknown" && state.UnknownReason == "SESSION_STOP_UNCONFIRMED" {
		if event.Hook == "Notification" && event.NotificationType == "idle_prompt" && event.TurnID == state.TurnID {
			return true, false
		}
		state.UnknownReason, state.ClaudeStop = "SESSION_COMPLETION_MISMATCH", nil
	}
	switch event.Hook {
	case "Stop":
		state.ClaudeStop = nil
		if state.State != "busy" || event.TurnID != state.TurnID || event.BackgroundTasks == nil || event.SessionCrons == nil || len(event.BackgroundTasks) != 0 || len(event.SessionCrons) != 0 {
			return true, false
		}
		for tool := range state.Tools {
			if !strings.HasPrefix(tool, "subagent:") {
				return true, false
			}
		}
		state.ClaudeStop = &record.ClaudeStop{PromptID: event.TurnID, PromptHash: state.PromptHash, Summary: output.Truncate(event.StopAssistant, 32000)}
		return true, false
	case "SubagentStop":
		return true, false
	case "StopFailure":
		state.ClaudeStop, state.State = nil, "unknown"
		return true, false
	case "Notification":
		if event.NotificationType != "idle_prompt" {
			return true, false
		}
		if state.State == "idle" && event.TurnID == state.TurnID {
			return true, false
		}
		candidate := state.ClaudeStop
		if state.State != "busy" || candidate == nil || candidate.PromptID != event.TurnID || candidate.PromptID != state.TurnID || candidate.PromptHash != state.PromptHash {
			state.State = "unknown"
			return true, false
		}
		for tool := range state.Tools {
			if !strings.HasPrefix(tool, "subagent:") {
				state.State = "unknown"
				return true, false
			}
		}
		for tool := range state.Tools {
			delete(state.Tools, tool)
		}
		event.LastAssistant = candidate.Summary
		candidate.Idle = true
		return false, true
	default:
		state.ClaudeStop = nil
		return false, false
	}
}
