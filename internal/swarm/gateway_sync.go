package swarm

import (
	"context"
	"strings"

	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
)

// modelResolvingGatewaySyncer is an optional extension of GatewaySyncer that also
// returns the executor-native model flag resolved against local gateway profiles.
type modelResolvingGatewaySyncer interface {
	PrepareLaunchModel(ctx context.Context, executor, model string) (string, error)
}

// ProviderGatewaySyncer implements GatewaySyncer on top of agentproviders.Store.
// Optional pre-launch sync failures never block starting a member session.
type ProviderGatewaySyncer struct {
	store       *agentproviders.Store
	ensureMCode func(ctx context.Context, model string) (string, error)
	preLaunch   func(ctx context.Context, executor, model string) error
}

// NewProviderGatewaySyncer wraps an agentproviders.Store for pre-launch gateway config sync.
func NewProviderGatewaySyncer(store *agentproviders.Store) *ProviderGatewaySyncer {
	syncer := &ProviderGatewaySyncer{store: store}
	if store != nil {
		syncer.ensureMCode = store.EnsureMCodeGatewayLaunchConfig
	}
	return syncer
}

// WithPreLaunchHook attaches an optional pre-launch callback (such as gateway inject scripts).
// Hook errors are intentionally non-fatal so optional sync never blocks member startup.
func (s *ProviderGatewaySyncer) WithPreLaunchHook(fn func(ctx context.Context, executor, model string) error) *ProviderGatewaySyncer {
	if s == nil {
		return nil
	}
	s.preLaunch = fn
	return s
}

// PrepareLaunch synchronizes provider-local gateway settings before launching executor.
func (s *ProviderGatewaySyncer) PrepareLaunch(ctx context.Context, executor, model string) error {
	_, err := s.PrepareLaunchModel(ctx, executor, model)
	return err
}

// PrepareLaunchModel synchronizes gateway config and returns the executor-native model flag.
func (s *ProviderGatewaySyncer) PrepareLaunchModel(ctx context.Context, executor, model string) (string, error) {
	executor = strings.ToLower(strings.TrimSpace(executor))
	model = strings.TrimSpace(model)
	if ctx != nil && ctx.Err() != nil {
		return model, ctx.Err()
	}
	if s == nil {
		return model, nil
	}
	if s.preLaunch != nil {
		_ = s.preLaunch(ctx, executor, model)
	}
	if s.store == nil && s.ensureMCode == nil {
		return model, nil
	}

	switch executor {
	case "mcode":
		if s.ensureMCode == nil {
			return model, nil
		}
		// Ensure defaultModel points at custom_provider:* before mcode TUI boots,
		// preventing the blocking official login prompt.
		if resolved, err := s.ensureMCode(ctx, model); err == nil && strings.TrimSpace(resolved) != "" {
			return strings.TrimSpace(resolved), nil
		}
		return model, nil
	case "claude", "opencode":
		if model == "" || s.store == nil {
			return model, nil
		}
		if view, err := s.store.View(ctx, executor); err == nil {
			if resolved := strings.TrimSpace(agentproviders.NativeModelID(executor, model, view)); resolved != "" {
				return resolved, nil
			}
		}
		return model, nil
	case "codex", "pi", "antigravity", "native":
		return model, nil
	default:
		return model, nil
	}
}
