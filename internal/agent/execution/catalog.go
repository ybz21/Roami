package agentexecution

import (
	"fmt"
	"os/exec"
	"regexp"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	sessiondriver "github.com/ybz21/Roami/internal/session/driver"
	apidriver "github.com/ybz21/Roami/internal/session/driver/api"
)

type ExecutorCandidate struct {
	Interactive    bool   `json:"interactive"`
	Persistent     bool   `json:"persistent"`
	ResidentTUI    bool   `json:"residentTui"`
	GatewayRouted  bool   `json:"gatewayRouted"`
	DisplayName    string `json:"displayName"`
	Kind           string `json:"kind"`
	DriverMode     string `json:"driverMode"`
	Installed      bool   `json:"installed"`
	Tracked        bool   `json:"tracked"`
	Authentication string `json:"authentication"`
	Usage          string `json:"usage"`
}

type ExecutorCatalog struct {
	Version             int                              `json:"version"`
	ObservedMS          int64                            `json:"observedMs"`
	DefaultExecutor     string                           `json:"defaultExecutor,omitempty"`
	Drivers             []sessiondriver.DriverDescriptor `json:"drivers,omitempty"`
	Candidates          []ExecutorCandidate              `json:"candidates"`
	CommandAvailability map[string]bool                  `json:"commandAvailability,omitempty"`
}

// TermDriverDescriptor is the single source of truth for the Layer 1 "term"
// driver's capabilities and registered resident TUI CLI adapters.
func TermDriverDescriptor() sessiondriver.DriverDescriptor {
	return sessiondriver.DriverDescriptor{
		Mode:        sessiondriver.ModeTerm,
		Name:        "roami-term",
		DisplayName: "Roami Terminal Resident TUI",
		Executors:   ResidentTUIAdapterKinds(),
		Capabilities: sessiondriver.Capabilities{
			Interactive:       true,
			Persistent:        true,
			ResidentTUI:       true,
			GatewayRouted:     false,
			Managed:           true,
			RequiresTerminal:  true,
			SupportsModelLoop: false,
		},
	}
}

// TermExecutorDescriptors is the single source of truth for all terminal-backed
// CLI executor descriptors. Discovery never invokes providers or infers auth.
func TermExecutorDescriptors() []sessiondriver.ExecutorDescriptor {
	kinds := agent.CLIKinds()
	out := make([]sessiondriver.ExecutorDescriptor, 0, len(kinds))
	for _, kind := range kinds {
		_, err := agent.ResolveBinary(kind)
		runner := agent.Get(kind)
		desc := agent.Describe(runner)
		resident := supportsResidentTUI(kind)
		out = append(out, sessiondriver.ExecutorDescriptor{
			Kind:        kind,
			DisplayName: desc.DisplayName,
			DriverMode:  sessiondriver.ModeTerm,
			Installed:   err == nil,
			Tracked:     desc.Managed && resident,
			Capabilities: sessiondriver.Capabilities{
				Interactive:       desc.Interactive,
				Persistent:        resident && desc.Interactive,
				ResidentTUI:       resident,
				GatewayRouted:     usesManagedGatewayRoute(runner),
				Managed:           desc.Managed,
				RequiresTerminal:  true,
				SupportsModelLoop: false,
			},
		})
	}
	return out
}

// MiniMax Code resolves its native profile without a managed route preflight.
func usesManagedGatewayRoute(runner agent.Agent) bool {
	return runner.Kind() != "mcode" && agent.Describe(runner).Models
}

type catalogTermDriver struct{}

func (catalogTermDriver) Mode() sessiondriver.Mode                   { return sessiondriver.ModeTerm }
func (catalogTermDriver) Descriptor() sessiondriver.DriverDescriptor { return TermDriverDescriptor() }
func (catalogTermDriver) SupportsExecutor(kind string) bool          { return supportsResidentTUI(kind) }
func (catalogTermDriver) Executors() []sessiondriver.ExecutorDescriptor {
	return TermExecutorDescriptors()
}

func candidateFromDescriptor(item sessiondriver.ExecutorDescriptor) ExecutorCandidate {
	return ExecutorCandidate{
		Interactive:    item.Capabilities.Interactive,
		Persistent:     item.Capabilities.Persistent,
		ResidentTUI:    item.Capabilities.ResidentTUI,
		GatewayRouted:  item.Capabilities.GatewayRouted,
		DisplayName:    item.DisplayName,
		Kind:           item.Kind,
		DriverMode:     string(item.DriverMode),
		Installed:      item.Installed,
		Tracked:        item.Tracked,
		Authentication: "unknown",
		Usage:          "unknown",
	}
}

// DiscoverExecutorsFromRegistry builds the executor catalog from a Layer 1
// SessionDriver registry ("term" + "api"). This is the single canonical catalog
// construction path.
func DiscoverExecutorsFromRegistry(registry *sessiondriver.Registry) ExecutorCatalog {
	if registry == nil {
		return DiscoverExecutors()
	}
	result := ExecutorCatalog{
		Version:    1,
		ObservedMS: time.Now().UnixMilli(),
		Drivers:    registry.Descriptors(),
		Candidates: []ExecutorCandidate{},
	}
	for _, item := range registry.Executors() {
		result.Candidates = append(result.Candidates, candidateFromDescriptor(item))
	}
	if preferred := agent.Default(); preferred != nil {
		result.DefaultExecutor = preferred.Kind()
	}
	return result
}

// DiscoverExecutors builds the default "term" + "api" driver registry and
// delegates to DiscoverExecutorsFromRegistry.
func DiscoverExecutors() ExecutorCatalog {
	registry := sessiondriver.NewRegistry()
	registry.MustRegister(catalogTermDriver{})
	registry.MustRegister(apidriver.New())
	return DiscoverExecutorsFromRegistry(registry)
}

func (c *ExecutorCatalog) ProbeCommands(commands []string) error {
	if len(commands) > 24 {
		return fmt.Errorf("INVALID_EXECUTOR_COMMANDS")
	}
	valid := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,100}$`)
	for _, name := range commands {
		if !valid.MatchString(name) {
			return fmt.Errorf("INVALID_EXECUTOR_COMMANDS")
		}
	}
	c.CommandAvailability = map[string]bool{}
	for _, name := range commands {
		_, err := exec.LookPath(name)
		c.CommandAvailability[name] = err == nil
	}
	return nil
}
