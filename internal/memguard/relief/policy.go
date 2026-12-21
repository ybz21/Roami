// Package memrelief schedules bounded recovery before memory pauses.
package memrelief

import (
	"slices"
	"strings"
	"time"
)

const (
	ReclaimCooldown              = time.Minute
	CompactCooldown              = 10 * time.Minute
	IdleReclaimMinIdle           = 15 * time.Minute
	IdleReclaimMinBytes          = 200 << 20
	DetachedLargeReclaimMinBytes = 384 << 20
	IdleReclaimCooldown          = 5 * time.Minute
	IdleCompactMinIdle           = 15 * time.Minute
	IdleCompactMinBytes          = 200 << 20
	IdleCompactCooldown          = 30 * time.Minute
)

type State struct {
	ReclaimAt     int64  `json:"reclaimAt,omitempty"`
	ReclaimStatus string `json:"reclaimStatus,omitempty"`
	Reclaimed     int64  `json:"reclaimed,omitempty"`
	SwapDelta     int64  `json:"swapDelta,omitempty"`
	CompactAt     int64  `json:"compactAt,omitempty"`
	CompactStatus string `json:"compactStatus,omitempty"`
}

type Sample struct {
	Name           string
	Current, Limit int64
	Attached       int
	Idle           time.Duration
	Paused, Grace  bool
	State          State
}

func Warning(s Sample) bool { return s.Limit > 0 && float64(s.Current)/float64(s.Limit) >= .60 }

// One target per observation bounds latency regardless of the session count.
func Target(samples []Sample, pressure bool, now time.Time) string {
	var best *Sample
	for i := range samples {
		s := &samples[i]
		if s.Paused || s.Grace || s.Current < 128<<20 || (!Warning(*s) && !(pressure && s.Current >= 512<<20)) || now.Unix()-s.State.ReclaimAt < int64(ReclaimCooldown/time.Second) {
			continue
		}
		if best == nil || s.Current > best.Current {
			best = s
		}
	}
	if best == nil {
		return ""
	}
	return best.Name
}

// IdleReclaimTargets selects detached sessions for gentle zram reclaim:
//   - idle >= 15m and current > 200 MiB, OR
//   - detached large sessions (>= 384 MiB) even if TUI redraws keep Idle near 0
//     (kernel memory.reclaim only targets cold LRU pages and never exits the process).
func IdleReclaimTargets(samples []Sample, swapFree int64, now time.Time, limit int) []string {
	if limit <= 0 || swapFree <= 0 {
		return nil
	}
	candidates := make([]Sample, 0, len(samples))
	for _, s := range samples {
		if s.Paused || s.Grace || s.Attached > 0 {
			continue
		}
		idleEligible := s.Idle >= IdleReclaimMinIdle && s.Current > IdleReclaimMinBytes
		largeDetachedEligible := s.Current >= DetachedLargeReclaimMinBytes
		if !idleEligible && !largeDetachedEligible {
			continue
		}
		if now.Unix()-s.State.ReclaimAt < int64(IdleReclaimCooldown/time.Second) {
			continue
		}
		candidates = append(candidates, s)
	}
	sortByCurrentDesc(candidates)
	out := make([]string, 0, min(limit, len(candidates)))
	remainingSwap := swapFree
	for _, s := range candidates {
		if len(out) >= limit {
			break
		}
		n := Bytes(s.Current, remainingSwap)
		if n == 0 {
			continue
		}
		out = append(out, s.Name)
		remainingSwap -= n
	}
	return out
}

// IdleCompactTargets ranks detached, idle sessions eligible for automatic /compact.
func IdleCompactTargets(samples []Sample, now time.Time) []string {
	candidates := make([]Sample, 0, len(samples))
	for _, s := range samples {
		if s.Paused || s.Grace || s.Attached > 0 || s.Idle < IdleCompactMinIdle || s.Current <= IdleCompactMinBytes {
			continue
		}
		if now.Unix()-s.State.CompactAt < int64(IdleCompactCooldown/time.Second) {
			continue
		}
		candidates = append(candidates, s)
	}
	sortByCurrentDesc(candidates)
	out := make([]string, len(candidates))
	for i, s := range candidates {
		out[i] = s.Name
	}
	return out
}

func sortByCurrentDesc(samples []Sample) {
	slices.SortFunc(samples, func(a, b Sample) int {
		if a.Current != b.Current {
			if a.Current > b.Current {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
}

func Bytes(current, swapFree int64) int64 {
	n := current / 8
	if n > 128<<20 {
		n = 128 << 20
	}
	if n > swapFree/2 {
		n = swapFree / 2
	}
	if n < 16<<20 {
		return 0
	}
	return n
}

// Only an empty input at the cursor in a supported foreground TUI is eligible.
func EmptyPrompt(kind, screen string, cursorY int) bool {
	if kind != "codex" && kind != "claude" {
		return false
	}
	return emptyPrompt(kind, screen, cursorY)
}
