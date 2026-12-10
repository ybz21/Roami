package sdk

import (
	"strings"
	"sync"
)

// OverlayAdapter materializes per-session skills, MCPs, and folder mounts for one agent kind.
// Any agent registered in internal/agent without a custom adapter automatically falls back
// to the generic overlay adapter.
type OverlayAdapter interface {
	Kind() string
	ModeDescription() string
	HotReloadable() bool
	Materialize(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error
}

type funcOverlayAdapter struct {
	kind          string
	mode          string
	hotReloadable bool
	materialize   func(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error
}

func (a funcOverlayAdapter) Kind() string            { return a.kind }
func (a funcOverlayAdapter) ModeDescription() string { return a.mode }
func (a funcOverlayAdapter) HotReloadable() bool     { return a.hotReloadable }
func (a funcOverlayAdapter) Materialize(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error {
	return a.materialize(root, spec, skills, mcps, secrets, res)
}

var (
	overlayMu       sync.RWMutex
	overlayAdapters = map[string]OverlayAdapter{}
	defaultAdapter  = funcOverlayAdapter{
		kind:          "generic",
		mode:          "ROAMI_SDK_OVERLAY_DIR + skills/ + mcp.json",
		hotReloadable: false,
		materialize:   materializeGeneric,
	}
)

// RegisterOverlayAdapter registers a per-agent overlay materializer by lowercase kind.
func RegisterOverlayAdapter(adapter OverlayAdapter) {
	if adapter == nil {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(adapter.Kind()))
	if kind == "" {
		return
	}
	overlayMu.Lock()
	defer overlayMu.Unlock()
	overlayAdapters[kind] = adapter
}

// LookupOverlayAdapter returns the adapter registered for kind, or the generic fallback adapter.
func LookupOverlayAdapter(kind string) OverlayAdapter {
	normalized := strings.ToLower(strings.TrimSpace(kind))
	overlayMu.RLock()
	adapter, ok := overlayAdapters[normalized]
	overlayMu.RUnlock()
	if ok && adapter != nil {
		return adapter
	}
	return defaultAdapter
}

// OverlayModeFor describes how per-session skills/MCPs are injected for kind.
func OverlayModeFor(kind string) string {
	return LookupOverlayAdapter(kind).ModeDescription()
}

// IsHotReloadable reports whether kind supports hot-reloading overlay changes without restart.
func IsHotReloadable(kind string) bool {
	return LookupOverlayAdapter(kind).HotReloadable()
}
