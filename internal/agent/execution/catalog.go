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

// DiscoverExecutorsFromRegistry builds the executor catalog directly from the
// unified Layer 1 SessionDriver registry ("term" + "api").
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

// Discovery never invokes providers or treats installation as authentication.
func DiscoverExecutors() ExecutorCatalog {
	api := apidriver.New()
	termDescriptor := sessiondriver.DriverDescriptor{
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
	result := ExecutorCatalog{
		Version:    1,
		ObservedMS: time.Now().UnixMilli(),
		Drivers:    []sessiondriver.DriverDescriptor{api.Descriptor(), termDescriptor},
		Candidates: []ExecutorCandidate{},
	}
	for _, item := range api.Executors() {
		result.Candidates = append(result.Candidates, candidateFromDescriptor(item))
	}
	for _, kind := range agent.Kinds() {
		_, err := agent.ResolveBinary(kind)
		descriptor := agent.Describe(agent.Get(kind))
		resident := supportsResidentTUI(kind)
		result.Candidates = append(result.Candidates, ExecutorCandidate{
			Interactive: descriptor.Interactive, Persistent: resident && descriptor.Interactive, ResidentTUI: resident,
			GatewayRouted: descriptor.Models,
			DisplayName:   descriptor.DisplayName, Kind: kind, DriverMode: string(sessiondriver.ModeTerm),
			Installed: err == nil, Tracked: descriptor.Managed && resident,
			Authentication: "unknown", Usage: "unknown",
		})
	}
	if preferred := agent.Default(); preferred != nil {
		result.DefaultExecutor = preferred.Kind()
	}
	return result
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
