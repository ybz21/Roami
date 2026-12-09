package claude

import (
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeLaterActivityInvalidatesDeferredIdle(t *testing.T) {
	for _, hook := range []string{"PreToolUse", "StopFailure", "UserPromptSubmit"} {
		state := record.Lifecycle{State: "unknown", UnknownReason: "SESSION_STOP_UNCONFIRMED", TurnID: "prompt", ClaudeStop: &record.ClaudeStop{PromptID: "prompt", Idle: true}}
		event := record.SessionEvent{Hook: hook, TurnID: "prompt"}
		ObserveClaudeStop(&state, &event)
		if state.UnknownReason == "SESSION_STOP_UNCONFIRMED" || state.ClaudeStop != nil {
			t.Fatalf("%s kept stale idle proof", hook)
		}
	}
}
