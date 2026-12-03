package process

import (
	"context"
	"errors"
	"time"
)

func InterruptionCode(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "EXECUTION_DEADLINE"
	}
	return "EXECUTION_INTERRUPTED"
}

func Context(ctx context.Context, deadline int64) (context.Context, context.CancelFunc) {
	if deadline == 0 {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, time.UnixMilli(deadline))
}
