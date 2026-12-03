// Package filelock provides cross-platform advisory file locking (Flock on Unix, LockFileEx on Windows).
package filelock

import (
	"context"
	"errors"
	"os"
	"time"
)

// ErrWouldBlock is returned when a non-blocking lock cannot be acquired immediately.
var ErrWouldBlock = errors.New("file lock busy")

// Lock acquires a shared or exclusive lock on f, returning an idempotent unlock function.
func Lock(f *os.File, shared, nonblocking bool) (func() error, error) {
	return lockFile(f, shared, nonblocking)
}

// LockContext waits for a lock until ctx is cancelled.
func LockContext(ctx context.Context, f *os.File, shared bool) (func() error, error) {
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		unlock, err := Lock(f, shared, true)
		if !errors.Is(err, ErrWouldBlock) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}
