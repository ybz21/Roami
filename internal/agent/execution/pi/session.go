package pi

import (
	"context"
)

// Host provides workspace fencing and execution directory resolution without coupling to Service.
type Host interface {
	LockWorkspaceWriter(ctx context.Context, directory string) (string, func(), error)
	Directory(key string) (string, error)
}

type Session struct {
	Host             Host
	HomeDir, DataDir string
}
