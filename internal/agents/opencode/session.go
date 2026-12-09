package opencode

import "context"

// Host exposes the execution service operations needed by OpenCode reconciliation.
type Host interface {
	Directory(key string) (string, error)
	LockWorkspaceWriter(ctx context.Context, directory string) (string, func(), error)
}

type Session struct {
	Host    Host
	HomeDir string
	DataDir string
}
