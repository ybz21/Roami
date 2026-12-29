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

	// Seed 50 historical commits (1..370 days old) + 25 commits today (exceeds daily cap of 240 = 20 commits).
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
			today: 30, // 30 * 6 = 180, must cap at 120 compute.
		},
	}

	res, err := store.Settle(context.Background(), src)
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if res.BaselineDay != today {
		t.Fatalf("baselineDay = %s, want %s", res.BaselineDay, today)
	}
	if res.CreditsAdded != DailyCommitCreditCap {
		t.Fatalf("creditsAdded = %d, want %d (daily cap, no historical, no empty todo)", res.CreditsAdded, DailyCommitCreditCap)
	}
	if res.ComputeAdded != DailyComputeCap {
		t.Fatalf("computeAdded = %d, want %d", res.ComputeAdded, DailyComputeCap)
	}
	if res.Balance.Credits != StarterCredits+DailyCommitCreditCap {
		t.Fatalf("credits = %d, want %d", res.Balance.Credits, StarterCredits+DailyCommitCreditCap)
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
