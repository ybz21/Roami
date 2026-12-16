package agentexecution

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	"github.com/ybz21/Roami/internal/agents/claude"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

type claudeResidentTUIAdapter struct{}

var (
	_ ResidentTUIAdapter       = claudeResidentTUIAdapter{}
	_ NativeModelResolver      = claudeResidentTUIAdapter{}
	_ ModelIdleReconciler      = claudeResidentTUIAdapter{}
	_ DirectIdleObserver       = claudeResidentTUIAdapter{}
	_ LaunchConfigurer         = claudeResidentTUIAdapter{}
	_ EventLifecycleAdapter    = claudeResidentTUIAdapter{}
	_ ContinuationInputGuard   = claudeResidentTUIAdapter{}
	_ StatusObservationAdapter = claudeResidentTUIAdapter{}
	_ PreparedRefusalAdapter   = claudeResidentTUIAdapter{}
	_ ExtendedReconciler       = claudeResidentTUIAdapter{}
)

func init() {
	mustRegisterResidentTUIAdapter(claudeResidentTUIAdapter{})
}

func (claudeResidentTUIAdapter) Kind() string              { return "claude" }
func (claudeResidentTUIAdapter) SupportsResidentTUI() bool { return true }
func (claudeResidentTUIAdapter) HomeProfile() (string, string) {
	return "CLAUDE_CONFIG_DIR", ".claude"
}

func (claudeResidentTUIAdapter) HookConfig(executable string) (map[string]any, error) {
	return agentlifecycle.HookConfiguration(executable, "claude")
}

func (claudeResidentTUIAdapter) PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (prepared spawn.AgentConfig, hasLifecycleHooks bool, err error) {
	prepared, err = ac.PrepareInteractive(rt)
	return prepared, prepared.HasLifecycleHooks(), err
}

func (claudeResidentTUIAdapter) BuildLaunch(ac spawn.AgentConfig, promptFile string) string {
	return ac.InteractiveFromPromptFile(promptFile)
}

func (claudeResidentTUIAdapter) BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string {
	return ac.ResumeInteractiveFromPromptFile(conversation, promptFile)
}

func (claudeResidentTUIAdapter) NormalizeEvent(event SessionEvent) (SessionEvent, bool, bool) {
	if event.AgentID != "" && event.Hook != "SubagentStart" && event.Hook != "SubagentStop" {
		return event, false, true
	}
	event.TurnID = event.PromptID
	if event.Hook == "PostToolUseFailure" {
		event.Hook = "PostToolUse"
	}
	return event, false, false
}

func (claudeResidentTUIAdapter) PromptHash(prompt, expectedHash string) string {
	return claude.ClaudeInputHash(prompt, expectedHash)
}

func (claudeResidentTUIAdapter) ValidConversationID(id string) bool {
	return record.ConversationID.MatchString(id)
}

func (claudeResidentTUIAdapter) StrictInitialBinding() bool      { return false }
func (claudeResidentTUIAdapter) AllowsRecoveryModelChange() bool { return true }

func (claudeResidentTUIAdapter) VerifyRecoveryTranscript(s Service, check RecoveryTranscriptCheck) bool {
	return s.claude().RecoveryTranscriptValid(check.Dir, check.Spec, check.Prior, check.Receipt, check.Lifecycle, check.Result, check.LocalModelOnly)
}

func (claudeResidentTUIAdapter) StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error) {
	return claude.TranscriptTail(binding)
}

func (claudeResidentTUIAdapter) ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, statePath string) (Status, bool, error) {
	if recovered, ok, problem := s.claude().ReconcileClaudeRejection(key, status, state, statePath); ok || problem != nil {
		return recovered, ok, problem
	}
	return s.claude().ReconcileClaudeCompletion(key, status, state, statePath, false)
}

func (claudeResidentTUIAdapter) ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error) {
	return s.claude().Reconcile(ctx, req.Key, req.Dir, req.StatePath, req.Spec, req.Receipt, req.Binding, req.State, req.Previous, req.HasResult)
}

func (claudeResidentTUIAdapter) NativeModelID(ctx context.Context, s Service, model string) string {
	if model == "" {
		return model
	}
	view, err := agentproviders.NewStore(s.Runtime.DataDir).View(ctx, "claude")
	if err != nil {
		return model
	}
	return agentproviders.NativeModelID("claude", model, view)
}

func (claudeResidentTUIAdapter) NormalizeModelIdle(s Service, state record.Lifecycle) (record.Lifecycle, bool) {
	normalized, _, ok := s.claude().ProvenClaudeModelIdle(state)
	return normalized, ok
}

func (claudeResidentTUIAdapter) ReconcileModelIdleResult(ctx context.Context, s Service, key string, receipt Receipt, previous Result) (Status, bool, error) {
	if !claude.ClaudeModelIdleResult(previous) {
		return Status{}, false, nil
	}
	status, err := s.claude().ReconcileClaudeModelIdle(ctx, key, receipt, previous)
	return status, true, err
}

func (claudeResidentTUIAdapter) ObserveIdle(_ Service, binding SessionBinding, state record.Lifecycle, statePath string) bool {
	return claude.ProvenClaudeNativeIdle(state) || claude.ConfirmedDirectClaudeIdle(binding, state, statePath)
}

func (claudeResidentTUIAdapter) ReconcileDirectCompletion(ctx context.Context, _ Service, binding SessionBinding, state *record.Lifecycle, statePath string, preparedContinuation bool) error {
	if !preparedContinuation {
		return nil
	}
	_, err := claude.ReconcileDirectClaudeCompletion(ctx, binding, state, statePath)
	return err
}

func (claudeResidentTUIAdapter) ValidateLaunch(spec Spec) error {
	return claude.ValidateClassifierLaunch(spec)
}

func (claudeResidentTUIAdapter) ValidateRecoveryRoutes(ctx context.Context, s Service, routes Spec, binding SessionBinding) error {
	if routes.ClassifierModel != "" {
		_, err := s.claude().LaunchRoutes(ctx, routes, binding)
		return err
	}
	if routes.Model != "" {
		_, err := s.claude().RecoveryGateway(ctx, routes.Model, routes.AllowMetered)
		return err
	}
	return nil
}

func (claudeResidentTUIAdapter) ConfigureLaunchRoutes(ctx context.Context, s Service, spec, routeSpec Spec, binding SessionBinding, ac *spawn.AgentConfig) (string, error) {
	var recoveryModel string
	if routeSpec.ClassifierModel == "" && (spec.ResumeFrom != "" && routeSpec.Model != "" || spec.AllowMetered) {
		routes, err := s.claude().RecoveryModel(ctx, spec.Model, binding, routeSpec.AllowMetered)
		if err != nil {
			return "", err
		}
		recoveryModel, ac.ClaudeCompactWindows = routes.Primary, routes.CompactWindows
		ac.ClaudeGatewayURL = routes.GatewayURL
		ac.Model = spec.Model
	}
	if spec.ClassifierModel != "" {
		profile := binding
		if spec.ResumeFrom == "" {
			profile.ProviderHome = providerHome("claude")
		}
		routes, err := s.claude().LaunchRoutes(ctx, routeSpec, profile)
		if err != nil {
			return "", err
		}
		recoveryModel, ac.ClaudeClassifierModel = routes.Primary, routes.Classifier
		ac.ClaudeCompactWindows = routes.CompactWindows
		ac.ClaudeGatewayURL = routes.GatewayURL
		ac.Model = spec.Model
	}
	return recoveryModel, nil
}

func (claudeResidentTUIAdapter) SkipRecoveryPromptHash(result Result) bool {
	return result.ErrorCode == claude.ClaudeUnsubmittedModelCode
}

func (claudeResidentTUIAdapter) HandleTaskNotification(state *record.Lifecycle, event SessionEvent) (bool, bool) {
	if !claude.ClaudeTaskNotification(*state, event) {
		return false, false
	}
	if state.ClaudeStop != nil {
		state.ClaudeStop = nil
		return true, true
	}
	return true, false
}

func (claudeResidentTUIAdapter) ObserveStopEvent(state *record.Lifecycle, event *SessionEvent) (bool, bool, bool) {
	handled, completed := claude.ObserveClaudeStop(state, event)
	return handled, completed, completed
}

func (claudeResidentTUIAdapter) AcceptCompactionStart(state record.Lifecycle, event SessionEvent) bool {
	return event.Source == "compact" && !state.InitialLaunch &&
		(state.State == "busy" || state.State == "idle") &&
		state.TurnID != "" && state.PromptHash != "" &&
		(event.TurnID == "" || event.TurnID == state.TurnID)
}

func (claudeResidentTUIAdapter) RequiresContinuationInputReady(spec Spec) bool {
	return spec.PreparedFrom != ""
}

func (claudeResidentTUIAdapter) CheckContinuationInput(s Service, _, binding SessionBinding) error {
	screen, err := s.captureExecutionPane(binding, true, false)
	if err != nil {
		return errors.New("SESSION_NOT_IDLE")
	}
	if claude.ClaudeContinuationInputReady(screen) {
		return nil
	}
	// Legacy roami-term daemons created before styled capture strip ANSI SGR
	// codes, hiding dim attributes on Claude ghost suggestions. When a detached
	// native pane returns unstyled text at a bordered prompt, allow continuation.
	if binding.NativeProcess != "" && !strings.Contains(screen, "\x1b[") && claude.ClaudeLegacyUnstyledPromptReady(screen) {
		if attached, attachErr := s.executionAttached(binding); attachErr == nil && !attached {
			return nil
		}
	}
	return errors.New("SESSION_NOT_IDLE")
}

func (claudeResidentTUIAdapter) ReportProgress(key string, state record.Lifecycle, binding SessionBinding, status Status, dir string) (*ReportedProgress, *ReportedToolError, *NativeToolActivity) {
	if state.LaunchKey != key || state.Binding.ProviderID != status.Binding.ProviderID || state.Binding.ResourceID() != binding.ResourceID() {
		return nil, nil, nil
	}
	return claude.ClaudeReport(state.Binding, state.TurnID, state.PromptHash, dir)
}

func (claudeResidentTUIAdapter) UnconfirmedSubmissionCode(state record.Lifecycle, binding SessionBinding, status Status) string {
	if state.State == "submitting" && !state.Structured && !state.InitialLaunch &&
		state.Binding.ProviderID != "" &&
		state.Binding.ProviderID == status.Binding.ProviderID && state.Binding.PID == binding.PID &&
		state.Binding.ResourceID() == binding.ResourceID() && state.Binding.Directory == binding.Directory {
		return "SESSION_SUBMISSION_UNCONFIRMED"
	}
	return ""
}

func (claudeResidentTUIAdapter) ObserveInteraction(s Service, state record.Lifecycle, binding, recorded SessionBinding, now time.Time) *NativeInteraction {
	return s.claude().NativeInteractionFor(state, binding, recorded, now)
}

func (claudeResidentTUIAdapter) ClassifyPreparedRefusal(key, settledKey string, later PreparedTurnProof, selected *PreparedSession) {
	if settledKey == key || settledKey == "" || !later.Spec.Persistent || later.Spec.PreparedFrom != key {
		return
	}
	r := later.Result
	if r.State != "failed" || r.FinishedMS <= 0 || !routeRefusalDigest.MatchString(r.StopEvidence) {
		return
	}
	proof := &PreparedRefusal{LaunchKey: settledKey, Code: r.ErrorCode, FinishedMS: r.FinishedMS, StopEvidence: r.StopEvidence}
	switch r.ErrorCode {
	case "MODEL_ROUTE_NO_AVAILABLE_MEMBER", "CLAUDE_COMPACTION_FAILED":
		if projectMainLaunchKey.MatchString(settledKey) {
			selected.RouteRefusal = proof
		}
	case "CLAUDE_COMPACTION_INPUT_REJECTED":
		selected.ContextRejection = proof
	}
}

func (claudeResidentTUIAdapter) CancelRejected(s Service, key string, status Status) (Status, bool, error) {
	return s.claude().CancelRejected(key, status)
}

func (claudeResidentTUIAdapter) ReconcileMissingExecution(ctx context.Context, s Service, key, dir string, spec Spec, receipt Receipt, previous Result, hasResult bool) (Status, bool, error) {
	if !s.sessionExecutionMissing(*receipt.Binding) {
		return Status{}, false, nil
	}
	status, err := s.claude().ReconcileMissingClaudeExecution(ctx, key, dir, spec, receipt, previous, hasResult)
	return status, true, err
}
