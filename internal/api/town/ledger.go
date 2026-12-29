package town

import (
	"context"
	"sort"
	"time"
)

const (
	StarterCredits       = 300
	CreditsPerCommit     = 12
	DailyCommitCreditCap = 240
	CreditsPerTodoClear  = 30
	ComputePerDialogue   = 6
	DailyComputeCap      = 120
	SettledDaysRetention = 60
)

// DayQuota tracks settled credits/compute and deduplication keys for one local calendar day.
type DayQuota struct {
	CommitCredits  int      `json:"commitCredits"`
	SettledCommits []string `json:"settledCommits,omitempty"`
	TodoCleared    bool     `json:"todoCleared,omitempty"`
	DialogueCount  int      `json:"dialogueCount,omitempty"`
	ComputeEarned  int      `json:"computeEarned"`
}

// SettleEvent describes one newly settled reward for frontend floating-text replay.
type SettleEvent struct {
	Kind    string `json:"kind"` // "commit" | "todo_clear" | "ai_dialogue"
	Day     string `json:"day"`
	Credits int    `json:"credits,omitempty"`
	Compute int    `json:"compute,omitempty"`
	Count   int    `json:"count,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// SettleResult is returned by POST /api/town/settle.
type SettleResult struct {
	Version      int64         `json:"version"`
	BaselineDay  string        `json:"baselineDay"`
	CreditsAdded int           `json:"creditsAdded"`
	ComputeAdded int           `json:"computeAdded"`
	Events       []SettleEvent `json:"events"`
	Degraded     []string      `json:"degraded,omitempty"`
	Balance      TownBalance   `json:"balance"`
}

// SettleState applies incremental idempotent settlement from src into state using time.Local.
// Returns the settlement summary and whether state was modified.
func SettleState(ctx context.Context, state *TownState, src ActivitySource, now time.Time) (SettleResult, bool) {
	localNow := now.In(time.Local)
	today := localNow.Format("2006-01-02")
	cutoffDay := localNow.AddDate(0, 0, -(SettledDaysRetention - 1)).Format("2006-01-02")

	changed := false
	if state.SettledDays == nil {
		state.SettledDays = map[string]DayQuota{}
	}
	if state.BaselineDay == "" {
		state.BaselineDay = today
		changed = true
	}

	baselineTime, err := time.ParseInLocation("2006-01-02", state.BaselineDay, time.Local)
	if err != nil {
		baselineTime = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.Local)
		state.BaselineDay = today
		changed = true
	}
	baselineStartUnix := baselineTime.Unix()

	res := SettleResult{
		BaselineDay: state.BaselineDay,
		Events:      []SettleEvent{},
	}

	if src != nil {
		// 1. Commits: only commits on/after baselineDay, deduplicated by OID, capped at 240/day.
		commits, err := src.CommitsSince(ctx, baselineStartUnix)
		if err != nil {
			res.Degraded = append(res.Degraded, "commits")
		} else {
			seenOID := make(map[string]bool)
			for _, q := range state.SettledDays {
				for _, oid := range q.SettledCommits {
					seenOID[oid] = true
				}
			}
			// Sort deterministically by timestamp then OID so daily caps are applied consistently.
			sorted := make([]CommitFact, len(commits))
			copy(sorted, commits)
			sort.Slice(sorted, func(i, j int) bool {
				if sorted[i].At != sorted[j].At {
					return sorted[i].At < sorted[j].At
				}
				return sorted[i].OID < sorted[j].OID
			})
			for _, c := range sorted {
				if c.OID == "" || c.At < baselineStartUnix || seenOID[c.OID] {
					continue
				}
				day := time.Unix(c.At, 0).In(time.Local).Format("2006-01-02")
				if day < state.BaselineDay || day < cutoffDay || day > today {
					continue
				}
				q := state.SettledDays[day]
				q.SettledCommits = append(q.SettledCommits, c.OID)
				seenOID[c.OID] = true
				changed = true

				remaining := DailyCommitCreditCap - q.CommitCredits
				if remaining > 0 {
					grant := CreditsPerCommit
					if grant > remaining {
						grant = remaining
					}
					q.CommitCredits += grant
					res.CreditsAdded += grant
					res.Events = append(res.Events, SettleEvent{
						Kind:    "commit",
						Day:     day,
						Credits: grant,
						Count:   1,
						Detail:  c.OID,
					})
				}
				state.SettledDays[day] = q
			}
		}

		// 2. Daily todos cleared: today only (no retroactive awards, empty todo list awards 0).
		if today >= state.BaselineDay {
			cleared, count, err := src.DailyTodosCleared(today)
			if err != nil {
				res.Degraded = append(res.Degraded, "todos")
			} else if cleared && count >= 1 {
				q := state.SettledDays[today]
				if !q.TodoCleared {
					q.TodoCleared = true
					state.SettledDays[today] = q
					res.CreditsAdded += CreditsPerTodoClear
					res.Events = append(res.Events, SettleEvent{
						Kind:    "todo_clear",
						Day:     today,
						Credits: CreditsPerTodoClear,
						Count:   count,
					})
					changed = true
				}
			}
		}

		// 3. AI dialogue compute: incremental per day from max(baselineDay, cutoffDay) to today, capped at 120/day.
		startDay := state.BaselineDay
		if cutoffDay > startDay {
			startDay = cutoffDay
		}
		if startDay <= today {
			startTime, parseErr := time.ParseInLocation("2006-01-02", startDay, time.Local)
			if parseErr == nil {
				todayDate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.Local)
				for d := startTime; !d.After(todayDate); d = d.AddDate(0, 0, 1) {
					day := d.Format("2006-01-02")
					count, err := src.AIDialogueCount(day)
					if err != nil {
						res.Degraded = append(res.Degraded, "ai")
						break
					}
					q := state.SettledDays[day]
					if count > q.DialogueCount {
						delta := count - q.DialogueCount
						q.DialogueCount = count
						changed = true
						remaining := DailyComputeCap - q.ComputeEarned
						if remaining > 0 {
							grant := delta * ComputePerDialogue
							if grant > remaining {
								grant = remaining
							}
							q.ComputeEarned += grant
							res.ComputeAdded += grant
							res.Events = append(res.Events, SettleEvent{
								Kind:    "ai_dialogue",
								Day:     day,
								Compute: grant,
								Count:   delta,
							})
						}
						state.SettledDays[day] = q
					}
				}
			}
		}
	}

	// Prune SettledDays older than the 60-day retention window.
	for day := range state.SettledDays {
		if day < cutoffDay {
			delete(state.SettledDays, day)
			changed = true
		}
	}

	if res.CreditsAdded > 0 {
		state.Balance.Credits += res.CreditsAdded
	}
	if res.ComputeAdded > 0 {
		state.Balance.Compute += res.ComputeAdded
	}
	res.Balance = state.Balance
	return res, changed
}
