package deviceactivity

import (
	"testing"
	"time"
)

func TestApplyAndSnapshotWithConflict(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UnixMilli()

	// Session A operates browser tab and phone.
	if _, err := Apply(root, Event{
		SessionID:    "2026-1223-1410-a9k2",
		DeviceKind:   DeviceBrowser,
		ResourceID:   "tab-91a",
		ResourceName: "Checkout",
		URL:          "https://staging.example.com/checkout",
		Action:       "click #pay",
		ActiveAt:     now - 5000,
		InFlight:     true,
		EventType:    "operation_start",
	}); err != nil {
		t.Fatalf("apply browser: %v", err)
	}
	if _, err := Apply(root, Event{
		SessionID:    "2026-1223-1410-a9k2",
		DeviceKind:   DevicePhone,
		ResourceID:   "emulator-5554",
		ResourceName: "Pixel 8 Pro",
		Alias:        "emu1",
		Action:       "tap (540, 1680)",
		ActiveAt:     now - 4000,
		InFlight:     false,
		EventType:    "operation_finish",
	}); err != nil {
		t.Fatalf("apply phone A: %v", err)
	}

	// Session B touches same phone within 30s -> conflict recorded.
	recB, err := Apply(root, Event{
		SessionID:    "2026-1223-1428-p7x1",
		DeviceKind:   DevicePhone,
		ResourceID:   "emulator-5554",
		ResourceName: "Pixel 8 Pro",
		Alias:        "emu1",
		Action:       "input text (len=6)",
		ActiveAt:     now - 1000,
		InFlight:     true,
		EventType:    "operation_start",
	})
	if err != nil {
		t.Fatalf("apply phone B: %v", err)
	}
	if recB.ConflictWith == nil || recB.ConflictWith.SessionID != "2026-1223-1410-a9k2" {
		t.Fatalf("expected conflict with session A, got %+v", recB.ConflictWith)
	}

	snap := ReadSnapshot(root)
	if len(snap.Records) != 2 {
		t.Fatalf("expected 2 records, got %d", len(snap.Records))
	}
	if got := LastSessionResource(root, "2026-1223-1410-a9k2", DeviceBrowser); got != "tab-91a" {
		t.Fatalf("expected tab-91a, got %q", got)
	}
	if got := LastSessionResource(root, "2026-1223-1428-p7x1", DevicePhone); got != "emulator-5554" {
		t.Fatalf("expected emulator-5554, got %q", got)
	}
}
