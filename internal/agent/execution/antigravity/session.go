package antigravity

import (
	"context"
)

// Host provides workspace locking and execution directory resolution for reconciliation.
type Host interface {
	LockWorkspaceWriter(ctx context.Context, directory string) (string, func(), error)
	Directory(key string) (string, error)
}

type Session struct {
	Host             Host
	HomeDir, DataDir string
}
