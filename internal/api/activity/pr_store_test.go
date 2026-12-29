package activity

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPRFootprintStoreIdempotentDedupAndSince(t *testing.T) {
	s := NewPRFootprintStore(t.TempDir())
	defer s.Close()
	ctx := context.Background()

	records := []PRFootprint{
		{Repo: "org/repo", Number: 42, Action: PRActionAuthored, At: 1000},
		{Repo: "org/repo", Number: 42, Action: PRActionMerged, At: 1200},
		{Repo: "org/repo", Number: 42, Action: PRActionMerged, At: 1500}, // duplicate (repo, number, action)
		{Repo: "org/repo", Number: 99, Action: PRActionReviewed, At: 1300},
		{Repo: "", Number: 10, Action: PRActionMerged, At: 1400},      // invalid: empty repo
		{Repo: "org/repo", Number: 11, Action: "commented", At: 1400}, // invalid action
	}
	if err := s.Record(ctx, records); err != nil {
		t.Fatalf("Record #1: %v", err)
	}
	if err := s.Record(ctx, records); err != nil {
		t.Fatalf("Record #2: %v", err)
	}

	all, err := s.Since(ctx, 0)
	if err != nil {
		t.Fatalf("Since(0): %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 deduplicated PR footprints, got %d: %+v", len(all), all)
	}
	// First insert timestamp preserved on duplicate (repo, number, action).
	for _, pr := range all {
		if pr.Number == 42 && pr.Action == PRActionMerged && pr.At != 1200 {
			t.Fatalf("expected original merged timestamp 1200, got %d", pr.At)
		}
	}

	recent, err := s.Since(ctx, 1250)
	if err != nil {
		t.Fatalf("Since(1250): %v", err)
	}
	if len(recent) != 1 || recent[0].Number != 99 || recent[0].Action != PRActionReviewed {
		t.Fatalf("unexpected Since(1250): %+v", recent)
	}
}

func TestPRFootprintStoreSyncCooldownAndOfflineDegradation(t *testing.T) {
	s := NewPRFootprintStore(t.TempDir())
	defer s.Close()
	ctx := context.Background()

	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.syncInterval = 15 * time.Minute

	calls := 0
	s.runGH = func(_ context.Context, args ...string) ([]byte, error) {
		calls++
		// Simulate unauthenticated / offline gh CLI.
		return nil, errors.New("gh auth login required")
	}
	if err := s.Sync(ctx); err != nil {
		t.Fatalf("offline Sync must degrade gracefully, got err: %v", err)
	}
	if calls == 0 {
		t.Fatalf("expected Sync to invoke gh CLI")
	}
	prevCalls := calls

	// Immediate second Sync within cooldown must be skipped.
	if err := s.Sync(ctx); err != nil {
		t.Fatalf("cooldown Sync err: %v", err)
	}
	if calls != prevCalls {
		t.Fatalf("cooldown not enforced: calls went from %d to %d", prevCalls, calls)
	}

	// Advance clock past cooldown and return real JSON payloads.
	now = now.Add(20 * time.Minute)
	s.runGH = func(_ context.Context, args ...string) ([]byte, error) {
		for _, a := range args {
			if a == "--merged" {
				return []byte(`[{"repository":{"nameWithOwner":"ybz21/Roami"},"number":101,"closedAt":"2026-12-29T10:00:00Z"}]`), nil
			}
			if a == "--reviewed-by=@me" {
				return []byte(`[{"repository":{"nameWithOwner":"ybz21/Roami"},"number":102,"updatedAt":"2026-12-29T11:00:00Z"}]`), nil
			}
		}
		return []byte(`[{"repository":{"nameWithOwner":"ybz21/Roami"},"number":101,"createdAt":"2026-12-28T09:00:00Z"}]`), nil
	}
	if err := s.Sync(ctx); err != nil {
		t.Fatalf("Sync with mock gh: %v", err)
	}

	prs, err := s.Since(ctx, 0)
	if err != nil {
		t.Fatalf("Since: %v", err)
	}
	if len(prs) != 3 {
		t.Fatalf("expected 3 synced PRs (authored/merged/reviewed), got %d: %+v", len(prs), prs)
	}
}
