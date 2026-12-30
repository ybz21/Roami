package town

import (
	"context"
	"fmt"
	"sort"
	"time"
)

const (
	StarterCredits          = 300
	CreditsPerCommit        = 12
	DailyCommitCreditCap    = 240
	CreditsPerTodoClear     = 30
	CreditsPerDialogue      = 6
	DailyDialogueCreditCap  = 120
	ComputePerDialogue      = CreditsPerDialogue
	DailyComputeCap         = DailyDialogueCreditCap
	ReputationPerMergedPR   = 15
	CreditsPerMergedPR      = 40
	ReputationPerReviewedPR = 4
	CreditsPerReviewedPR    = 15
	DailyPRCreditCap        = 120
	SettledDaysRetention    = 60
)

// DayQuota tracks settled credits/reputation and deduplication keys for one local calendar day.
type DayQuota struct {
	CommitCredits   int      `json:"commitCredits"`
	SettledCommits  []string `json:"settledCommits,omitempty"`
	TodoCleared     bool     `json:"todoCleared,omitempty"`
	DialogueCount   int      `json:"dialogueCount,omitempty"`
	DialogueCredits int      `json:"dialogueCredits,omitempty"`
	ComputeEarned   int      `json:"computeEarned"`
	PRCredits       int      `json:"prCredits,omitempty"`
	SettledPRs      []string `json:"settledPrs,omitempty"`
}

// SettleEvent describes one newly settled reward for frontend floating-text replay.
type SettleEvent struct {
	Kind       string `json:"kind"` // "commit" | "todo_clear" | "ai_dialogue" | "pr_merged" | "pr_reviewed"
	Day        string `json:"day"`
	Credits    int    `json:"credits,omitempty"`
	Compute    int    `json:"compute,omitempty"`
	Reputation int    `json:"reputation,omitempty"`
	Count      int    `json:"count,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

// SettleResult is returned by POST /api/town/settle.
type SettleResult struct {
	Version         int64         `json:"version"`
	BaselineDay     string        `json:"baselineDay"`
	CreditsAdded    int           `json:"creditsAdded"`
	ComputeAdded    int           `json:"computeAdded"`
	ReputationAdded int           `json:"reputationAdded,omitempty"`
	Events          []SettleEvent `json:"events"`
	Degraded        []string      `json:"degraded,omitempty"`
	Balance         TownBalance   `json:"balance"`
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
		// 1. Commits: only non-merge commits on/after baselineDay, deduplicated by OID, capped at 240/day.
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
				if c.IsMerge || c.OID == "" || c.At < baselineStartUnix || seenOID[c.OID] {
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

		// 3. AI dialogue credits: incremental per day from max(baselineDay, cutoffDay) to today, capped at 120/day.
		// Legacy ComputeEarned is included in the daily cap check so migrating saves cannot double-dip.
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
						remaining := DailyDialogueCreditCap - (q.DialogueCredits + q.ComputeEarned)
						if remaining > 0 {
							grant := delta * CreditsPerDialogue
							if grant > remaining {
								grant = remaining
							}
							q.DialogueCredits += grant
							res.CreditsAdded += grant
							res.Events = append(res.Events, SettleEvent{
								Kind:    "ai_dialogue",
								Day:     day,
								Credits: grant,
								Count:   delta,
							})
						}
						state.SettledDays[day] = q
					}
				}
			}
		}

		// 4. GitHub PR reputation & credits: merged (+15 rep, +40 credits) & reviewed (+4 rep, +15 credits),
		// strictly on/after baselineDay, daily PR credit cap 120, reputation monotonic and uncapped.
		prs, err := src.PRsSince(ctx, baselineStartUnix)
		if err != nil {
			res.Degraded = append(res.Degraded, "prs")
		} else {
			seenPR := make(map[string]bool)
			for _, q := range state.SettledDays {
				for _, key := range q.SettledPRs {
					seenPR[key] = true
				}
			}
			sortedPRs := make([]PRFact, len(prs))
			copy(sortedPRs, prs)
			sort.Slice(sortedPRs, func(i, j int) bool {
				if sortedPRs[i].At != sortedPRs[j].At {
					return sortedPRs[i].At < sortedPRs[j].At
				}
				if sortedPRs[i].Repo != sortedPRs[j].Repo {
					return sortedPRs[i].Repo < sortedPRs[j].Repo
				}
				if sortedPRs[i].Number != sortedPRs[j].Number {
					return sortedPRs[i].Number < sortedPRs[j].Number
				}
				return sortedPRs[i].Action < sortedPRs[j].Action
			})
			for _, p := range sortedPRs {
				var kind string
				var repReward, creditReward int
				switch p.Action {
				case "merged":
					kind = "pr_merged"
					repReward = ReputationPerMergedPR
					creditReward = CreditsPerMergedPR
				case "reviewed":
					kind = "pr_reviewed"
					repReward = ReputationPerReviewedPR
					creditReward = CreditsPerReviewedPR
				default:
					continue
				}
				if p.Repo == "" || p.Number <= 0 || p.At < baselineStartUnix {
					continue
				}
				key := fmt.Sprintf("%s#%d:%s", p.Repo, p.Number, p.Action)
				if seenPR[key] {
					continue
				}
				day := time.Unix(p.At, 0).In(time.Local).Format("2006-01-02")
				if day < state.BaselineDay || day < cutoffDay || day > today {
					continue
				}
				q := state.SettledDays[day]
				q.SettledPRs = append(q.SettledPRs, key)
				seenPR[key] = true
				changed = true

				creditGrant := 0
				remaining := DailyPRCreditCap - q.PRCredits
				if remaining > 0 {
					creditGrant = creditReward
					if creditGrant > remaining {
						creditGrant = remaining
					}
					q.PRCredits += creditGrant
					res.CreditsAdded += creditGrant
				}
				res.ReputationAdded += repReward
				res.Events = append(res.Events, SettleEvent{
					Kind:       kind,
					Day:        day,
					Credits:    creditGrant,
					Reputation: repReward,
					Count:      1,
					Detail:     fmt.Sprintf("%s#%d", p.Repo, p.Number),
				})
				state.SettledDays[day] = q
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
	if res.ReputationAdded > 0 {
		state.Balance.Reputation += res.ReputationAdded
	}
	res.Balance = state.Balance
	return res, changed
}
