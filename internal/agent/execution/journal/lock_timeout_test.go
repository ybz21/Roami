package journal

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestExecutionLockHonorsConfiguredBoundAndCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.lock")
	unlock, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	t.Setenv("ROAMI_EXECUTION_LOCK_TIMEOUT", "75ms")
	if _, err := Lock(path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock deadline: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	if _, err := LockContext(ctx, path); !errors.Is(err, context.Canceled) || time.Since(started) >= time.Second {
		t.Fatalf("lock cancellation: %v", err)
	}
}
