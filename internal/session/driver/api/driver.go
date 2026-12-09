// Package api implements the Layer 1 built-in Roami ("native") model API loop
// session driver. It owns native workspace hold/reconciliation orchestration
// and runtime UDS readiness probing while remaining strictly decoupled (both
// directly and transitively) from PTYs, terminal hosts, IPC, term drivers,
// execution internals, and CLI agent adapters.
package api

import (
	"github.com/ybz21/Roami/internal/session/driver"
)

const (
	// KindNative is the canonical executor kind for Roami's built-in model API loop.
	KindNative = "native"
	// AliasRoami is the product-facing alias that resolves to the built-in API driver.
	AliasRoami = "roami"
)

// Options configures the built-in model API loop driver.
type Options struct {
	HomeDir   string
	DataDir   string
	Workspace WorkspacePort
}

// Driver implements driver.APIDriver for Roami's built-in API loop.
type Driver struct {
	options Options
}

var _ driver.APIDriver = (*Driver)(nil)

// New creates a built-in API session driver.
func New(opts ...Options) *Driver {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Driver{options: cfg}
}

func (*Driver) Mode() driver.Mode { return driver.ModeAPI }

func (*Driver) Capabilities() driver.Capabilities {
	return driver.Capabilities{
		Interactive:       false,
		Persistent:        true,
		ResidentTUI:       false,
		GatewayRouted:     true,
		Managed:           true,
		RequiresTerminal:  false,
		SupportsModelLoop: true,
	}
}

func (d *Driver) Descriptor() driver.DriverDescriptor {
	return driver.DriverDescriptor{
		Mode:         driver.ModeAPI,
		Name:         "roami-native",
		DisplayName:  "Roami Native API",
		Executors:    []string{KindNative},
		Capabilities: d.Capabilities(),
	}
}

func (*Driver) SupportsExecutor(kind string) bool {
	return kind == KindNative || kind == AliasRoami
}

func (d *Driver) Executors() []driver.ExecutorDescriptor {
	return []driver.ExecutorDescriptor{
		{
			Kind:         KindNative,
			DisplayName:  "Roami Native",
			DriverMode:   driver.ModeAPI,
			Installed:    true,
			Tracked:      true,
			Capabilities: d.Capabilities(),
		},
	}
}
