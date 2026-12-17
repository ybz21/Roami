package agentexecution

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/agents/opencode"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/runtime"
)

type opencodeResidentTUIAdapter struct{}

var (
	_ ResidentTUIAdapter           = opencodeResidentTUIAdapter{}
	_ NativeModelResolver          = opencodeResidentTUIAdapter{}
	_ EventConversationIDValidator = opencodeResidentTUIAdapter{}
	_ ValidatedCommandBuilder      = opencodeResidentTUIAdapter{}
)

func init() {
	mustRegisterResidentTUIAdapter(opencodeResidentTUIAdapter{})
}

func (s Service) opencode() opencode.Session {
	return opencode.Session{Host: providerHost{s}, HomeDir: s.Runtime.HomeDir, DataDir: s.Runtime.DataDir}
}

func (opencodeResidentTUIAdapter) Kind() string              { return "opencode" }
func (opencodeResidentTUIAdapter) SupportsResidentTUI() bool { return true }
func (opencodeResidentTUIAdapter) HomeProfile() (string, string) {
	return "XDG_DATA_HOME", filepath.Join(".local", "share")
}

func (opencodeResidentTUIAdapter) HookConfig(executable string) (map[string]any, error) {
	return agentlifecycle.OpenCodeHookConfiguration(executable)
}

func (opencodeResidentTUIAdapter) PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (prepared spawn.AgentConfig, hasLifecycleHooks bool, err error) {
	prepared, err = ac.PrepareInteractive(rt)
	if err != nil {
		return prepared, false, err
	}
	if !prepared.HasLifecycleHooks() {
		return prepared, false, nil
	}
	if err = prepared.ValidateInteractiveLaunch(); err != nil {
		return prepared, false, err
	}
	return prepared, true, nil
}

// ValidateLaunchConfig fails closed before exec if scoped lifecycle config is missing or cannot encode.
func (opencodeResidentTUIAdapter) ValidateLaunchConfig(ac spawn.AgentConfig, conversation string) error {
	if !ac.HasLifecycleHooks() {
		return fmt.Errorf("OPENCODE_LIFECYCLE_CONFIG_MISSING")
	}
	if err := ac.ValidateInteractiveLaunch(); err != nil {
		return err
	}
	if conversation != "" && !agent.ValidOpenCodeConversationID(conversation) {
		return fmt.Errorf("INVALID_OPENCODE_CONVERSATION_ID")
	}
	return nil
}

func (a opencodeResidentTUIAdapter) BuildLaunch(ac spawn.AgentConfig, promptFile string) string {
	if a.ValidateLaunchConfig(ac, "") != nil {
		return ""
	}
	return ac.InteractiveFromPromptFile(promptFile)
}

func (a opencodeResidentTUIAdapter) BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string {
	if conversation == "" || a.ValidateLaunchConfig(ac, conversation) != nil {
		return ""
	}
	return ac.ResumeInteractiveFromPromptFile(conversation, promptFile)
}

func (opencodeResidentTUIAdapter) NormalizeEvent(event SessionEvent) (SessionEvent, bool, bool) {
	if event.Hook == "PostToolUseFailure" {
		event.Hook = "PostToolUse"
	}
	switch {
	case event.Type == "opencode.execution.succeeded" || event.Hook == "Stop":
		if event.LastAssistant == "" && event.StopAssistant != "" {
			event.LastAssistant = event.StopAssistant
		}
		return event, true, false
	case event.Type == "opencode.execution.failed" || event.Type == "opencode.execution.interrupted":
		event.Hook = "Interrupt"
		return event, false, false
	default:
		return event, false, false
	}
}

func (opencodeResidentTUIAdapter) PromptHash(prompt, _ string) string {
	return record.Hash(prompt)
}

func (opencodeResidentTUIAdapter) ValidConversationID(id string) bool {
	return agent.ValidOpenCodeConversationID(id)
}

func (opencodeResidentTUIAdapter) ValidEventConversationID(id string) bool {
	return agent.ValidOpenCodeConversationID(id)
}

func (opencodeResidentTUIAdapter) StrictInitialBinding() bool      { return true }
func (opencodeResidentTUIAdapter) AllowsRecoveryModelChange() bool { return false }

func (opencodeResidentTUIAdapter) VerifyRecoveryTranscript(_ Service, check RecoveryTranscriptCheck) bool {
	if check.Receipt.Binding == nil {
		return false
	}
	outcome, _ := opencode.ObservedOutcome(*check.Receipt.Binding, check.Lifecycle.TurnID, check.Lifecycle.PromptHash, check.Result.State == "cancelled")
	if outcome == nil {
		return false
	}
	switch check.Result.State {
	case "succeeded", "failed", "cancelled":
		return outcome.State == check.Result.State
	default:
		return false
	}
}

func (opencodeResidentTUIAdapter) StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error) {
	return opencode.TranscriptTail(binding)
}

func (opencodeResidentTUIAdapter) ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, statePath string) (Status, bool, error) {
	return s.opencode().ReconcileCompletion(key, status, state, statePath)
}

func (opencodeResidentTUIAdapter) NativeModelID(ctx context.Context, s Service, model string) string {
	return s.resolveProviderGatewayModel(ctx, "opencode", model)
}

func (opencodeResidentTUIAdapter) ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error) {
	return s.opencode().Reconcile(ctx, req.Key, req.Dir, req.StatePath, req.Spec, req.Receipt, req.Binding, req.State, req.Previous, req.HasResult)
}
