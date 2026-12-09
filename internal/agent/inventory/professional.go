package agentinventory

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/agent"
)

//go:embed install-antigravity-cli.sh
var antigravityInstaller string

//go:embed install-mcode.sh
var mcodeInstaller string

// MaintenanceError keeps a stable code for the UI plus the last meaningful
// output line; without the detail an install failure is unexplainable to users.
type MaintenanceError struct {
	Code   string
	Detail string
}

func (e *MaintenanceError) Error() string { return e.Code }

type ProfessionalAgent struct {
	agent.Descriptor
	Verified       bool       `json:"verified"`
	Kind           string     `json:"kind"`
	Installed      bool       `json:"installed"`
	Binary         string     `json:"binary,omitempty"`
	Version        string     `json:"version,omitempty"`
	VersionState   string     `json:"versionState,omitempty"`
	Authentication string     `json:"authentication"`
	UpgradeMethod  string     `json:"upgradeMethod,omitempty"`
	CanUpgrade     bool       `json:"canUpgrade"`
	ModelPreset    string     `json:"modelPreset,omitempty"`
	Quota          AgentQuota `json:"quota"`
}

func DiscoverProfessionalAgents(ctx context.Context) []ProfessionalAgent {
	kinds := agent.Kinds()
	rows := make([]ProfessionalAgent, len(kinds))
	var pending sync.WaitGroup
	for i, kind := range kinds {
		pending.Add(1)
		go func() {
			defer pending.Done()
			rows[i] = discoverProfessionalAgent(ctx, kind)
			readProfessionalVersion(ctx, &rows[i], false)
		}()
	}
	pending.Wait()
	return rows
}

func discoverProfessionalAgent(ctx context.Context, kind string) ProfessionalAgent {
	path, err := agent.ResolveBinary(kind)
	installed := err == nil
	q := AgentQuota{State: "unknown", Reason: "provider_managed"}
	if installed {
		switch kind {
		case "codex":
			q = codexQuota()
			if q.State == "unknown" {
				q.Reason = "no_snapshot"
			}
		case "claude":
			q = claudeQuota(ctx)
		}
	}
	authentication := "unknown"
	if q.Reason == "login_required" {
		authentication = "required"
	}
	if q.Reason == "login_expired" {
		authentication = "expired"
	}
	row := ProfessionalAgent{Descriptor: agent.Describe(agent.Get(kind)), Kind: kind, Installed: installed, Binary: path, Authentication: authentication, Quota: q}
	if installed {
		if plan, err := ProfessionalUpgradePlan(kind); err == nil {
			row.CanUpgrade, row.UpgradeMethod = true, plan.Method
		}
	}
	return row
}

// Explicit checks bypass completed cache entries and join any matching in-flight probe.
func CheckProfessionalAgent(ctx context.Context, kind string) (ProfessionalAgent, error) {
	if agent.Get(kind) == nil {
		return ProfessionalAgent{}, fmt.Errorf("INVALID_AGENT_KIND")
	}
	row := discoverProfessionalAgent(ctx, kind)
	readProfessionalVersion(ctx, &row, true)
	return row, nil
}

type versionOutput struct{ text []byte }

func (out *versionOutput) Write(data []byte) (int, error) {
	count := len(data)
	if remaining := 4096 - len(out.text); remaining > 0 {
		out.text = append(out.text, data[:min(remaining, len(data))]...)
	}
	return count, nil
}

func probeProfessionalVersion(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, path, "--version")
	command.WaitDelay = 100 * time.Millisecond
	output := &versionOutput{}
	command.Stdout = output
	if command.Run() != nil {
		return ""
	}
	version := strings.TrimSpace(strings.SplitN(string(output.text), "\n", 2)[0])
	if len(version) > 256 {
		return ""
	}
	return version
}

func ProfessionalInstallArgs(kind string) ([]string, error) {
	pkg, ok := agent.InstallPackage(kind)
	if !ok {
		return nil, fmt.Errorf("INVALID_AGENT_KIND")
	}
	args := []string{"install", "-g"}
	if pkg.IgnoreScripts {
		args = append(args, "--ignore-scripts")
	}
	return append(args, pkg.Spec()), nil
}

func InstallProfessionalAgent(ctx context.Context, kind string) error {
	select {
	case professionalMaintenance <- struct{}{}:
		defer func() { <-professionalMaintenance }()
	default:
		return &MaintenanceError{Code: "AGENT_MAINTENANCE_BUSY"}
	}
	var newCommand func() *exec.Cmd
	if kind == "antigravity" {
		home, err := os.UserHomeDir()
		if err != nil {
			return &MaintenanceError{Code: "AGENT_INSTALL_FAILED", Detail: err.Error()}
		}
		newCommand = func() *exec.Cmd {
			return exec.CommandContext(ctx, "bash", "-c", antigravityInstaller, "install-antigravity-cli.sh", filepath.Join(home, ".local", "bin"))
		}
	} else if kind == "mcode" {
		newCommand = func() *exec.Cmd { return exec.CommandContext(ctx, "bash", "-c", mcodeInstaller, "install-mcode.sh") }
	} else {
		args, err := ProfessionalInstallArgs(kind)
		if err != nil {
			return err
		}
		newCommand = func() *exec.Cmd { return exec.CommandContext(ctx, "npm", args...) }
	}
	output, err := runMaintenanceCommand(ctx, newCommand)
	if err != nil {
		return maintenanceFailure(ctx, "AGENT_INSTALL_FAILED", output, err)
	}
	professionalVersions.Lock()
	clear(professionalVersions.entries)
	professionalVersions.Unlock()
	return nil
}

func runMaintenanceCommand(ctx context.Context, newCommand func() *exec.Cmd) (string, error) {
	output, err := runCaptured(newCommand())
	// A run killed by timeout leaves npm's aside-renamed staging dir; every later
	// install then dies with ENOTEMPTY before doing any work. Clear it and retry once.
	if err != nil && ctx.Err() == nil && strings.Contains(output, "ENOTEMPTY") && cleanNpmStagingDirs(output) > 0 {
		output, err = runCaptured(newCommand())
	}
	return output, err
}

func runCaptured(command *exec.Cmd) (string, error) {
	tail := &tailBuffer{max: 8192}
	command.Stdout, command.Stderr = tail, tail
	// Orphaned children keep the output pipes open after ctx kills the leader.
	command.WaitDelay = 3 * time.Second
	err := command.Run()
	return tail.String(), err
}

func cleanNpmStagingDirs(output string) int {
	removed := 0
	for _, line := range strings.Split(output, "\n") {
		dest, ok := strings.CutPrefix(strings.TrimSpace(line), "npm error dest ")
		if !ok {
			continue
		}
		dest = strings.Trim(strings.TrimSpace(dest), `'"`)
		if !strings.Contains(filepath.ToSlash(dest), "/node_modules/") || !strings.HasPrefix(filepath.Base(dest), ".") {
			continue
		}
		if os.RemoveAll(dest) == nil {
			removed++
		}
	}
	return removed
}

func maintenanceFailure(ctx context.Context, fallbackCode, output string, cause error) error {
	detail := npmErrorDetail(output)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(cause, context.DeadlineExceeded) {
		if detail == "" {
			detail = "time limit exceeded (slow network or registry mirror)"
		}
		return &MaintenanceError{Code: strings.Replace(fallbackCode, "_FAILED", "_TIMEOUT", 1), Detail: detail}
	}
	if detail == "" {
		detail = cause.Error()
	}
	return &MaintenanceError{Code: fallbackCode, Detail: detail}
}

// npm writes the complete-log pointer last and notices between errors; the line
// naming the real failure is above them.
func npmErrorDetail(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	fallback := ""
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "npm notice") || strings.HasPrefix(line, "npm error A complete log") {
			continue
		}
		line = strings.TrimPrefix(line, "npm error ")
		if fallback == "" {
			fallback = line
		}
		if strings.HasPrefix(line, "code ") || strings.Contains(line, "ENOTEMPTY") || strings.Contains(line, "ERR!") || strings.Contains(line, "gyp ERR") {
			return clipDetail(line)
		}
	}
	return clipDetail(fallback)
}

func clipDetail(line string) string {
	runes := []rune(line)
	if len(runes) <= 240 {
		return line
	}
	return string(runes[:240]) + "…"
}

type tailBuffer struct {
	data []byte
	max  int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if over := len(b.data) - b.max; over > 0 {
		b.data = append(b.data[:0], b.data[over:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string { return string(b.data) }
