package swarm

import (
	"fmt"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/cron"
)

const maxCronPreviewLookahead = 20

// EvaluateNextCronRunMS validates a 5-field cron expression and optional IANA timezone
// via internal/cron.Preview and returns the next trigger timestamp in Unix milliseconds.
func EvaluateNextCronRunMS(schedule, timezone string, from time.Time) (int64, error) {
	expr := strings.TrimSpace(schedule)
	tz := strings.TrimSpace(timezone)
	if expr == "" {
		return 0, fmt.Errorf("%w: cron schedule is required", ErrInvalid)
	}

	preview, err := cron.Preview(expr, tz, 1)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if len(preview.NextRuns) == 0 {
		return 0, fmt.Errorf("%w: cron schedule %q has no upcoming run", ErrInvalid, expr)
	}

	fromMS := from.UnixMilli()
	firstMS := preview.NextRuns[0] * 1000
	if from.IsZero() || firstMS > fromMS {
		return firstMS, nil
	}

	// Support deterministic tests where an injected clock advances ahead of wall time.
	extended, err := cron.Preview(expr, tz, maxCronPreviewLookahead)
	if err == nil {
		for _, sec := range extended.NextRuns {
			if ms := sec * 1000; ms > fromMS {
				return ms, nil
			}
		}
	}
	// Fallback when a synthetic test clock is far ahead of wall time: step by preview cadence.
	if len(extended.NextRuns) >= 2 {
		stepMS := (extended.NextRuns[1] - extended.NextRuns[0]) * 1000
		if stepMS > 0 {
			lastMS := extended.NextRuns[len(extended.NextRuns)-1] * 1000
			steps := ((fromMS - lastMS) / stepMS) + 1
			return lastMS + steps*stepMS, nil
		}
	}
	return firstMS, nil
}

// ResolveCronTrigger validates periodic or one-shot cron trigger inputs and computes
// normalized (schedule, timezone, runAtMS, nextRunMS).
func ResolveCronTrigger(schedule, timezone string, afterSeconds, runAtMS int64, now time.Time) (string, string, int64, int64, error) {
	expr := strings.TrimSpace(schedule)
	tz := strings.TrimSpace(timezone)
	if now.IsZero() {
		now = time.Now()
	}

	modes := 0
	if expr != "" {
		modes++
	}
	if afterSeconds > 0 {
		modes++
	}
	if runAtMS > 0 {
		modes++
	}
	if afterSeconds < 0 || runAtMS < 0 {
		return "", "", 0, 0, fmt.Errorf("%w: delay or runAtMs cannot be negative", ErrInvalid)
	}
	if modes == 0 {
		return "", "", 0, 0, fmt.Errorf("%w: specify schedule, afterSeconds, or runAtMs", ErrInvalid)
	}
	if modes > 1 {
		return "", "", 0, 0, fmt.Errorf("%w: schedule, afterSeconds, and runAtMs are mutually exclusive", ErrInvalid)
	}

	if expr != "" {
		nextMS, err := EvaluateNextCronRunMS(expr, tz, now)
		if err != nil {
			return "", "", 0, 0, err
		}
		return expr, tz, 0, nextMS, nil
	}

	targetMS := runAtMS
	if afterSeconds > 0 {
		targetMS = now.UnixMilli() + afterSeconds*1000
	}
	return "", tz, targetMS, targetMS, nil
}

func isOneShotCron(job CronJob) bool {
	return job.RunAtMS > 0 || strings.TrimSpace(job.Schedule) == ""
}
