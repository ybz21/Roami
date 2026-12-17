package agentexecution

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/agents/pi"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/runtime"
)

type piResidentTUIAdapter struct{}

var (
	_ ResidentTUIAdapter           = piResidentTUIAdapter{}
	_ NativeModelResolver          = piResidentTUIAdapter{}
	_ EventConversationIDValidator = piResidentTUIAdapter{}
)

func init() {
	mustRegisterResidentTUIAdapter(piResidentTUIAdapter{})
}

func (s Service) pi() pi.Session {
	return pi.Session{Host: providerHost{s}}
}

func (piResidentTUIAdapter) Kind() string              { return "pi" }
func (piResidentTUIAdapter) SupportsResidentTUI() bool { return true }
func (piResidentTUIAdapter) HomeProfile() (string, string) {
	return "PI_CODING_AGENT_DIR", filepath.Join(".pi", "agent")
}

func (piResidentTUIAdapter) HookConfig(executable string) (map[string]any, error) {
	return agentlifecycle.PiHookConfiguration(executable)
}

func (piResidentTUIAdapter) PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (prepared spawn.AgentConfig, hasLifecycleHooks bool, err error) {
	prepared, err = ac.PrepareInteractive(rt)
	return prepared, prepared.HasLifecycleHooks(), err
}

func (piResidentTUIAdapter) BuildLaunch(ac spawn.AgentConfig, promptFile string) string {
	suffix := ` "$(cat ` + quote(promptFile) + `)"`
	cmd := ac.InteractiveFromPromptFile(promptFile)
	if base, ok := strings.CutSuffix(cmd, suffix); ok {
		return base + " --" + suffix
	}
	return cmd
}

func (piResidentTUIAdapter) BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string {
	return ac.ResumeInteractive(conversation) + ` -- "$(cat ` + quote(promptFile) + `)"`
}

func normalizePiToolID(event SessionEvent) string {
	if event.ToolID == "" {
		return ""
	}
	if event.Source != "" {
		return "nested:" + event.Source + ":" + event.ToolID
	}
	return event.ToolID
}

func (piResidentTUIAdapter) NormalizeEvent(event SessionEvent) (SessionEvent, bool, bool) {
	kind := event.Hook
	if kind == "" {
		kind = event.Type
	}
	switch kind {
	case "session_start", "SessionStart":
		event.Hook = "SessionStart"
		return event, false, false
	case "before_agent_start", "UserPromptSubmit":
		event.Hook = "UserPromptSubmit"
		return event, false, false
	case "tool_call", "tool_execution_start", "PreToolUse":
		event.Hook = "PreToolUse"
		event.ToolID = normalizePiToolID(event)
		return event, false, false
	case "tool_execution_end", "tool_result", "PostToolUse":
		event.Hook = "PostToolUse"
		event.ToolID = normalizePiToolID(event)
		return event, false, false
	case "turn_start", "turn_end", "agent_start", "agent_end":
		// Low-level Pi loop boundaries can auto-retry or compact; wait for agent_settled.
		return event, false, true
	case "agent_settled":
		// Require explicit non-aborted stop proof from Pi >= 1.1.0; missing/non-boolean aborted fails closed.
		if event.Source == "stop" && event.NotificationType == "succeeded" {
			event.Hook = ""
			return event, true, false
		}
		event.Hook = "Interrupt"
		return event, false, false
	case "Interrupt":
		event.Hook = "Interrupt"
		return event, false, false
	case "session_shutdown", "SessionEnd":
		event.Hook = "SessionEnd"
		return event, false, false
	default:
		return event, false, true
	}
}

func (piResidentTUIAdapter) PromptHash(prompt, _ string) string {
	return record.Hash(prompt)
}

func (piResidentTUIAdapter) ValidConversationID(id string) bool {
	return pi.ValidConversationID(id)
}

func (piResidentTUIAdapter) ValidEventConversationID(id string) bool {
	return pi.ValidConversationID(id)
}

func (piResidentTUIAdapter) StrictInitialBinding() bool      { return false }
func (piResidentTUIAdapter) AllowsRecoveryModelChange() bool { return false }

func (piResidentTUIAdapter) VerifyRecoveryTranscript(_ Service, check RecoveryTranscriptCheck) bool {
	return pi.VerifyRecoveryTranscript(check.Receipt.Binding, check.Lifecycle.TurnID, check.Lifecycle.PromptHash, check.Result.State)
}

func (piResidentTUIAdapter) StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error) {
	return pi.TranscriptTail(binding)
}

func (piResidentTUIAdapter) ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, statePath string) (Status, bool, error) {
	return s.pi().ReconcileCompletion(key, status, state, statePath)
}

func (piResidentTUIAdapter) NativeModelID(ctx context.Context, s Service, model string) string {
	return s.resolveProviderGatewayModel(ctx, "pi", model)
}

func (piResidentTUIAdapter) ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error) {
	return s.pi().Reconcile(ctx, req.Key, req.Dir, req.StatePath, req.Spec, req.Receipt, req.Binding, req.State, req.Previous, req.HasResult)
}
