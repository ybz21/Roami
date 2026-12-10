package agentexecution

import (
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	sessionrecovery "github.com/ybz21/Roami/internal/session/recovery"
)

type PreparedSession struct {
	LaunchKey        string           `json:"launchKey"`
	SessionID        string           `json:"sessionId"`
	Executor         string           `json:"executor"`
	ConfiguredModel  string           `json:"configuredModel"`
	AllowMetered     bool             `json:"allowMetered"`
	ClassifierModel  string           `json:"classifierModel,omitempty"`
	Binding          SessionBinding   `json:"sessionBinding"`
	Workspace        Workspace        `json:"workspace"`
	Ready            bool             `json:"ready"`
	GatewayRouted    *bool            `json:"gatewayRouted,omitempty"`
	RouteRefusal     *PreparedRefusal `json:"routeRefusal,omitempty"`
	ContextRejection *PreparedRefusal `json:"contextRejection,omitempty"`
	RecoveredFrom    string           `json:"recoveredFrom,omitempty"`
	CompletedKey     string           `json:"completedLaunchKey,omitempty"`
}

type PreparedRefusal struct {
	LaunchKey    string `json:"launchKey"`
	Code         string `json:"code"`
	StopEvidence string `json:"stopEvidenceSha256"`
	FinishedMS   int64  `json:"finishedMs"`
}

var projectMainLaunchKey = regexp.MustCompile(`^project-main:[a-f0-9]{32}:[a-f0-9]{24}(:retry-[1-9][0-9]{0,18})?$`)

var routeRefusalDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// PreparedTurnProof carries the recorded spec, receipt, and result of a settled turn on a prepared session.
type PreparedTurnProof struct {
	Spec       Spec
	Receipt    Receipt
	Result     Result
	NativeIdle bool
}

func preparedModelOriginAllowed(spec Spec, receipt Receipt) bool {
	if !record.PreparedModelOrigin(spec, receipt) {
		return false
	}
	return spec.SessionID == "" || supportsResidentTUI(spec.Executor)
}

func preparedTurnMatches(state record.Lifecycle, proof PreparedTurnProof) bool {
	r := proof.Result
	return state.CompletedKey != "" && proof.Spec.Key == state.CompletedKey && proof.Spec.SessionID == state.Binding.ID && proof.Spec.Executor == state.Executor && proof.Spec.Model == "" && proof.Receipt.Session == state.Binding.ID && proof.Receipt.Binding != nil && reflect.DeepEqual(*proof.Receipt.Binding, state.Binding) && proof.Receipt.Workspace != nil && proof.Receipt.Workspace.Directory == state.Binding.Directory && sessionrecovery.ClassifyOutcome(r.State, r.InputStopped, r.OutcomeKnown, false) == sessionrecovery.LevelSettled
}

func preparedSelection(key string, spec Spec, receipt Receipt, state record.Lifecycle, result Result, later ...PreparedTurnProof) (PreparedSession, error) {
	settledKey := key
	if state.CompletedKey != key {
		if len(later) != 1 || !(state.CompletedKey == "" && later[0].NativeIdle || preparedTurnMatches(state, later[0])) {
			return PreparedSession{}, fmt.Errorf("SESSION_PREPARATION_UNCONFIRMED")
		}
		settledKey = state.CompletedKey
	}

	if spec.Key != key || !spec.Persistent || !preparedModelOriginAllowed(spec, receipt) || spec.Executor == "" || receipt.Binding == nil || receipt.Workspace == nil || receipt.Session != state.Binding.ID || state.Structured || state.State != "idle" || state.LaunchKey != "" || state.CompletedKey != settledKey || state.UnknownReason != "" || state.ProviderConflict != nil || state.EndedIdle || len(state.Tools) != 0 || state.Executor != spec.Executor || state.Model != spec.Model || !record.SamePreparedProvider(*receipt.Binding, state.Binding) || receipt.Workspace.Directory != state.Binding.Directory || result.State != "succeeded" || sessionrecovery.ClassifyOutcome(result.State, result.InputStopped, result.OutcomeKnown, false) != sessionrecovery.LevelSettled {
		return PreparedSession{}, fmt.Errorf("SESSION_PREPARATION_UNCONFIRMED")
	}
	if state.ClassifierModel != spec.ClassifierModel || receipt.ClassifierModel != spec.ClassifierModel {
		return PreparedSession{}, fmt.Errorf("SESSION_PREPARATION_UNCONFIRMED")
	}
	selected := PreparedSession{LaunchKey: key, SessionID: receipt.Session, Executor: spec.Executor, ConfiguredModel: state.ConfiguredModel(), ClassifierModel: state.ClassifierModel, Binding: state.Binding, Workspace: *receipt.Workspace, Ready: true, RecoveredFrom: receipt.RecoveredFrom, CompletedKey: settledKey}
	selected.AllowMetered = state.EffectiveAllowMetered(spec.AllowMetered)
	if runner := agent.Get(spec.Executor); runner != nil {
		routed := usesManagedGatewayRoute(runner)
		selected.GatewayRouted = &routed
	}
	if len(later) == 1 {
		if adapter, ok := residentTUIAdapter(spec.Executor); ok {
			if classifier, ok := adapter.(PreparedRefusalAdapter); ok {
				classifier.ClassifyPreparedRefusal(key, settledKey, later[0], &selected)
			}
		}
	}
	return selected, nil
}

// Preserve the original provider while checking its latest settled turn.
func (s Service) PreparedSession(key string) (PreparedSession, error) {
	dir, err := s.directory(key)
	if err != nil {
		return PreparedSession{}, err
	}
	var spec Spec
	var receipt Receipt
	var result Result
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil || journal.Read(filepath.Join(dir, "result.json"), &result) != nil || receipt.Binding == nil {
		return PreparedSession{}, fmt.Errorf("SESSION_PREPARATION_UNCONFIRMED")
	}
	binding, err := s.paneBinding(receipt.Session, false)
	if err != nil || binding.ResourceID() != receipt.Binding.ResourceID() {
		return PreparedSession{}, fmt.Errorf("SESSION_BINDING_UNAVAILABLE")
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return PreparedSession{}, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return PreparedSession{}, err
	}
	defer unlock()
	var state record.Lifecycle
	if journal.Read(path, &state) != nil {
		return PreparedSession{}, fmt.Errorf("SESSION_LIFECYCLE_UNAVAILABLE")
	}
	if state.Structured {
		return PreparedSession{}, fmt.Errorf("SESSION_LIFECYCLE_UNAVAILABLE")
	}
	if binding.PID != state.Binding.PID || binding.Directory != state.Binding.Directory ||
		binding.HostProof == "" || binding.HostProof != state.Binding.HostProof ||
		binding.DirectoryProof == "" || binding.DirectoryProof != state.Binding.DirectoryProof {
		return PreparedSession{}, fmt.Errorf("SESSION_BINDING_UNAVAILABLE")
	}
	if state.ModelSelection != nil {
		return PreparedSession{}, fmt.Errorf("SESSION_MODEL_SELECTION_PENDING")
	}
	adapter, _ := residentTUIAdapter(state.Executor)
	if reconciler, ok := adapter.(ModelIdleReconciler); ok {
		if normalized, ok := reconciler.NormalizeModelIdle(s, state); ok {
			state = normalized
		}
	}
	var later []PreparedTurnProof
	if state.CompletedKey == "" {
		if observer, ok := adapter.(DirectIdleObserver); ok && observer.ObserveIdle(s, binding, state, path) {
			later = append(later, PreparedTurnProof{NativeIdle: true})
		}
	}
	if state.CompletedKey != key && state.CompletedKey != "" {
		latestDir, problem := s.directory(state.CompletedKey)
		if problem != nil {
			return PreparedSession{}, fmt.Errorf("SESSION_PREPARATION_UNCONFIRMED")
		}
		var current PreparedTurnProof
		if journal.Read(filepath.Join(latestDir, "spec.json"), &current.Spec) != nil || journal.Read(filepath.Join(latestDir, "receipt.json"), &current.Receipt) != nil || journal.Read(filepath.Join(latestDir, "result.json"), &current.Result) != nil {
			return PreparedSession{}, fmt.Errorf("SESSION_PREPARATION_UNCONFIRMED")
		}
		later = append(later, current)
	}
	selected, err := preparedSelection(key, spec, receipt, state, result, later...)
	if err != nil {
		return PreparedSession{}, err
	}
	if !process.Stopped(state.Binding) {
		return PreparedSession{}, fmt.Errorf("SESSION_NOT_IDLE")
	}
	again, err := s.paneBinding(receipt.Session, false)
	if err != nil || again.ResourceID() != binding.ResourceID() || again.PID != binding.PID || again.Directory != binding.Directory ||
		again.HostProof != binding.HostProof || again.DirectoryProof != binding.DirectoryProof {
		return PreparedSession{}, fmt.Errorf("SESSION_BINDING_UNAVAILABLE")
	}
	return selected, nil
}

// A later task must not silently attach to a restarted provider under the same label.
func (s Service) preparedContinuation(current Spec, state record.Lifecycle) error {
	dir, err := s.directory(current.PreparedFrom)
	if err != nil {
		return fmt.Errorf("SESSION_PROVIDER_BINDING_CHANGED")
	}
	var initial Spec
	var receipt Receipt
	var result Result
	if journal.Read(filepath.Join(dir, "spec.json"), &initial) != nil || journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil || journal.Read(filepath.Join(dir, "result.json"), &result) != nil || !preparedModelOriginAllowed(initial, receipt) || !record.PreparedOriginMatches(current, state, initial, receipt, result) {
		return fmt.Errorf("SESSION_PROVIDER_BINDING_CHANGED")
	}
	return nil
}
