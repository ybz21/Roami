package deviceactivity

import (
	"testing"
	"time"
)

func TestApplyAndSnapshotWithConflictAndConcurrency(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UnixMilli()

	// Session A starts a slow browser op (>2s) and finishes it -> must appear ONCE in history.
	if _, err := Apply(root, Event{
		SessionID:   "2026-1223-1410-a9k2",
		DeviceKind:  DeviceBrowser,
		ResourceID:  "tab-91a",
		Action:      "goto https://staging.example.com/checkout",
		OperationID: "op-browser-1",
		ActiveAt:    now - 10_000,
		InFlight:    true,
		EventType:   "operation_start",
	}); err != nil {
		t.Fatalf("apply browser start: %v", err)
	}
	recBrowser, err := Apply(root, Event{
		SessionID:   "2026-1223-1410-a9k2",
		DeviceKind:  DeviceBrowser,
		ResourceID:  "tab-91a",
		Action:      "goto https://staging.example.com/checkout",
		OperationID: "op-browser-1",
		ActiveAt:    now - 4_000,
		InFlight:    false,
		EventType:   "operation_finish",
	})
	if err != nil {
		t.Fatalf("apply browser finish: %v", err)
	}
	if len(recBrowser.History) != 1 {
		t.Fatalf("expected 1 deduplicated history item for >2s op, got %d", len(recBrowser.History))
	}

	// Concurrent phone ops: A starts, B starts, then A finishes while B is still running.
	if _, err := Apply(root, Event{
		SessionID:   "session-A",
		DeviceKind:  DevicePhone,
		ResourceID:  "emulator-5554",
		Alias:       "emu1",
		Action:      "tap (100, 200)",
		OperationID: "op-a",
		ActiveAt:    now - 5_000,
		InFlight:    true,
		EventType:   "operation_start",
	}); err != nil {
		t.Fatalf("apply phone A start: %v", err)
	}
	recBStart, err := Apply(root, Event{
		SessionID:   "session-B",
		DeviceKind:  DevicePhone,
		ResourceID:  "emulator-5554",
		Alias:       "emu1",
		Action:      "input text (len=6)",
		OperationID: "op-b",
		ActiveAt:    now - 3_000,
		InFlight:    true,
		EventType:   "operation_start",
	})
	if err != nil {
		t.Fatalf("apply phone B start: %v", err)
	}
	if recBStart.ConflictWith == nil || recBStart.ConflictWith.SessionID != "session-A" {
		t.Fatalf("expected conflict with session-A, got %+v", recBStart.ConflictWith)
	}

	// A finishes while B is still running -> B must stay LastSessionID and InFlight must remain true.
	recAFinish, err := Apply(root, Event{
		SessionID:   "session-A",
		DeviceKind:  DevicePhone,
		ResourceID:  "emulator-5554",
		Alias:       "emu1",
		Action:      "tap (100, 200)",
		OperationID: "op-a",
		ActiveAt:    now - 1_000,
		InFlight:    false,
		EventType:   "operation_finish",
	})
	if err != nil {
		t.Fatalf("apply phone A finish: %v", err)
	}
	if !recAFinish.InFlight {
		t.Fatal("expected phone to remain InFlight while session-B op-b is still running")
	}
	if recAFinish.LastSessionID != "session-B" {
		t.Fatalf("expected LastSessionID to stay session-B, got %q", recAFinish.LastSessionID)
	}

	if got := LastSessionResource(root, "2026-1223-1410-a9k2", DeviceBrowser); got != "tab-91a" {
		t.Fatalf("expected tab-91a, got %q", got)
	}
	if got := LastSessionResource(root, "session-B", DevicePhone); got != "emulator-5554" {
		t.Fatalf("expected emulator-5554, got %q", got)
	}
}
