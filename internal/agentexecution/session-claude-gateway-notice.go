package agentexecution

import (
	"strings"
	"time"
)

const claudeGatewayCompatibilityWait = "CLAUDE_GATEWAY_COMPATIBILITY_WAIT"

type NativeInteraction struct {
	Code string `json:"code,omitempty"`
}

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

func (s Service) claudeNativeInteraction(state sessionLifecycle, binding, recorded SessionBinding, now time.Time) *NativeInteraction {
	if state.Executor != "claude" || state.Structured || state.State != "busy" || state.Permission != "auto" ||
		state.ClassifierModel != "" || state.ProviderConflict != nil || state.TurnID == "" ||
		state.Binding.ProviderID == "" || state.Binding.ProviderID != recorded.ProviderID ||
		binding.resourceID() != state.Binding.resourceID() || binding.PID != state.Binding.PID ||
		binding.DirectoryProof != state.Binding.DirectoryProof ||
		now.UnixMilli()-state.UpdatedMS < 4000 {
		return nil
	}
	// The visible pane is evidence of a prompt and conveys no authority to answer it.
	screen, err := s.Runtime.TmuxOutput("capture-pane", "-p", "-J", "-t", binding.Pane)
	if err != nil || len(screen) > 128<<10 {
		return nil
	}
	return &NativeInteraction{Code: claudeGatewayNotice(screen)}
}
