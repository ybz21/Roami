package memrelief

import (
	"slices"
	"testing"
	"time"
)

func TestRecoveryIsBoundedAndDoesNotTouchPausedOrResumedWork(t *testing.T) {
	now := time.Unix(2000, 0)
	s := []Sample{{Name: "small", Current: 650 << 20, Limit: 1 << 30}, {Name: "large", Current: 2 << 30, Limit: 3 << 30}}
	if Target(s, false, now) != "large" {
		t.Fatal("largest warning must recover first")
	}
	s[1].State.ReclaimAt = now.Unix()
	if Target(s, false, now) != "small" {
		t.Fatal("cooldown must survive observations")
	}
	s[0].Paused = true
	s[1].Grace = true
	if Target(s, true, now) != "" {
		t.Fatal("paused and grace work must stay untouched")
	}
	if n := Bytes(8<<30, 64<<20); n != 32<<20 {
		t.Fatalf("swap budget exceeded: %d", n)
	}
	if Bytes(1<<30, 8<<20) != 0 {
		t.Fatal("insufficient swap must not trigger reclaim")
	}
}

func TestCompactionRefusesBusyDraftsShellsAndDialogs(t *testing.T) {
	for _, tc := range []struct {
		kind, screen string
		row          int
		want         bool
	}{
		{"codex", "answer\n› \nfooter", 1, true}, {"claude", "answer\n❯ \nfooter", 1, true},
		{"codex", "answer\n›\n\nfooter", 2, true},
		{"codex", "› draft\n\nfooter", 1, false},
		{"codex", "›\nfirst draft line\n\nfooter", 2, false},
		{"codex", "› user draft\nfooter", 0, false}, {"claude", "❯ \nesc to interrupt", 0, false},
		{"bash", "› \n", 0, false}, {"codex", "› \nApprove this command", 0, false},
		{"codex", "› \n", 5, false}, {"claude", "❯ \n", -1, false},
	} {
		if got := EmptyPrompt(tc.kind, tc.screen, tc.row); got != tc.want {
			t.Fatalf("%+v: got %v", tc, got)
		}
	}
}

func TestIdleReclaimTargetsFiltersAndBounds(t *testing.T) {
	now := time.Unix(10_000, 0)
	samples := []Sample{
		{Name: "attached", Current: 512 << 20, Attached: 1, Idle: 20 * time.Minute},
		{Name: "active-small", Current: 300 << 20, Attached: 0, Idle: 10 * time.Minute},
		{Name: "active-large-tui", Current: 512 << 20, Attached: 0, Idle: 0},
		{Name: "small", Current: 180 << 20, Attached: 0, Idle: 30 * time.Minute},
		{Name: "paused", Current: 512 << 20, Attached: 0, Idle: 30 * time.Minute, Paused: true},
		{Name: "grace", Current: 512 << 20, Attached: 0, Idle: 30 * time.Minute, Grace: true},
		{Name: "cooldown", Current: 600 << 20, Attached: 0, Idle: 30 * time.Minute, State: State{ReclaimAt: now.Unix() - 60}},
		{Name: "mid", Current: 300 << 20, Attached: 0, Idle: 15 * time.Minute},
		{Name: "big", Current: 800 << 20, Attached: 0, Idle: 40 * time.Minute},
		{Name: "huge", Current: 1024 << 20, Attached: 0, Idle: 25 * time.Minute},
	}

	got := IdleReclaimTargets(samples, 2<<30, now, 3)
	want := []string{"huge", "big", "active-large-tui"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Insufficient swap protects against no-swap thrashing.
	if got := IdleReclaimTargets(samples, 16<<20, now, 2); len(got) != 0 {
		t.Fatalf("expected no targets when swapFree is tiny, got %v", got)
	}

	// Remaining swap budget shrinks across the batch: 160 MiB swapFree -> first gets 80 MiB (160/2),
	// leaving 80 MiB -> second gets 40 MiB (80/2), leaving 40 MiB -> third gets 20 MiB (40/2).
	if got := IdleReclaimTargets(samples, 160<<20, now, 3); !slices.Equal(got, []string{"huge", "big", "active-large-tui"}) {
		t.Fatalf("unexpected swap-budgeted batch: %v", got)
	}
	// 64 MiB swapFree -> first gets 32 MiB, leaving 32 MiB -> second gets 16 MiB, leaving 16 MiB -> third gets 0.
	if got := IdleReclaimTargets(samples, 64<<20, now, 3); !slices.Equal(got, []string{"huge", "big"}) {
		t.Fatalf("expected swap budget to stop after 2 targets, got %v", got)
	}
}

func TestIdleCompactTargetsFiltersAndOrders(t *testing.T) {
	now := time.Unix(20_000, 0)
	samples := []Sample{
		{Name: "attached", Current: 512 << 20, Attached: 1, Idle: 30 * time.Minute},
		{Name: "recent", Current: 512 << 20, Attached: 0, Idle: 5 * time.Minute},
		{Name: "small", Current: 128 << 20, Attached: 0, Idle: 30 * time.Minute},
		{Name: "cooldown", Current: 700 << 20, Attached: 0, Idle: 30 * time.Minute, State: State{CompactAt: now.Unix() - 300}},
		{Name: "a", Current: 256 << 20, Attached: 0, Idle: 15 * time.Minute},
		{Name: "b", Current: 512 << 20, Attached: 0, Idle: 20 * time.Minute},
	}

	got := IdleCompactTargets(samples, now)
	want := []string{"b", "a"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
