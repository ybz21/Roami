package claude

import (
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

const claudeGatewayCompatibilityWait = "CLAUDE_GATEWAY_COMPATIBILITY_WAIT"

func claudeGatewayNotice(screen string) string {
	text := strings.Join(strings.Fields(screen), " ")
	if strings.Contains(text, "this session isn't eligible") &&
		strings.Contains(text, "Auto mode works for now, and its classifier requests are billed as before.") &&
		strings.Contains(text, "https://code.claude.com/docs/en/auto-mode-classifier-billing") &&
		strings.HasSuffix(text, "Enter to continue · Esc to cancel") {
		return claudeGatewayCompatibilityWait
	}
	return ""
}

func (s Session) NativeInteractionFor(state record.Lifecycle, binding, recorded record.SessionBinding, now time.Time) *record.NativeInteraction {
	if state.Executor != "claude" || state.Structured || state.State != "busy" || state.Permission != "auto" ||
		state.ClassifierModel != "" || state.ProviderConflict != nil || state.TurnID == "" ||
		state.Binding.ProviderID == "" || state.Binding.ProviderID != recorded.ProviderID ||
		binding.ResourceID() != state.Binding.ResourceID() || binding.PID != state.Binding.PID ||
		binding.DirectoryProof != state.Binding.DirectoryProof ||
		now.UnixMilli()-state.UpdatedMS < 4000 {
		return nil
	}
	// The visible pane is evidence of a prompt and conveys no authority to answer it.
	screen, err := s.Host.CaptureExecutionPane(binding, false, true)
	if err != nil || len(screen) > 128<<10 {
		return nil
	}
	return &record.NativeInteraction{Code: claudeGatewayNotice(screen)}
}
