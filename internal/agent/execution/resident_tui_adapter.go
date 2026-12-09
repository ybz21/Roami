package agentexecution

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

// RecoveryTranscriptCheck carries verified recovery metadata for provider transcript checks.
type RecoveryTranscriptCheck struct {
	Dir            string
	Spec           Spec
	Prior          Spec
	Receipt        Receipt
	Lifecycle      record.Lifecycle
	Result         Result
	LocalModelOnly bool
}

// SessionReconciliationRequest carries the locked lifecycle context for explicit reconciliation.
type SessionReconciliationRequest struct {
	Key       string
	Dir       string
	StatePath string
	Spec      Spec
	Receipt   Receipt
	Binding   SessionBinding
	State     *record.Lifecycle
	Previous  Result
	HasResult bool
}

// ResidentTUIAdapter defines the uniform execution contract for interactive TUI executors.
type ResidentTUIAdapter interface {
	Kind() string
	SupportsResidentTUI() bool
	HomeProfile() (envKey, defaultDir string)
	HookConfig(executable string) (map[string]any, error)
	PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (spawn.AgentConfig, bool, error)
	BuildLaunch(ac spawn.AgentConfig, promptFile string) string
	BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string
	NormalizeEvent(event SessionEvent) (normalized SessionEvent, completed, ignore bool)
	PromptHash(prompt, expectedHash string) string
	StrictInitialBinding() bool
	AllowsRecoveryModelChange() bool
	VerifyRecoveryTranscript(s Service, check RecoveryTranscriptCheck) bool
	StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error)
	ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, statePath string) (Status, bool, error)
	ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error)
}

// ModelControllableAdapter is an optional capability for executors supporting dynamic model control.
type ModelControllableAdapter interface {
	SelectModel(ctx context.Context, s Service, spec ModelSelectionSpec) (ClaudeModelSelection, error)
	ObserveModel(ctx context.Context, s Service, spec ModelSelectionSpec) (ClaudeModelSelection, error)
	NormalizeModelIdle(s Service, state record.Lifecycle) (record.Lifecycle, bool)
	ReconcileModelIdleResult(ctx context.Context, s Service, key string, receipt Receipt, previous Result) (Status, bool, error)
	NativeModelID(ctx context.Context, s Service, model string) string
}

// DirectIdleObserver is an optional capability for confirming idle state or direct turn completion.
type DirectIdleObserver interface {
	ObserveIdle(s Service, binding SessionBinding, state record.Lifecycle, statePath string) bool
	ReconcileDirectCompletion(ctx context.Context, s Service, binding SessionBinding, state *record.Lifecycle, statePath string, preparedContinuation bool) error
}

// LaunchConfigurer is an optional capability for provider-specific launch and recovery route policy.
type LaunchConfigurer interface {
	ValidateLaunch(spec Spec) error
	ValidateRecoveryRoutes(ctx context.Context, s Service, routes Spec, binding SessionBinding) error
	ConfigureLaunchRoutes(ctx context.Context, s Service, spec, routeSpec Spec, binding SessionBinding, ac *spawn.AgentConfig) (resolvedModel string, err error)
	SkipRecoveryPromptHash(result Result) bool
}

// InitialLaunchController is an optional capability for executors that cannot pin conversation IDs at launch.
type InitialLaunchController interface {
	ReconcileInitial(s Service, key string, status Status) (Status, bool, error)
	CancelInitial(s Service, key string, status Status) (Status, bool, error)
	AuthenticateInitialEvent(s Service, state *record.Lifecycle, event SessionEvent) (ignore bool)
}

// EventLifecycleAdapter is an optional capability for provider-specific hook transition semantics.
type EventLifecycleAdapter interface {
	HandleTaskNotification(state *record.Lifecycle, event SessionEvent) (handled, dirty bool)
	ObserveStopEvent(state *record.Lifecycle, event *SessionEvent) (handled, completed, inputVerified bool)
	AcceptCompactionStart(state record.Lifecycle, event SessionEvent) bool
}

// ContinuationInputGuard is an optional capability for verifying pane input readiness before continuation.
type ContinuationInputGuard interface {
	RequiresContinuationInputReady(spec Spec) bool
	ContinuationInputReady(screen string) bool
}

// StatusObservationAdapter is an optional capability for live progress and interaction reporting.
type StatusObservationAdapter interface {
	ReportProgress(key string, state record.Lifecycle, binding SessionBinding, status Status, dir string) (*ReportedProgress, *ReportedToolError, *NativeToolActivity)
	UnconfirmedSubmissionCode(state record.Lifecycle, binding SessionBinding, status Status) string
	ObserveInteraction(s Service, state record.Lifecycle, binding, recorded SessionBinding, now time.Time) *NativeInteraction
}

// PreparedRefusalAdapter is an optional capability for attaching structured refusal evidence to prepared sessions.
type PreparedRefusalAdapter interface {
	ClassifyPreparedRefusal(key, settledKey string, later preparedTurnProof, selected *PreparedSession)
}

// ExtendedReconciler is an optional capability for rejection cancellation and missing-execution reconciliation.
type ExtendedReconciler interface {
	CancelRejected(s Service, key string, status Status) (Status, bool, error)
	ReconcileMissingExecution(ctx context.Context, s Service, key, dir string, spec Spec, receipt Receipt, previous Result, hasResult bool) (Status, bool, error)
}

var (
	residentTUIAdaptersMu sync.RWMutex
	residentTUIAdapters   = map[string]ResidentTUIAdapter{}
)

// RegisterResidentTUIAdapter registers a resident TUI adapter under its exact Kind().
func RegisterResidentTUIAdapter(adapter ResidentTUIAdapter) {
	if adapter == nil || adapter.Kind() == "" {
		return
	}
	residentTUIAdaptersMu.Lock()
	defer residentTUIAdaptersMu.Unlock()
	residentTUIAdapters[adapter.Kind()] = adapter
}

func residentTUIAdapter(executor string) (ResidentTUIAdapter, bool) {
	if executor == "" {
		return nil, false
	}
	residentTUIAdaptersMu.RLock()
	adapter, ok := residentTUIAdapters[executor]
	residentTUIAdaptersMu.RUnlock()
	if !ok || adapter == nil || adapter.Kind() != executor || !adapter.SupportsResidentTUI() {
		return nil, false
	}
	return adapter, true
}

func supportsResidentTUI(executor string) bool {
	_, ok := residentTUIAdapter(executor)
	return ok
}

// ResidentTUIAdapterKinds returns sorted executor kinds that support resident TUI execution.
func ResidentTUIAdapterKinds() []string {
	residentTUIAdaptersMu.RLock()
	defer residentTUIAdaptersMu.RUnlock()
	kinds := make([]string, 0, len(residentTUIAdapters))
	for kind, adapter := range residentTUIAdapters {
		if adapter != nil && adapter.Kind() == kind && adapter.SupportsResidentTUI() {
			kinds = append(kinds, kind)
		}
	}
	sort.Strings(kinds)
	return kinds
}

func (s Service) adapterForKey(key string) (ResidentTUIAdapter, bool) {
	dir, err := s.directory(key)
	if err != nil {
		return nil, false
	}
	var spec Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil {
		return nil, false
	}
	return residentTUIAdapter(spec.Executor)
}

func validateResidentLaunch(spec Spec) error {
	if adapter, ok := residentTUIAdapter(spec.Executor); ok {
		if configurer, ok := adapter.(LaunchConfigurer); ok {
			return configurer.ValidateLaunch(spec)
		}
	}
	if spec.ClassifierModel != "" || spec.AllowMetered {
		return errors.New("INVALID_CLAUDE_CLASSIFIER_LAUNCH")
	}
	return nil
}
