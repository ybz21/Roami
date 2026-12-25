// Package doctor implements `roami doctor [--json]`, a fast read-only snapshot
// of the local node's executors, model gateway, connectors, and device tools.
package doctor

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"text/tabwriter"

	agentexecution "github.com/ybz21/Roami/internal/agent/execution"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/agent/daemon"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/modelgateway"
	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/internal/runtime"
)

type Report struct {
	Executors    ExecutorsHealth    `json:"executors"`
	ModelGateway ModelGatewayHealth `json:"modelGateway"`
	Connectors   ConnectorsHealth   `json:"connectors"`
	Devices      DevicesHealth      `json:"devices"`
}

type ExecutorsHealth struct {
	Default   string   `json:"default,omitempty"`
	Installed []string `json:"installed"`
}

type ModelGatewayHealth struct {
	Reachable     bool   `json:"reachable"`
	EnabledModels int    `json:"enabledModels"`
	Error         string `json:"error,omitempty"`
}

type ConnectorsHealth struct {
	Total     int      `json:"total"`
	Enabled   int      `json:"enabled"`
	Platforms []string `json:"platforms"`
	Error     string   `json:"error,omitempty"`
}

type DevicesHealth struct {
	ADBAvailable bool `json:"adbAvailable"`
}

// Probes allows deterministic testing without hitting host sockets or disk.
type Probes struct {
	Executors    func() ExecutorsHealth
	ModelGateway func() ModelGatewayHealth
	Connectors   func() ConnectorsHealth
	Devices      func() DevicesHealth
}

func defaultProbes() Probes {
	return Probes{
		Executors:    probeExecutors,
		ModelGateway: probeModelGateway,
		Connectors:   probeConnectors,
		Devices:      probeDevices,
	}
}

func Run(args []string) int {
	return RunWith(defaultProbes(), args, os.Stdout, os.Stderr)
}

func RunWith(probes Probes, args []string, out, errOut io.Writer) int {
	if len(args) > 0 && clihelp.IsHelp(args[0]) {
		fs := clihelp.NewCommandFlags("doctor")
		fs.SetOutput(out)
		fs.Usage()
		return 0
	}
	fs := clihelp.NewCommandFlags("doctor")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	report := Report{
		Executors:    probes.Executors(),
		ModelGateway: probes.ModelGateway(),
		Connectors:   probes.Connectors(),
		Devices:      probes.Devices(),
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CHECK\tSTATUS\tDETAIL")
	fmt.Fprintf(tw, "executors\tok\tdefault=%s installed=%s\n", report.Executors.Default, strings.Join(report.Executors.Installed, ","))
	gwState := "offline"
	gwDetail := report.ModelGateway.Error
	if report.ModelGateway.Reachable {
		gwState = "ok"
		gwDetail = fmt.Sprintf("enabledModels=%d", report.ModelGateway.EnabledModels)
	}
	fmt.Fprintf(tw, "model-gateway\t%s\t%s\n", gwState, gwDetail)
	connState := "ok"
	connDetail := fmt.Sprintf("enabled=%d/%d platforms=%s", report.Connectors.Enabled, report.Connectors.Total, strings.Join(report.Connectors.Platforms, ","))
	if report.Connectors.Error != "" {
		connState = "error"
		connDetail = report.Connectors.Error
	}
	fmt.Fprintf(tw, "connectors\t%s\t%s\n", connState, connDetail)
	adbState := "missing"
	if report.Devices.ADBAvailable {
		adbState = "ok"
	}
	fmt.Fprintf(tw, "adb\t%s\tAndroid CLI\n", adbState)
	_ = tw.Flush()
	return 0
}

func probeExecutors() ExecutorsHealth {
	cat := agentexecution.DiscoverExecutors()
	installed := make([]string, 0, len(cat.Candidates))
	for _, c := range cat.Candidates {
		if c.Installed {
			installed = append(installed, c.Kind)
		}
	}
	sort.Strings(installed)
	return ExecutorsHealth{Default: cat.DefaultExecutor, Installed: installed}
}

func probeModelGateway() ModelGatewayHealth {
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		return ModelGatewayHealth{Error: err.Error()}
	}
	raw, err := daemon.Request(modelgateway.Socket(paths.Socket), "GET", "/v1/model-gateway/models?enabled=true", nil)
	if err != nil {
		return ModelGatewayHealth{Error: err.Error()}
	}
	var reply struct {
		Data struct {
			Models []json.RawMessage `json:"models"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return ModelGatewayHealth{Reachable: true, Error: err.Error()}
	}
	return ModelGatewayHealth{Reachable: true, EnabledModels: len(reply.Data.Models)}
}

func probeConnectors() ConnectorsHealth {
	env := plugin.NewEnv(runtime.New())
	store, err := plugin.Open(env)
	if err != nil {
		return ConnectorsHealth{Platforms: []string{}, Error: err.Error()}
	}
	defer store.Close()
	_ = plugin.SyncBuiltins(store)
	plugins, err := store.List()
	if err != nil {
		return ConnectorsHealth{Platforms: []string{}, Error: err.Error()}
	}
	total, enabled := 0, 0
	platSet := map[string]bool{}
	for _, p := range plugins {
		if p.Manifest.Category != "connector" {
			continue
		}
		total++
		if p.Enabled {
			enabled++
		}
		for _, c := range p.Manifest.Contributes.Connectors {
			if c.ID != "" {
				platSet[c.ID] = true
			}
		}
	}
	plats := make([]string, 0, len(platSet))
	for k := range platSet {
		plats = append(plats, k)
	}
	sort.Strings(plats)
	return ConnectorsHealth{Total: total, Enabled: enabled, Platforms: plats}
}

func probeDevices() DevicesHealth {
	_, err := exec.LookPath("adb")
	return DevicesHealth{ADBAvailable: err == nil}
}
