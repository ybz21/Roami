package claude

import (
	"context"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// Host supplies the terminal, receipt, and workspace operations used by Claude reconciliation.
type Host interface {
	Directory(key string) (string, error)
	LifecycleFile(binding record.SessionBinding) (string, error)
	PaneBinding(target string, pane bool) (record.SessionBinding, error)
	WriteExecutionReceipt(dir string, receipt any) error
	LockWorkspaceWriter(ctx context.Context, directory string) (string, func(), error)
	SessionExecutionMissing(binding record.SessionBinding) bool
	PreparedContinuation(spec record.Spec, state record.Lifecycle) error
	PreparedModelSession(key string) (PreparedModelSession, error)
	CaptureExecutionPane(binding record.SessionBinding, styled, join bool) (string, error)
	ExecutionAttached(binding record.SessionBinding) (bool, error)
	SubmitExecutionPane(binding record.SessionBinding, text string, enter bool) error
	SendExecutionKeys(binding record.SessionBinding, keys ...string) error
	WithExclusivePaneInput(ctx context.Context, binding record.SessionBinding, run func(Host) error) error
}

type Session struct {
	Host             Host
	HomeDir, DataDir string
}

type PreparedModelSession struct {
	Executor, ConfiguredModel, CompletedKey string
	Binding                                 record.SessionBinding
}
