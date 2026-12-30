package town

import (
	"context"
	"fmt"
	"sort"
	"time"
)

const (
	StarterCredits              = 300
	CreditsPerCommit            = 12
	CreditsPerCommitTapered     = 5
	DailyCommitFullRateCap      = 240
	DailyCommitCreditCap        = 1200
	CreditsPerTodoClear         = 30
	CreditsPerDialogue          = 6
	CreditsPerDialogueTapered   = 3
	DailyDialogueFullRateCap    = 240
	DailyDialogueCreditCap      = 600
	ComputePerDialogue          = CreditsPerDialogue
	DailyComputeCap             = DailyDialogueCreditCap
	ReputationPerMergedPR       = 15
	CreditsPerMergedPR          = 40
	CreditsPerMergedPRTapered   = 15
	ReputationPerReviewedPR     = 4
	CreditsPerReviewedPR        = 15
	CreditsPerReviewedPRTapered = 6
	DailyPRFullRateCap          = 240
	DailyPRCreditCap            = 800
	SettledDaysRetention        = 60
)

// taperedUnitGrant grants fullRate while earned < fullRateCap, then tapers to taperedRate up to dailyCap.
func taperedUnitGrant(earned, fullRateCap, dailyCap, fullRate, taperedRate int) int {
	remaining := dailyCap - earned
	if remaining <= 0 {
		return 0
	}
	grant := fullRate
	if earned >= fullRateCap {
		grant = taperedRate
	}
	if grant > remaining {
		grant = remaining
	}
	return grant
}

// taperedBatchGrant is equivalent to applying taperedUnitGrant count times sequentially.
func taperedBatchGrant(earned, count, fullRateCap, dailyCap, fullRate, taperedRate int) int {
	if count <= 0 || earned >= dailyCap {
		return 0
	}
	grant := 0
	if earned < fullRateCap && fullRate > 0 {
		fullUnits := (fullRateCap - earned + fullRate - 1) / fullRate
		if fullUnits > count {
			fullUnits = count
		}
		add := fullUnits * fullRate
		if earned+add > dailyCap {
			return dailyCap - earned
		}
		grant += add
		earned += add
		count -= fullUnits
	}
	if count > 0 && earned < dailyCap && taperedRate > 0 {
		add := count * taperedRate
		if remaining := dailyCap - earned; add > remaining {
			add = remaining
		}
		grant += add
	}
	return grant
}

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
		// 1. Commits: only non-merge commits on/after baselineDay, deduplicated by OID,
		// full 12/commit up to 240, then tapered 5/commit up to 1200/day.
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

				if grant := taperedUnitGrant(q.CommitCredits, DailyCommitFullRateCap, DailyCommitCreditCap, CreditsPerCommit, CreditsPerCommitTapered); grant > 0 {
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

		// 3. AI dialogue credits: incremental per day from max(baselineDay, cutoffDay) to today,
		// full 6/dialogue up to 240, then tapered 3/dialogue up to 600/day.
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
						earned := q.DialogueCredits + q.ComputeEarned
						if grant := taperedBatchGrant(earned, delta, DailyDialogueFullRateCap, DailyDialogueCreditCap, CreditsPerDialogue, CreditsPerDialogueTapered); grant > 0 {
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

		// 4. GitHub PR reputation & credits: merged (+15 rep, +40/+15 credits) & reviewed (+4 rep, +15/+6 credits),
		// strictly on/after baselineDay, full rate up to 240 then tapered up to 800/day; reputation uncapped.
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
				var repReward, creditFull, creditTapered int
				switch p.Action {
				case "merged":
					kind = "pr_merged"
					repReward = ReputationPerMergedPR
					creditFull = CreditsPerMergedPR
					creditTapered = CreditsPerMergedPRTapered
				case "reviewed":
					kind = "pr_reviewed"
					repReward = ReputationPerReviewedPR
					creditFull = CreditsPerReviewedPR
					creditTapered = CreditsPerReviewedPRTapered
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

				creditGrant := taperedUnitGrant(q.PRCredits, DailyPRFullRateCap, DailyPRCreditCap, creditFull, creditTapered)
				if creditGrant > 0 {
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
