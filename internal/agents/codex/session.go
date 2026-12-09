package codex

import (
	"context"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// Host serializes receipt publication and routes cancellation through the execution fence.
type Host interface {
	LockWorkspaceWriter(ctx context.Context, directory string) (string, func(), error)
	Directory(key string) (string, error)
	LifecycleFile(binding record.SessionBinding) (string, error)
	PaneBinding(target string, pane bool) (record.SessionBinding, error)
	WriteExecutionReceipt(dir string, receipt any) error
	LaunchVerified(binding record.SessionBinding, hash string) bool
	SessionExecutionStatus(key string, status record.Status) (record.Status, error)
	CancelSession(key string, status record.Status) (record.Status, error)
}

type Session struct {
	Host             Host
	HomeDir, DataDir string
}
