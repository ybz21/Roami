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
	store            *agentproviders.Store
	ensureMCode      func(ctx context.Context, model string) (string, error)
	resolvePublished func(ctx context.Context, model string) string
	preLaunch        func(ctx context.Context, executor, model string) error
}

// NewProviderGatewaySyncer wraps an agentproviders.Store for pre-launch gateway config sync.
func NewProviderGatewaySyncer(store *agentproviders.Store) *ProviderGatewaySyncer {
	syncer := &ProviderGatewaySyncer{store: store}
	if store != nil {
		syncer.ensureMCode = store.EnsureMCodeGatewayLaunchConfig
	}
	return syncer
}

// WithPublishedModelResolver resolves opaque gateway catalog UUIDs (e.g. pool/route IDs)
// into published `roami.gateway/...` model IDs before syncing provider configs.
func (s *ProviderGatewaySyncer) WithPublishedModelResolver(fn func(ctx context.Context, model string) string) *ProviderGatewaySyncer {
	if s == nil {
		return nil
	}
	s.resolvePublished = fn
	return s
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
	if s.store == nil && s.ensureMCode == nil && s.resolvePublished == nil {
		return model, nil
	}
	if model != "" && s.resolvePublished != nil {
		if published := strings.TrimSpace(s.resolvePublished(ctx, model)); published != "" {
			model = published
		}
	}

	switch executor {
	case "mcode":
		if s.ensureMCode != nil {
			// Ensure defaultModel points at custom_provider:* before mcode TUI boots,
			// preventing the blocking official login prompt.
			if resolved, err := s.ensureMCode(ctx, model); err == nil && strings.TrimSpace(resolved) != "" {
				return strings.TrimSpace(resolved), nil
			}
		}
		// mcode rejects bare opaque IDs without provider/model syntax; drop them so mcode
		// falls back cleanly to its configured defaultModel instead of exiting immediately.
		if model != "" && !strings.Contains(model, "/") {
			return "", nil
		}
		return model, nil
	case "claude", "opencode", "codex", "pi":
		if model == "" {
			return "", nil
		}
		if s.store != nil {
			if view, err := s.store.View(ctx, executor); err == nil {
				if resolved := strings.TrimSpace(agentproviders.NativeModelID(executor, model, view)); resolved != "" && !looksLikeOpaqueUUID(resolved) {
					return resolved, nil
				}
			}
		}
		if looksLikeOpaqueUUID(model) {
			return "", nil
		}
		return model, nil
	case "antigravity", "native":
		if looksLikeOpaqueUUID(model) {
			return "", nil
		}
		return model, nil
	default:
		return model, nil
	}
}

func looksLikeOpaqueUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}
