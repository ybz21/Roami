package application

import (
	"context"
	"errors"
	"testing"

	"github.com/ybz21/Roami/internal/metadb"
	"github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/storage"
)

type keyCaptureBackend struct {
	sessionbackend.SessionBackend
	target   sessionbackend.Target
	data     []byte
	released bool
}

func (b *keyCaptureBackend) ClaimControl(_ context.Context, target sessionbackend.Target, client string) (sessionbackend.ControlLease, error) {
	b.target = target
	return sessionbackend.ControlLease{Controller: client, ControlGen: 7}, nil
}

func (b *keyCaptureBackend) ReleaseControl(context.Context, sessionbackend.Target, string, uint64) error {
	b.released = true
	return nil
}

func (b *keyCaptureBackend) WriteInput(_ context.Context, _ sessionbackend.Target, _ uint64, data []byte) error {
	b.data = append(b.data, data...)
	return nil
}

func TestSessionServiceSendKeysValidationAndWrite(t *testing.T) {
	backend := &keyCaptureBackend{}
	svc := NewSessionsWithBackend(runtime.Runtime{}, nil, nil, backend)

	err := svc.SendKeys(context.Background(), "s1", []string{"Up", "C-d"})
	var invalidKey *InvalidKeyError
	if !errors.As(err, &invalidKey) || invalidKey.Key != "C-d" {
		t.Fatalf("expected InvalidKeyError for C-d, got %v", err)
	}
	if len(backend.data) != 0 {
		t.Fatalf("invalid keys must not write input, got %q", backend.data)
	}

	if err := svc.SendKeys(context.Background(), "s1", []string{"BTab", "C-c"}); err != nil {
		t.Fatalf("SendKeys failed: %v", err)
	}
	if backend.target.SessionID != "s1" || string(backend.data) != "\x1b[Z\x03" || !backend.released {
		t.Fatalf("unexpected key write state: target=%+v data=%q released=%v", backend.target, backend.data, backend.released)
	}
}

func TestSessionServiceInspectAndStopNativeProcessesRejectNonNativeState(t *testing.T) {
	svc := NewSessionsWithBackend(runtime.Runtime{}, nil, nil, nil)
	nonNative := sessionbackend.SessionState{SessionID: "s1"}
	if _, err := svc.InspectNativeProcesses(context.Background(), nonNative); err == nil {
		t.Fatal("expected error for non-native process inspection")
	}
	if err := svc.StopNativeProcess(context.Background(), nonNative, 1234, "100", false); err == nil {
		t.Fatal("expected error for non-native process stop")
	}
}

func TestSessionLedgerRoundTrip(t *testing.T) {
	root := t.TempDir()
	db, err := storage.Open(root, storage.Options{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Discard(db.Path()) })
	meta := metadb.NewLocal(db)
	ledger := NewSessionLedger(meta)

	// PersistSessionProject must not create a stub row for unknown sessions.
	ledger.PersistSessionProject("missing", "proj-1")
	if rows := ledger.LoadSessionLedger([]string{"missing"}); len(rows) != 0 {
		t.Fatalf("PersistSessionProject created stub row: %+v", rows)
	}

	// RecordSessionProject creates or updates the row; PersistSessionProject updates existing rows.
	ledger.RecordSessionProject("s1", "proj-1")
	rows := ledger.LoadSessionLedger([]string{"s1"})
	if rows["s1"].ProjectID != "proj-1" || rows["s1"].CreatedBy != "adopt" {
		t.Fatalf("unexpected recorded row: %+v", rows["s1"])
	}

	ledger.PersistSessionProject("s1", "proj-2")
	rows = ledger.LoadSessionLedger([]string{"s1"})
	if rows["s1"].ProjectID != "proj-2" {
		t.Fatalf("PersistSessionProject did not update row: %+v", rows["s1"])
	}
}
