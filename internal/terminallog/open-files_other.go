//go:build !linux && !darwin

package terminallog

import (
	"context"
	"errors"
	"os"
)

func openLogSessions(context.Context, string, map[string]os.FileInfo) (map[string]bool, error) {
	return nil, errors.New("cannot verify legacy terminal log writers on this platform")
}
