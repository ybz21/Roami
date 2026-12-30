package town

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type fakeActivitySource struct {
	commits    []CommitFact
	commitsErr error
	prs        []PRFact
	prsErr     error
	todoClear  map[string]struct {
		cleared bool
		count   int
	}
	todoErr  error
	aiCounts map[string]int
	aiErr    error
}

func (f *fakeActivitySource) CommitsSince(_ context.Context, _ int64) ([]CommitFact, error) {
	if f.commitsErr != nil {
		return nil, f.commitsErr
	}
	return f.commits, nil
}

func (f *fakeActivitySource) PRsSince(_ context.Context, _ int64) ([]PRFact, error) {
	if f.prsErr != nil {
		return nil, f.prsErr
	}
	return f.prs, nil
}

func (f *fakeActivitySource) DailyTodosCleared(day string) (bool, int, error) {
	if f.todoErr != nil {
		return false, 0, f.todoErr
	}
	entry := f.todoClear[day]
	return entry.cleared, entry.count, nil
}

func (f *fakeActivitySource) AIDialogueCount(day string) (int, error) {
	if f.aiErr != nil {
		return 0, f.aiErr
	}
	return f.aiCounts[day], nil
}

func TestLedgerBaselineBlocksHistoricalCommitsAndCapsDailyIncome(t *testing.T) {
	now := time.Date(2026, 12, 29, 14, 30, 0, 0, time.Local)
	today := now.Format("2006-01-02")

	store := NewStore(t.TempDir())
	store.now = func() time.Time { return now }

	// Seed 50 historical commits (1..370 days old) + 25 commits today:
	// first 20 at full 12/commit (= 240) + next 5 tapered at 5/commit (= 25) => 265 credits.
	commits := make([]CommitFact, 0, 75)
	for i := 1; i <= 50; i++ {
		commits = append(commits, CommitFact{
			OID: fmt.Sprintf("old-%03d", i),
			At:  now.AddDate(0, 0, -i*7).Unix(),
		})
	}
	for i := 1; i <= 25; i++ {
		commits = append(commits, CommitFact{
			OID: fmt.Sprintf("new-%03d", i),
			At:  now.Add(-time.Duration(i) * time.Minute).Unix(),
		})
	}

	src := &fakeActivitySource{
		commits: commits,
		todoClear: map[string]struct {
			cleared bool
			count   int
		}{
			today: {cleared: true, count: 0}, // Empty todo list must NOT award credits.
		},
		aiCounts: map[string]int{
			today: 50, // first 40 * 6 = 240, next 10 * 3 = 30 => 270 credits.
		},
	}

	res, err := store.Settle(context.Background(), src)
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if res.BaselineDay != today {
		t.Fatalf("baselineDay = %s, want %s", res.BaselineDay, today)
	}
	wantCommitCredits := DailyCommitFullRateCap + 5*CreditsPerCommitTapered        // 240 + 25 = 265
	wantDialogueCredits := DailyDialogueFullRateCap + 10*CreditsPerDialogueTapered // 240 + 30 = 270
	wantCredits := wantCommitCredits + wantDialogueCredits
	if res.CreditsAdded != wantCredits {
		t.Fatalf("creditsAdded = %d, want %d (tapered commit + dialogue credits, no historical, no empty todo)", res.CreditsAdded, wantCredits)
	}
	if res.ComputeAdded != 0 {
		t.Fatalf("computeAdded = %d, want 0 (AI dialogues settle into credits)", res.ComputeAdded)
	}
	if res.Balance.Credits != StarterCredits+wantCredits || res.Balance.Compute != 0 {
		t.Fatalf("balance = %+v, want credits=%d compute=0", res.Balance, StarterCredits+wantCredits)
	}
	var dialogueEv *SettleEvent
	for i := range res.Events {
		if res.Events[i].Kind == "ai_dialogue" {
			dialogueEv = &res.Events[i]
			break
		}
	}
	if dialogueEv == nil || dialogueEv.Credits != wantDialogueCredits || dialogueEv.Compute != 0 {
		t.Fatalf("ai_dialogue event = %+v, want credits=%d compute=0", dialogueEv, wantDialogueCredits)
	}

	// Re-settling the exact same data must be strictly idempotent (0 added).
	res2, err := store.Settle(context.Background(), src)
	if err != nil {
		t.Fatalf("Settle #2: %v", err)
	}
	if res2.CreditsAdded != 0 || res2.ComputeAdded != 0 || len(res2.Events) != 0 {
		t.Fatalf("re-settle not idempotent: %+v", res2)
	}

	// Completing >= 1 todo today awards +30 once.
	src.todoClear[today] = struct {
		cleared bool
		count   int
	}{cleared: true, count: 3}
	res3, err := store.Settle(context.Background(), src)
	if err != nil {
		t.Fatalf("Settle #3: %v", err)
	}
	if res3.CreditsAdded != CreditsPerTodoClear {
		t.Fatalf("todo clear creditsAdded = %d, want %d", res3.CreditsAdded, CreditsPerTodoClear)
	}

	// Re-settling todo clear awards 0.
	res4, err := store.Settle(context.Background(), src)
	if err != nil {
		t.Fatalf("Settle #4: %v", err)
	}
	if res4.CreditsAdded != 0 {
		t.Fatalf("duplicate todo clear awarded %d", res4.CreditsAdded)
	}
}

func TestLedgerDegradesGracefullyAndPrunes60Days(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.Local)
	today := now.Format("2006-01-02")
	oldDay := now.AddDate(0, 0, -65).Format("2006-01-02")
	keepDay := now.AddDate(0, 0, -59).Format("2006-01-02")

	state := TownState{
		BaselineDay: keepDay,
		Balance:     TownBalance{Credits: StarterCredits},
		SettledDays: map[string]DayQuota{
			oldDay:  {CommitCredits: 12},
			keepDay: {CommitCredits: 12},
		},
	}

	src := &fakeActivitySource{
		commitsErr: errors.New("git db locked"),
		todoClear: map[string]struct {
			cleared bool
			count   int
		}{
			today: {cleared: true, count: 1},
		},
		aiErr: errors.New("ai log unreadable"),
	}

	res, changed := SettleState(context.Background(), &state, src, now)
	if !changed {
		t.Fatalf("expected state change")
	}
	if res.CreditsAdded != CreditsPerTodoClear {
		t.Fatalf("expected todos to still settle despite commits/ai errors, got %d", res.CreditsAdded)
	}
	if len(res.Degraded) != 2 {
		t.Fatalf("expected 2 degraded sources, got %v", res.Degraded)
	}
	if _, exists := state.SettledDays[oldDay]; exists {
		t.Fatalf("expected day older than 60 days (%s) to be pruned", oldDay)
	}
	if _, exists := state.SettledDays[keepDay]; !exists {
		t.Fatalf("expected day within 60 days (%s) to be retained", keepDay)
	}
}

func TestLedgerFiltersMergeCommitsAndSettlesPRReputationWithBaselineAndCap(t *testing.T) {
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.Local)
	store := NewStore(t.TempDir())
	store.now = func() time.Time { return now }

	src := &fakeActivitySource{
		commits: []CommitFact{
			{OID: "normal-1", At: now.Add(-10 * time.Minute).Unix(), IsMerge: false},
			{OID: "merge-1", At: now.Add(-5 * time.Minute).Unix(), IsMerge: true},
		},
		prs: []PRFact{
			// Historical PRs before baselineDay must be ignored.
			{Repo: "org/repo", Number: 1, Action: "merged", At: now.AddDate(0, 0, -3).Unix()},
			{Repo: "org/repo", Number: 2, Action: "reviewed", At: now.AddDate(0, 0, -1).Unix()},
			// Authored PR awards 0.
			{Repo: "org/repo", Number: 10, Action: "authored", At: now.Add(-40 * time.Minute).Unix()},
			// 6 merged PRs (6 * 40 = 240 hitting full-rate tier, 6 * 15 = 90 rep)
			// + 1 merged PR (tapered +15 credits, +15 rep)
			// + 2 reviewed PRs (tapered 2 * 6 = +12 credits, 2 * 4 = 8 rep).
			{Repo: "org/repo", Number: 10, Action: "merged", At: now.Add(-45 * time.Minute).Unix()},
			{Repo: "org/repo", Number: 11, Action: "merged", At: now.Add(-40 * time.Minute).Unix()},
			{Repo: "org/repo", Number: 12, Action: "merged", At: now.Add(-35 * time.Minute).Unix()},
			{Repo: "org/repo", Number: 13, Action: "merged", At: now.Add(-30 * time.Minute).Unix()},
			{Repo: "org/repo", Number: 14, Action: "merged", At: now.Add(-25 * time.Minute).Unix()},
			{Repo: "org/repo", Number: 15, Action: "merged", At: now.Add(-20 * time.Minute).Unix()},
			{Repo: "org/repo", Number: 16, Action: "merged", At: now.Add(-15 * time.Minute).Unix()},
			{Repo: "org/repo", Number: 17, Action: "reviewed", At: now.Add(-10 * time.Minute).Unix()},
			{Repo: "org/repo", Number: 18, Action: "reviewed", At: now.Add(-5 * time.Minute).Unix()},
		},
	}

	res, err := store.Settle(context.Background(), src)
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	wantPRCredits := DailyPRFullRateCap + CreditsPerMergedPRTapered + 2*CreditsPerReviewedPRTapered // 240 + 15 + 12 = 267
	wantCredits := CreditsPerCommit + wantPRCredits                                                 // 12 (merge skipped) + 267
	wantRep := 7*ReputationPerMergedPR + 2*ReputationPerReviewedPR                                  // 105 + 8 = 113
	if res.CreditsAdded != wantCredits {
		t.Fatalf("CreditsAdded = %d, want %d", res.CreditsAdded, wantCredits)
	}
	if res.ReputationAdded != wantRep {
		t.Fatalf("ReputationAdded = %d, want %d", res.ReputationAdded, wantRep)
	}
	if res.Balance.Reputation != wantRep {
		t.Fatalf("Balance.Reputation = %d, want %d", res.Balance.Reputation, wantRep)
	}

	// Re-settling must be idempotent.
	res2, err := store.Settle(context.Background(), src)
	if err != nil {
		t.Fatalf("Settle #2: %v", err)
	}
	if res2.CreditsAdded != 0 || res2.ReputationAdded != 0 || len(res2.Events) != 0 {
		t.Fatalf("re-settle not idempotent: %+v", res2)
	}

	// Verify Undo never rolls back settled reputation.
	st, _ := store.Snapshot()
	x, z := findFreeStarterTile(t, st, store.World())
	v := st.Version
	stAfterBuy, _, err := store.Buy(BuyRequest{
		OperationID: "op-rep-undo",
		Version:     &v,
		ModelID:     "residencial/casa_simples",
		X:           x,
		Z:           z,
	})
	if err != nil {
		t.Fatalf("Buy: %v", err)
	}
	src.prs = append(src.prs, PRFact{Repo: "org/repo", Number: 19, Action: "reviewed", At: now.Add(-1 * time.Minute).Unix()})
	if _, err := store.Settle(context.Background(), src); err != nil {
		t.Fatalf("Settle after buy: %v", err)
	}
	stAfterUndo, err := store.Undo(nil)
	if err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if stAfterUndo.Balance.Reputation != stAfterBuy.Balance.Reputation+ReputationPerReviewedPR {
		t.Fatalf("Undo rolled back reputation: got %d, want %d", stAfterUndo.Balance.Reputation, stAfterBuy.Balance.Reputation+ReputationPerReviewedPR)
	}
}

func TestLedgerLegacyComputeEarnedRespectsDialogueDailyCap(t *testing.T) {
	now := time.Date(2026, 12, 29, 16, 0, 0, 0, time.Local)
	today := now.Format("2006-01-02")

	// Simulate an existing save that already earned 90 legacy computeEarned from 15 dialogues today.
	state := TownState{
		BaselineDay: today,
		Balance:     TownBalance{Credits: StarterCredits, Compute: 90},
		SettledDays: map[string]DayQuota{
			today: {
				DialogueCount: 15,
				ComputeEarned: 90,
			},
		},
	}
	src := &fakeActivitySource{
		aiCounts: map[string]int{
			today: 45, // +30 dialogues: 25 at full rate (150 -> reaches 240) + 5 tapered (15) = 165.
		},
	}

	res, changed := SettleState(context.Background(), &state, src, now)
	if !changed {
		t.Fatalf("expected state change")
	}
	if res.CreditsAdded != 165 || res.ComputeAdded != 0 {
		t.Fatalf("got creditsAdded=%d computeAdded=%d, want 165/0", res.CreditsAdded, res.ComputeAdded)
	}
	if state.Balance.Credits != StarterCredits+165 || state.Balance.Compute != 90 {
		t.Fatalf("unexpected balance after migration settle: %+v", state.Balance)
	}

	// Pushing well past the 600 cap must stop cleanly at 600 total (90 legacy + 510 dialogueCredits).
	src.aiCounts[today] = 500
	res2, changed2 := SettleState(context.Background(), &state, src, now)
	if !changed2 {
		t.Fatalf("expected state change on second settle")
	}
	wantRemaining := DailyDialogueCreditCap - (90 + 165) // 345
	if res2.CreditsAdded != wantRemaining {
		t.Fatalf("second settle creditsAdded = %d, want %d", res2.CreditsAdded, wantRemaining)
	}
	if got := state.SettledDays[today].DialogueCredits + state.SettledDays[today].ComputeEarned; got != DailyDialogueCreditCap {
		t.Fatalf("total dialogue earned = %d, want %d", got, DailyDialogueCreditCap)
	}
}

func TestLedgerSoftTaperCapsAndExistingSaveIdempotency(t *testing.T) {
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.Local)
	today := now.Format("2006-01-02")

	// 1. Existing save that hit old 240 commit cap (60 commits) and old 120 PR cap (3 merged PRs).
	settledCommits := make([]string, 60)
	commits := make([]CommitFact, 60)
	for i := 0; i < 60; i++ {
		oid := fmt.Sprintf("old-today-%03d", i+1)
		settledCommits[i] = oid
		commits[i] = CommitFact{OID: oid, At: now.Add(-time.Duration(120-i) * time.Minute).Unix()}
	}
	settledPRs := []string{"org/repo#1:merged", "org/repo#2:merged", "org/repo#3:merged"}
	prs := []PRFact{
		{Repo: "org/repo", Number: 1, Action: "merged", At: now.Add(-90 * time.Minute).Unix()},
		{Repo: "org/repo", Number: 2, Action: "merged", At: now.Add(-80 * time.Minute).Unix()},
		{Repo: "org/repo", Number: 3, Action: "merged", At: now.Add(-70 * time.Minute).Unix()},
	}

	state := TownState{
		BaselineDay: today,
		Balance:     TownBalance{Credits: StarterCredits + 360, Reputation: 45},
		SettledDays: map[string]DayQuota{
			today: {
				CommitCredits:  240,
				SettledCommits: settledCommits,
				PRCredits:      120,
				SettledPRs:     settledPRs,
			},
		},
	}

	// Re-settling already-recorded OIDs/PRs stays strictly idempotent (0 added).
	src := &fakeActivitySource{commits: commits, prs: prs}
	resIdem, _ := SettleState(context.Background(), &state, src, now)
	if resIdem.CreditsAdded != 0 || resIdem.ReputationAdded != 0 || len(resIdem.Events) != 0 {
		t.Fatalf("already-settled items were double-paid: %+v", resIdem)
	}

	// New commit #61 earns tapered +5; new merged PR #4 earns full +40 (120 < 240); 10 dialogues earn full +60.
	src.commits = append(src.commits, CommitFact{OID: "new-today-061", At: now.Add(-2 * time.Minute).Unix()})
	src.prs = append(src.prs, PRFact{Repo: "org/repo", Number: 4, Action: "merged", At: now.Add(-1 * time.Minute).Unix()})
	src.aiCounts = map[string]int{today: 10}
	resNext, changed := SettleState(context.Background(), &state, src, now)
	if !changed {
		t.Fatalf("expected new activity to settle")
	}
	wantNew := CreditsPerCommitTapered + CreditsPerMergedPR + 10*CreditsPerDialogue // 5 + 40 + 60 = 105
	if resNext.CreditsAdded != wantNew {
		t.Fatalf("new activity creditsAdded = %d, want %d", resNext.CreditsAdded, wantNew)
	}

	// 2. Heavy volume saturates the new daily caps cleanly (1200 commits, 800 PRs, 600 dialogues).
	heavyState := TownState{BaselineDay: today, Balance: TownBalance{Credits: StarterCredits}}
	heavyCommits := make([]CommitFact, 300)
	for i := range heavyCommits {
		heavyCommits[i] = CommitFact{OID: fmt.Sprintf("h-c-%03d", i), At: now.Add(-time.Duration(300-i) * time.Second).Unix()}
	}
	heavyPRs := make([]PRFact, 60)
	for i := range heavyPRs {
		heavyPRs[i] = PRFact{Repo: "org/repo", Number: i + 1, Action: "merged", At: now.Add(-time.Duration(60-i) * time.Second).Unix()}
	}
	heavySrc := &fakeActivitySource{
		commits:  heavyCommits,
		prs:      heavyPRs,
		aiCounts: map[string]int{today: 300},
	}
	resHeavy, _ := SettleState(context.Background(), &heavyState, heavySrc, now)
	wantCapTotal := DailyCommitCreditCap + DailyPRCreditCap + DailyDialogueCreditCap // 1200 + 800 + 600 = 2600
	if resHeavy.CreditsAdded != wantCapTotal {
		t.Fatalf("heavy day creditsAdded = %d, want %d", resHeavy.CreditsAdded, wantCapTotal)
	}
	q := heavyState.SettledDays[today]
	if q.CommitCredits != DailyCommitCreditCap || q.PRCredits != DailyPRCreditCap || q.DialogueCredits != DailyDialogueCreditCap {
		t.Fatalf("unexpected heavy day quota: %+v", q)
	}
	if resHeavy.ReputationAdded != 60*ReputationPerMergedPR {
		t.Fatalf("reputation must remain uncapped: got %d, want %d", resHeavy.ReputationAdded, 60*ReputationPerMergedPR)
	}
}
