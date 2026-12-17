package agentexecution

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/runtime"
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

	// PrepareInteractive prepares interactive launch flags (such as scoped lifecycle hooks).
	// hasLifecycleHooks must be true when scoped lifecycle callbacks are installed; recovery
	// launches (ResumeFrom != "") reject false with SESSION_RECOVERY_HOOKS_UNAVAILABLE.
	// When err != nil, callers ignore hasLifecycleHooks.
	PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (prepared spawn.AgentConfig, hasLifecycleHooks bool, err error)

	BuildLaunch(ac spawn.AgentConfig, promptFile string) string
	BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string
	NormalizeEvent(event SessionEvent) (normalized SessionEvent, completed, ignore bool)
	PromptHash(prompt, expectedHash string) string
	ValidConversationID(id string) bool
	StrictInitialBinding() bool
	AllowsRecoveryModelChange() bool
	VerifyRecoveryTranscript(s Service, check RecoveryTranscriptCheck) bool
	StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error)
	ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, statePath string) (Status, bool, error)
	ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error)
}

// NativeModelResolver maps logical Roami model IDs to provider-native model identifiers.
type NativeModelResolver interface {
	NativeModelID(ctx context.Context, s Service, model string) string
}

// ModelIdleReconciler normalizes and reconciles local model-picker turns that settled without user input.
type ModelIdleReconciler interface {
	NormalizeModelIdle(s Service, state record.Lifecycle) (record.Lifecycle, bool)
	ReconcileModelIdleResult(ctx context.Context, s Service, key string, receipt Receipt, previous Result) (Status, bool, error)
}

// DirectIdleObserver is an optional capability for confirming idle state or direct turn completion.
type DirectIdleObserver interface {
	ObserveIdle(s Service, binding SessionBinding, state record.Lifecycle, statePath string) bool
	ReconcileDirectCompletion(ctx context.Context, s Service, binding SessionBinding, state *record.Lifecycle, statePath string, preparedContinuation bool) error
}

// ValidatedCommandBuilder lets an adapter reject missing or unencodable launch config fail-closed before exec.
type ValidatedCommandBuilder interface {
	ValidateLaunchConfig(ac spawn.AgentConfig, conversation string) error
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

// EventConversationIDValidator lets an adapter enforce its conversation ID format during event observation.
type EventConversationIDValidator interface {
	ValidEventConversationID(id string) bool
}

// ForeignCompletionExemptor is an optional capability for executors whose internal child threads
// inherit completion notifications that should record a conflict without invalidating the root turn.
type ForeignCompletionExemptor interface {
	ExemptsForeignCompletion(event SessionEvent) bool
}

// ContinuationInputGuard is an optional capability for verifying pane input readiness before continuation.
type ContinuationInputGuard interface {
	RequiresContinuationInputReady(spec Spec) bool
	CheckContinuationInput(s Service, recorded, current SessionBinding) error
}

// StatusObservationAdapter is an optional capability for live progress and interaction reporting.
type StatusObservationAdapter interface {
	ReportProgress(key string, state record.Lifecycle, binding SessionBinding, status Status, dir string) (*ReportedProgress, *ReportedToolError, *NativeToolActivity)
	UnconfirmedSubmissionCode(state record.Lifecycle, binding SessionBinding, status Status) string
	ObserveInteraction(s Service, state record.Lifecycle, binding, recorded SessionBinding, now time.Time) *NativeInteraction
}

// PreparedRefusalAdapter is an optional capability for attaching structured refusal evidence to prepared sessions.
type PreparedRefusalAdapter interface {
	ClassifyPreparedRefusal(key, settledKey string, later PreparedTurnProof, selected *PreparedSession)
}

// ExtendedReconciler is an optional capability for rejection cancellation and missing-execution reconciliation.
type ExtendedReconciler interface {
	CancelRejected(s Service, key string, status Status) (Status, bool, error)
	ReconcileMissingExecution(ctx context.Context, s Service, key, dir string, spec Spec, receipt Receipt, previous Result, hasResult bool) (Status, bool, error)
}

// InitialMissingReconciler settles an exited initial launch that never bound a provider session.
type InitialMissingReconciler interface {
	ReconcileMissingInitial(ctx context.Context, s Service, key, dir string, spec Spec, receipt Receipt) (Status, bool, error)
}

var (
	residentTUIAdaptersMu sync.RWMutex
	residentTUIAdapters   = map[string]ResidentTUIAdapter{}
)

func isNilResidentTUIAdapter(adapter ResidentTUIAdapter) bool {
	if adapter == nil {
		return true
	}
	v := reflect.ValueOf(adapter)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// RegisterResidentTUIAdapter registers a resident TUI adapter under its exact Kind().
// Duplicate kinds and nil/typed-nil adapters are rejected to prevent silent policy replacement.
func RegisterResidentTUIAdapter(adapter ResidentTUIAdapter) error {
	if isNilResidentTUIAdapter(adapter) {
		return fmt.Errorf("INVALID_RESIDENT_TUI_ADAPTER")
	}
	kind := adapter.Kind()
	if kind == "" {
		return fmt.Errorf("INVALID_RESIDENT_TUI_ADAPTER")
	}
	residentTUIAdaptersMu.Lock()
	defer residentTUIAdaptersMu.Unlock()
	if _, exists := residentTUIAdapters[kind]; exists {
		return fmt.Errorf("RESIDENT_TUI_ADAPTER_ALREADY_REGISTERED: %s", kind)
	}
	residentTUIAdapters[kind] = adapter
	return nil
}

func mustRegisterResidentTUIAdapter(adapter ResidentTUIAdapter) {
	if err := RegisterResidentTUIAdapter(adapter); err != nil {
		panic(err)
	}
}

func residentTUIAdapter(executor string) (ResidentTUIAdapter, bool) {
	if executor == "" {
		return nil, false
	}
	residentTUIAdaptersMu.RLock()
	adapter, ok := residentTUIAdapters[executor]
	residentTUIAdaptersMu.RUnlock()
	if !ok || isNilResidentTUIAdapter(adapter) || adapter.Kind() != executor || !adapter.SupportsResidentTUI() {
		return nil, false
	}
	return adapter, true
}

func supportsResidentTUI(executor string) bool {
	_, ok := residentTUIAdapter(executor)
	return ok
}

// SupportsResidentTUI reports whether executor has a registered resident TUI adapter.
func SupportsResidentTUI(executor string) bool {
	return supportsResidentTUI(executor)
}

// ResidentTUIAdapterKinds returns sorted executor kinds that support resident TUI execution.
func ResidentTUIAdapterKinds() []string {
	type entry struct {
		kind    string
		adapter ResidentTUIAdapter
	}
	residentTUIAdaptersMu.RLock()
	snapshot := make([]entry, 0, len(residentTUIAdapters))
	for kind, adapter := range residentTUIAdapters {
		snapshot = append(snapshot, entry{kind: kind, adapter: adapter})
	}
	residentTUIAdaptersMu.RUnlock()

	kinds := make([]string, 0, len(snapshot))
	for _, item := range snapshot {
		if !isNilResidentTUIAdapter(item.adapter) && item.adapter.Kind() == item.kind && item.adapter.SupportsResidentTUI() {
			kinds = append(kinds, item.kind)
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

func validSessionEventProviderID(adapter ResidentTUIAdapter, id string) bool {
	if id == "" || len(id) > 300 {
		return false
	}
	if validator, ok := adapter.(EventConversationIDValidator); ok {
		return validator.ValidEventConversationID(id)
	}
	return true
}
