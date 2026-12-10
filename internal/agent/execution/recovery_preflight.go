package agentexecution

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
)

// RecoveryObservation checks the same native evidence required by a restore launch.
type RecoveryObservation struct {
	State           string `json:"state"`
	SessionID       string `json:"sessionId"`
	ProviderID      string `json:"providerId"`
	Executor        string `json:"executor"`
	ConfiguredModel string `json:"configuredModel"`
	ClassifierModel string `json:"classifierModel,omitempty"`
	AllowMetered    bool   `json:"allowMetered"`
	GatewayRouted   *bool  `json:"gatewayRouted,omitempty"`
}

func (s Service) ObserveRecovery(ctx context.Context, key string) (RecoveryObservation, error) {
	dir, err := s.directory(key)
	if err != nil {
		return RecoveryObservation{}, err
	}
	var source providerRecoverySource
	if journal.Read(filepath.Join(dir, "spec.json"), &source.Spec) != nil ||
		journal.Read(filepath.Join(dir, "receipt.json"), &source.Receipt) != nil ||
		source.Spec.Key != key || source.Receipt.Binding == nil || source.Receipt.Workspace == nil {
		return RecoveryObservation{}, errors.New("SESSION_RECOVERY_BINDING_CONFLICT")
	}
	binding := *source.Receipt.Binding
	out := RecoveryObservation{
		SessionID: binding.ID, ProviderID: binding.ProviderID, Executor: source.Spec.Executor,
	}
	if runner := agent.Get(out.Executor); runner != nil {
		routed := usesManagedGatewayRoute(runner)
		out.GatewayRouted = &routed
	}
	switch err := s.resolveExecutionSession(binding.ID); {
	case err == nil:
		proof, err := s.PreparedSession(key)
		if err != nil {
			return RecoveryObservation{}, err
		}
		out.State, out.ConfiguredModel, out.ClassifierModel = "ready", proof.ConfiguredModel, proof.ClassifierModel
		out.AllowMetered = proof.AllowMetered
	case err.Error() == "SESSION_TARGET_NOT_FOUND":
		path, err := s.lifecycleFile(binding)
		if err != nil {
			return RecoveryObservation{}, err
		}
		unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
		if err != nil {
			return RecoveryObservation{}, err
		}
		defer unlock()
		if journal.Read(path, &source.Lifecycle) != nil {
			return RecoveryObservation{}, errors.New("SESSION_LIFECYCLE_UNAVAILABLE")
		}
		if source.Lifecycle.Structured {
			return RecoveryObservation{}, errors.New("SESSION_LIFECYCLE_UNAVAILABLE")
		}
		out.ConfiguredModel, out.ClassifierModel = source.Lifecycle.ConfiguredModel(), source.Lifecycle.ClassifierModel
		out.AllowMetered = source.Lifecycle.EffectiveAllowMetered(source.Spec.AllowMetered)
		spec := Spec{
			Key: "recovery-observation", ResumeFrom: key, SessionID: binding.ID, ResumeProvider: binding.ProviderID,
			Executor: out.Executor, Persistent: true, RestoreBinding: true,
			Model: out.ConfiguredModel, ClassifierModel: out.ClassifierModel, AllowMetered: out.AllowMetered,
		}
		if _, err = s.providerRecovery(ctx, spec, source); err != nil {
			return RecoveryObservation{}, err
		}
		out.State = "missing"
	default:
		return RecoveryObservation{}, errors.New("SESSION_RECOVERY_TARGET_OBSERVATION_FAILED")
	}
	root, release, err := s.lockWorkspaceWriter(ctx, source.Receipt.Workspace.Directory)
	if err != nil {
		return RecoveryObservation{}, err
	}
	defer release()
	if err := s.workspaceWriterReady(root); err != nil {
		return RecoveryObservation{}, err
	}
	return out, nil
}
