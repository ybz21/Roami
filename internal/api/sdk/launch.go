package sdkapi

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ybz21/Roami/internal/agent"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/sdk"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

const nativeRuntimeAgentKind = "roami"

type preparedNativeLaunch struct {
	agent         agent.Agent
	descriptor    agent.Descriptor
	binary        string
	lifecycleArgs []string
	scopedEnv     map[string]string
}

func normalizeAgentKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

func isRegisteredAgent(kind string) bool {
	normalized := normalizeAgentKind(kind)
	return normalized == nativeRuntimeAgentKind || agent.Get(normalized) != nil
}

func defaultSDKAgentKind() string {
	if a := agent.Default(); a != nil {
		return a.Kind()
	}
	return nativeRuntimeAgentKind
}

// prepareNativeLaunch resolves any registered CLI agent through the universal
// agent + agentlifecycle registries. Agents implementing StrictScopedLauncher
// fail closed rather than falling back to an unscoped bare launch.
func (h *Handler) prepareNativeLaunch(ctx context.Context, kind, model, workdir string) (*preparedNativeLaunch, error) {
	a := agent.Get(kind)
	if a == nil {
		return nil, fmt.Errorf("UNKNOWN_AGENT_KIND: %s", kind)
	}
	bin := a.Bin()
	if resolved, err := agent.ResolveBinary(a.Kind()); err == nil && resolved != "" {
		bin = resolved
	}
	plan := &preparedNativeLaunch{
		agent:      a,
		descriptor: agent.Describe(a),
		binary:     bin,
	}

	requiresScoped := agentlifecycle.RequiresScopedLaunch(a.Kind())
	if !agentlifecycle.HasInteractivePreparer(a.Kind()) {
		return plan, nil
	}

	exe, err := os.Executable()
	if err != nil {
		if requiresScoped {
			return nil, fmt.Errorf("LIFECYCLE_SCOPED_LAUNCH_REQUIRED: %w", err)
		}
		return plan, nil
	}
	probeDir := workdir
	if probeDir == "" || !filepath.IsAbs(probeDir) {
		if absData, absErr := filepath.Abs(h.DataDir); absErr == nil {
			probeDir = absData
		}
	}
	absDataDir := h.DataDir
	if absDataDir != "" && !filepath.IsAbs(absDataDir) {
		if absData, absErr := filepath.Abs(absDataDir); absErr == nil {
			absDataDir = absData
		}
	}

	args, envBuilder, supported, prepErr := agentlifecycle.PrepareInteractiveConfig(ctx, a.Kind(), agentlifecycle.SessionOptions{
		Binary:     bin,
		Executable: exe,
		Directory:  probeDir,
		DataDir:    absDataDir,
	})
	if prepErr != nil {
		if requiresScoped {
			return nil, fmt.Errorf("LIFECYCLE_SCOPED_LAUNCH_REQUIRED: %w", prepErr)
		}
		return plan, nil
	}
	if !supported {
		return plan, nil
	}
	if envBuilder != nil {
		scopedEnv, envErr := envBuilder.Env(model)
		if envErr != nil {
			if requiresScoped {
				return nil, fmt.Errorf("LIFECYCLE_SCOPED_LAUNCH_REQUIRED: %w", envErr)
			}
			return plan, nil
		}
		plan.scopedEnv = scopedEnv
	}
	plan.lifecycleArgs = args
	return plan, nil
}

func mergeLaunchEnv(overlay *sdk.MaterializedOverlay, scopedEnv map[string]string) []string {
	merged := make(map[string]string, len(overlay.Env)+len(scopedEnv))
	order := make([]string, 0, len(overlay.Env)+len(scopedEnv))
	set := func(k, v string) {
		if _, exists := merged[k]; !exists {
			order = append(order, k)
		}
		merged[k] = v
	}
	for _, entry := range overlay.Env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			set(k, v)
		}
	}
	if len(scopedEnv) > 0 {
		keys := make([]string, 0, len(scopedEnv))
		for k := range scopedEnv {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			set(k, scopedEnv[k])
			if overlay.EnvPreview != nil && scopedEnv[k] != "" {
				overlay.EnvPreview[k] = scopedEnv[k]
			}
		}
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+merged[k])
	}
	return out
}

func isInteractiveShellBinary(exe string) bool {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(exe)))
	switch base {
	case "sh", "bash", "zsh", "fish", "dash", "ash", "ksh", "csh", "tcsh", "rbash", "pwsh", "powershell", "cmd", "cmd.exe":
		return true
	default:
		return false
	}
}

func ensureBinaryDirInEnv(env []string, exe string) []string {
	if !filepath.IsAbs(exe) {
		return env
	}
	dir := filepath.Dir(exe)
	if dir == "" || dir == "." {
		return env
	}
	out := append([]string(nil), env...)
	for i, entry := range out {
		if strings.HasPrefix(entry, "PATH=") {
			val := strings.TrimPrefix(entry, "PATH=")
			for _, p := range filepath.SplitList(val) {
				if p == dir {
					return out
				}
			}
			out[i] = "PATH=" + dir + string(os.PathListSeparator) + val
			return out
		}
	}
	cur := os.Getenv("PATH")
	for _, p := range filepath.SplitList(cur) {
		if p == dir {
			return out
		}
	}
	if cur != "" {
		return append(out, "PATH="+dir+string(os.PathListSeparator)+cur)
	}
	return append(out, "PATH="+dir)
}

// buildNativeLaunchSpec builds the direct executable + argv for launching an SDK agent process
// without any intermediate interactive login shell.
func buildNativeLaunchSpec(plan *preparedNativeLaunch, model string, overlay *sdk.MaterializedOverlay, prompt string) (string, []string) {
	if plan == nil || plan.agent == nil {
		return "", nil
	}
	exe := strings.TrimSpace(plan.binary)
	if exe == "" {
		return "", nil
	}
	if !filepath.IsAbs(exe) {
		if resolved, err := exec.LookPath(exe); err == nil && resolved != "" {
			exe = resolved
		}
	}
	args := plan.agent.InteractiveArgs(agent.StartOpts{Model: model})
	args = append(args, plan.lifecycleArgs...)
	args = append(args, overlay.LaunchArgs...)

	if strings.TrimSpace(prompt) != "" {
		switch plan.descriptor.InitialPromptMode {
		case agent.InitialPromptFlag:
			if plan.descriptor.PromptFlag != "" {
				args = append(args, plan.descriptor.PromptFlag, prompt)
			} else {
				args = append(args, prompt)
			}
		case agent.InitialPromptDeferred:
			// Deferred agents receive initial prompt after TUI startup.
		default:
			if delim, ok := plan.agent.(interface{ InitialPromptDelimiter() string }); ok && delim.InitialPromptDelimiter() != "" {
				args = append(args, delim.InitialPromptDelimiter())
			}
			args = append(args, prompt)
		}
	}
	return exe, args
}

// startAgentNativePane directly execs the agent binary as the PTY root process (LoginShell=false).
// It never spawns an interactive host shell and fails closed if the target binary is missing or a shell.
func (h *Handler) startAgentNativePane(
	ctx context.Context,
	sessionID, label, workdir string,
	plan *preparedNativeLaunch,
	model string,
	overlay *sdk.MaterializedOverlay,
	prompt string,
) (bool, error) {
	if h.NativeBackend == nil {
		return false, nil
	}
	exe, args := buildNativeLaunchSpec(plan, model, overlay, prompt)
	if exe == "" || isInteractiveShellBinary(exe) {
		return false, fmt.Errorf("SDK_AGENT_EXEC_REQUIRED: refusing to start interactive shell for agent pane")
	}
	paneEnv := ensureBinaryDirInEnv(mergeLaunchEnv(overlay, plan.scopedEnv), exe)
	if _, err := h.NativeBackend.Create(ctx, sessionbackend.CreateSpec{
		SessionID:  sessionID,
		Label:      label,
		Dir:        workdir,
		Exe:        exe,
		Args:       args,
		Env:        paneEnv,
		LoginShell: false,
	}); err != nil {
		return false, err
	}
	return true, nil
}
