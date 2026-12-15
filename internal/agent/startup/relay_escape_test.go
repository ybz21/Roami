package agentstartup

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/terminal"
)

func TestRelayInputEscapeRawModeForwardsUntouched(t *testing.T) {
	t.Parallel()
	var dst bytes.Buffer
	forced := 0
	suspended := 0
	now := time.Unix(1000, 0)
	esc := &relayInputEscape{
		dst: &dst,
		inspect: func() (terminal.LineDisciplineState, bool) {
			return terminal.LineDisciplineState{Signals: false, Canonical: false, IntrChar: 0x03, SuspChar: 0x1a}, true
		},
		now:        func() time.Time { return now },
		canSuspend: func() bool { return true },
		onSuspend:  func() relaySuspendResult { suspended++; return relaySuspendResumed },
		onForce:    func() { forced++ },
	}

	for i := 0; i < 6; i++ {
		now = now.Add(300 * time.Millisecond)
		if _, err := esc.Write([]byte{0x03, 0x1a}); err != nil {
			t.Fatal(err)
		}
	}
	if forced != 0 || suspended != 0 {
		t.Fatalf("raw mode must not intercept signals: forced=%d suspended=%d", forced, suspended)
	}
	if dst.Len() != 12 {
		t.Fatalf("forwarded bytes = %d, want 12", dst.Len())
	}
}

func TestRelayInputEscapeCbreakModeNeverForceInterrupts(t *testing.T) {
	t.Parallel()
	var dst bytes.Buffer
	forced := 0
	suspended := 0
	now := time.Unix(1000, 0)
	esc := &relayInputEscape{
		dst: &dst,
		inspect: func() (terminal.LineDisciplineState, bool) {
			return terminal.LineDisciplineState{Signals: true, Canonical: false, IntrChar: 0x03, SuspChar: 0x1a}, true
		},
		now:        func() time.Time { return now },
		canSuspend: func() bool { return true },
		onSuspend:  func() relaySuspendResult { suspended++; return relaySuspendResumed },
		onForce:    func() { forced++ },
	}

	for i := 0; i < 6; i++ {
		now = now.Add(300 * time.Millisecond)
		if _, err := esc.Write([]byte{0x03}); err != nil {
			t.Fatal(err)
		}
	}
	if forced != 0 {
		t.Fatalf("cbreak/readline mode triggered forced interrupt: %d", forced)
	}
	if _, err := esc.Write([]byte{0x1a}); err != nil {
		t.Fatal(err)
	}
	if suspended != 1 {
		t.Fatalf("expected Ctrl+Z suspend in ISIG mode, got %d", suspended)
	}
}

func TestRelayInputEscapeCookedModeForceInterruptRules(t *testing.T) {
	t.Parallel()
	var dst bytes.Buffer
	forced := 0
	now := time.Unix(1000, 0)
	state := terminal.LineDisciplineState{Signals: true, Canonical: true, IntrChar: 0x03, SuspChar: 0x1a}
	esc := &relayInputEscape{
		dst:        &dst,
		inspect:    func() (terminal.LineDisciplineState, bool) { return state, true },
		now:        func() time.Time { return now },
		canSuspend: func() bool { return false },
		onForce:    func() { forced++ },
	}

	// Two Ctrl+C presses are forwarded normally without triggering forced termination.
	_, _ = esc.Write([]byte{0x03})
	now = now.Add(300 * time.Millisecond)
	_, _ = esc.Write([]byte{0x03})
	if forced != 0 {
		t.Fatalf("two Ctrl+C presses should not force terminate")
	}

	// Printable input resets the streak.
	_, _ = esc.Write([]byte("a"))
	now = now.Add(300 * time.Millisecond)
	_, _ = esc.Write([]byte{0x03})
	if forced != 0 {
		t.Fatalf("printable input should reset Ctrl+C streak")
	}

	// Gap > 4s resets the streak.
	now = now.Add(5 * time.Second)
	_, _ = esc.Write([]byte{0x03})
	now = now.Add(300 * time.Millisecond)
	_, _ = esc.Write([]byte{0x03})
	if forced != 0 {
		t.Fatalf("stale streak should have reset")
	}

	// Control bytes like Esc between Ctrl+C presses do not break the streak.
	now = now.Add(300 * time.Millisecond)
	_, _ = esc.Write([]byte{0x1b, 0x1b})
	_, _ = esc.Write([]byte{0x03})
	if forced != 1 {
		t.Fatalf("expected 3rd Ctrl+C after >=500ms to force terminate, got %d", forced)
	}

	// Subsequent Ctrl+C presses do not double-fire.
	now = now.Add(300 * time.Millisecond)
	_, _ = esc.Write([]byte{0x03})
	if forced != 1 {
		t.Fatalf("onForce should fire at most once, got %d", forced)
	}
}

func TestRelayInputEscapeCookedBurstAndSuspend(t *testing.T) {
	t.Parallel()
	var dst bytes.Buffer
	forced := 0
	suspended := 0
	handoff := false
	now := time.Unix(1000, 0)
	esc := &relayInputEscape{
		dst: &dst,
		inspect: func() (terminal.LineDisciplineState, bool) {
			return terminal.LineDisciplineState{Signals: true, Canonical: true, IntrChar: 0x03, SuspChar: 0x1a}, true
		},
		now:        func() time.Time { return now },
		canSuspend: func() bool { return handoff },
		onSuspend:  func() relaySuspendResult { suspended++; return relaySuspendResumed },
		onForce:    func() { forced++ },
	}

	// Before handoff, Ctrl+Z passes through without suspending.
	_, _ = esc.Write([]byte{0x1a})
	if suspended != 0 || dst.Len() != 1 {
		t.Fatalf("Ctrl+Z before handoff should pass through: suspended=%d len=%d", suspended, dst.Len())
	}

	// After handoff, Ctrl+Z invokes suspend without forwarding 0x1a.
	handoff = true
	_, _ = esc.Write([]byte{0x1a})
	if suspended != 1 || dst.Len() != 1 {
		t.Fatalf("Ctrl+Z after handoff should suspend without forwarding: suspended=%d len=%d", suspended, dst.Len())
	}

	// Rapid burst of 5 Ctrl+C bytes triggers forced termination even within <500ms.
	_, _ = esc.Write([]byte{0x03, 0x03, 0x03, 0x03, 0x03})
	if forced != 1 {
		t.Fatalf("expected 5-byte Ctrl+C burst to force terminate, got %d", forced)
	}

	// Canceled suspend (e.g. background kill %1) stops the stdin copy loop without re-reading tty.
	esc.onSuspend = func() relaySuspendResult { return relaySuspendCanceled }
	if _, err := esc.Write([]byte{0x1a}); !errors.Is(err, errRelayInputStopped) {
		t.Fatalf("canceled suspend err = %v, want %v", err, errRelayInputStopped)
	}
}
