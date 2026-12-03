package agentexecution

import (
	"context"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/codex"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func (s Service) claude() claude.Session {
	return claude.Session{Host: providerHost{s}, HomeDir: s.Runtime.HomeDir, DataDir: s.Runtime.DataDir}
}

func (s Service) codex() codex.Session {
	return codex.Session{Host: providerHost{s}, HomeDir: s.Runtime.HomeDir, DataDir: s.Runtime.DataDir}
}

// providerHost keeps provider policy on the same terminal and persistence paths as the lifecycle.
type providerHost struct{ Service }

func (h providerHost) Directory(key string) (string, error) {
	return h.directory(key)
}

func (h providerHost) LifecycleFile(binding SessionBinding) (string, error) {
	return h.lifecycleFile(binding)
}

func (h providerHost) PaneBinding(target string, pane bool) (SessionBinding, error) {
	return h.paneBinding(target, pane)
}

func (h providerHost) WriteExecutionReceipt(dir string, receipt any) error {
	return h.writeExecutionReceipt(dir, receipt)
}

func (h providerHost) LockWorkspaceWriter(ctx context.Context, directory string) (string, func(), error) {
	return h.lockWorkspaceWriter(ctx, directory)
}

func (h providerHost) SessionExecutionMissing(binding SessionBinding) bool {
	return h.sessionExecutionMissing(binding)
}

func (h providerHost) PreparedContinuation(spec Spec, state record.Lifecycle) error {
	return h.preparedContinuation(spec, state)
}

func (h providerHost) PreparedModelSession(key string) (claude.PreparedModelSession, error) {
	prepared, err := h.PreparedSession(key)
	return claude.PreparedModelSession{
		Executor: prepared.Executor, ConfiguredModel: prepared.ConfiguredModel,
		CompletedKey: prepared.completedKey, Binding: prepared.Binding,
	}, err
}

func (h providerHost) CaptureExecutionPane(binding SessionBinding, styled, join bool) (string, error) {
	return h.captureExecutionPane(binding, styled, join)
}

func (h providerHost) ExecutionAttached(binding SessionBinding) (bool, error) {
	return h.executionAttached(binding)
}

func (h providerHost) SubmitExecutionPane(binding SessionBinding, text string, enter bool) error {
	return h.submitExecutionPane(binding, text, enter)
}

func (h providerHost) SendExecutionKeys(binding SessionBinding, keys ...string) error {
	return h.sendExecutionKeys(binding, keys...)
}

func (h providerHost) WithExclusivePaneInput(ctx context.Context, binding SessionBinding, run func(claude.Host) error) error {
	h.Runtime.Context = ctx
	return h.Runtime.WithExclusivePaneInput(binding.Name, binding.Pane, func(scoped runtime.Runtime) error {
		h.Runtime = scoped
		return run(h)
	})
}

func (h providerHost) LaunchVerified(binding SessionBinding, hash string) bool {
	if binding.NativeProcess != "" {
		return executionLaunchMarker(binding, hash)
	}
	marker, err := h.Runtime.TmuxOutput("display-message", "-p", "-t", binding.Pane, "#{ROAMI_AGENT_LAUNCH}")
	return err == nil && strings.TrimSpace(marker) == hash
}

func (h providerHost) SessionExecutionStatus(key string, status Status) (Status, error) {
	return h.sessionExecutionStatus(key, status)
}

func (h providerHost) CancelSession(key string, status Status) (Status, error) {
	return h.cancelSession(key, status)
}
