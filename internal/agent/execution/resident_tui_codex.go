package agentexecution

import (
	"context"
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent/execution/codex"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

type codexResidentTUIAdapter struct{}

var (
	_ ResidentTUIAdapter        = codexResidentTUIAdapter{}
	_ DirectIdleObserver        = codexResidentTUIAdapter{}
	_ InitialLaunchController   = codexResidentTUIAdapter{}
	_ ForeignCompletionExemptor = codexResidentTUIAdapter{}
)

func init() {
	mustRegisterResidentTUIAdapter(codexResidentTUIAdapter{})
}

func (codexResidentTUIAdapter) Kind() string              { return "codex" }
func (codexResidentTUIAdapter) SupportsResidentTUI() bool { return true }
func (codexResidentTUIAdapter) HomeProfile() (string, string) {
	return "CODEX_HOME", ".codex"
}

func (codexResidentTUIAdapter) HookConfig(executable string) (map[string]any, error) {
	return agentlifecycle.HookConfiguration(executable, "codex")
}

func (codexResidentTUIAdapter) PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (prepared spawn.AgentConfig, hasLifecycleHooks bool, err error) {
	prepared, err = ac.PrepareInteractive(rt)
	return prepared, prepared.HasLifecycleHooks(), err
}

func (codexResidentTUIAdapter) BuildLaunch(ac spawn.AgentConfig, promptFile string) string {
	return ac.InteractiveFromPromptFile(promptFile)
}

func (codexResidentTUIAdapter) BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string {
	return ac.ResumeInteractiveFromPromptFile(conversation, promptFile)
}

func (codexResidentTUIAdapter) NormalizeEvent(event SessionEvent) (SessionEvent, bool, bool) {
	if event.Type == "agent-turn-complete" {
		event.ProviderID, event.TurnID = event.ThreadID, event.NotificationTurn
		return event, true, false
	}
	return event, false, false
}

// Internal Codex child threads inherit notify; their completion says nothing about this root turn.
func (codexResidentTUIAdapter) ExemptsForeignCompletion(event SessionEvent) bool {
	return event.Type == "agent-turn-complete"
}

func (codexResidentTUIAdapter) PromptHash(prompt, _ string) string {
	return record.Hash(prompt)
}

func (codexResidentTUIAdapter) ValidConversationID(id string) bool {
	return record.ConversationID.MatchString(id)
}

func (codexResidentTUIAdapter) StrictInitialBinding() bool      { return true }
func (codexResidentTUIAdapter) AllowsRecoveryModelChange() bool { return false }

func (codexResidentTUIAdapter) VerifyRecoveryTranscript(_ Service, check RecoveryTranscriptCheck) bool {
	outcome, _ := codex.CodexOutcome(*check.Receipt.Binding, check.Lifecycle.TurnID, check.Lifecycle.PromptHash, check.Result.State == "cancelled")
	return outcome != nil
}

func (codexResidentTUIAdapter) StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error) {
	return codex.TranscriptTail(binding)
}

func (codexResidentTUIAdapter) ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, statePath string) (Status, bool, error) {
	return s.codex().ReconcileCompletion(key, status, state, statePath)
}

func (codexResidentTUIAdapter) ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error) {
	return s.codex().Reconcile(ctx, req.Key, req.Dir, req.StatePath, req.Spec, req.Receipt, req.Binding, req.State, req.Previous, req.HasResult)
}

func (codexResidentTUIAdapter) ObserveIdle(_ Service, _ SessionBinding, _ record.Lifecycle, _ string) bool {
	return false
}

func (codexResidentTUIAdapter) ReconcileDirectCompletion(_ context.Context, s Service, binding SessionBinding, state *record.Lifecycle, statePath string, _ bool) error {
	return s.codex().ReconcileDirectCompletion(binding, state, statePath)
}

func (codexResidentTUIAdapter) ReconcileInitial(s Service, key string, status Status) (Status, bool, error) {
	return s.codex().ReconcileInitial(key, status)
}

func (codexResidentTUIAdapter) CancelInitial(s Service, key string, status Status) (Status, bool, error) {
	return s.codex().CancelInitial(key, status)
}

func (codexResidentTUIAdapter) AuthenticateInitialEvent(s Service, state *record.Lifecycle, event SessionEvent) bool {
	if state.Executor != "codex" || !state.InitialLaunch || state.TurnID != "" || state.PromptHash != "" {
		return false
	}
	// SessionStart can belong to an internal thread; only assigned input authenticates a root.
	if event.Hook != "UserPromptSubmit" {
		return true
	}
	dir, _ := s.directory(state.LaunchKey)
	var spec Spec
	var receipt Receipt
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Executor != "codex" || !spec.Persistent || (spec.SessionID != "" && spec.ResumeFrom == "") || spec.Key != state.LaunchKey || journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil || receipt.Binding != nil || record.Hash(event.Prompt) != record.Hash(record.SessionPrompt(dir, spec)) || event.TurnID == "" {
		return true
	}
	if state.Resuming {
		if spec.ResumeFrom == "" || state.Binding.ProviderID != spec.ResumeProvider || state.State != "submitting" {
			return true
		}
	} else {
		state.Binding.ProviderID, state.State = "", "submitting"
	}
	return false
}
