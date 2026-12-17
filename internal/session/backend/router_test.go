package sessionbackend

import (
	"context"
	"errors"
	"testing"
)

type stubBackend struct {
	kind     BackendKind
	sessions map[string]string
	failList bool
}

func (s *stubBackend) Kind() BackendKind           { return s.kind }
func (s *stubBackend) Capabilities() CapabilitySet { return CapabilitySet{} }
func (s *stubBackend) Create(_ context.Context, spec CreateSpec) (SessionRef, error) {
	id := spec.SessionID
	if id == "" {
		id = string(s.kind) + "-1"
	}
	s.sessions[id] = spec.Label
	return SessionRef{SessionID: id, Label: spec.Label, Backend: s.kind}, nil
}
func (s *stubBackend) Observe(_ context.Context, id string) (SessionState, error) {
	if label, ok := s.sessions[id]; ok {
		return SessionState{SessionID: id, Label: label, Backend: s.kind, Status: StatusAlive}, nil
	}
	return SessionState{SessionID: id, Backend: s.kind, Status: StatusExited}, ErrSessionNotFound
}
func (s *stubBackend) List(_ context.Context) ([]SessionSummary, error) {
	if s.failList {
		return nil, errors.New("host unreachable")
	}
	out := make([]SessionSummary, 0, len(s.sessions))
	for id, label := range s.sessions {
		out = append(out, SessionSummary{ID: id, Label: label, Backend: s.kind, Status: StatusAlive})
	}
	return out, nil
}
func (s *stubBackend) Close(_ context.Context, id string) error {
	delete(s.sessions, id)
	return nil
}
func (s *stubBackend) Rename(_ context.Context, id, label string) error {
	s.sessions[id] = label
	return nil
}
func (s *stubBackend) Attach(_ context.Context, _ Target, _ AttachOpts) (PaneStream, error) {
	return nil, ErrUnsupported
}
func (s *stubBackend) ClaimControl(_ context.Context, _ Target, _ string) (ControlLease, error) {
	return ControlLease{}, nil
}
func (s *stubBackend) ReleaseControl(_ context.Context, _ Target, _ string, _ uint64) error {
	return nil
}
func (s *stubBackend) WriteInput(_ context.Context, _ Target, _ uint64, _ []byte) error { return nil }
func (s *stubBackend) Submit(_ context.Context, _ Target, _ SubmitReq) (SubmitReceipt, error) {
	return SubmitReceipt{}, nil
}
func (s *stubBackend) Resize(_ context.Context, _ Target, _ uint64, _, _ uint16) error { return nil }
func (s *stubBackend) MoveCursor(_ context.Context, _ Target, _ uint64, _, _ int) error {
	return nil
}
func (s *stubBackend) Capture(_ context.Context, target Target, _ CaptureOpts) (CaptureResult, error) {
	return CaptureResult{Text: string(s.kind) + ":" + target.SessionID}, nil
}

func TestRouterMultiHostAndPartialHostFailure(t *testing.T) {
	ctx := context.Background()
	nativeOld := &stubBackend{kind: BackendNative, sessions: map[string]string{"legacy-1": "old"}}
	nativeNew := &stubBackend{kind: BackendNative, sessions: map[string]string{}}
	drainingDown := &stubBackend{kind: BackendNative, sessions: map[string]string{}, failList: true}

	router := NewRouter("native-v2", map[string]SessionBackend{
		"native-v0": nativeOld,
		"native-v2": nativeNew,
		"native-v1": drainingDown,
	})

	// Create goes to default backend (native-v2).
	ref, err := router.Create(ctx, CreateSpec{SessionID: "nat-1", Label: "new"})
	if err != nil || ref.Backend != BackendNative {
		t.Fatalf("Create = %+v err=%v", ref, err)
	}

	// List succeeds even when a draining host is unreachable, returning sessions from reachable hosts.
	rows, err := router.List(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("List = %+v err=%v", rows, err)
	}
	if _, err := router.ListByKind(ctx, BackendNative); err == nil {
		t.Fatal("ListByKind accepted a partial native snapshot")
	}
	drainingDown.failList = false
	if rows, err := router.ListByKind(ctx, BackendNative); err != nil || len(rows) != 2 {
		t.Fatalf("complete native snapshot = %+v, %v", rows, err)
	}

	// Switching default to native-v0 keeps existing session routed to native-v2.
	if err := router.SetDefault("native-v0"); err != nil {
		t.Fatal(err)
	}
	capNat, err := router.Capture(ctx, Target{SessionID: "nat-1"}, CaptureOpts{})
	if err != nil || capNat.Text != "native:nat-1" {
		t.Fatalf("Capture(nat-1) = %q err=%v", capNat.Text, err)
	}
	capLegacy, err := router.Capture(ctx, Target{SessionID: "legacy-1"}, CaptureOpts{})
	if err != nil || capLegacy.Text != "native:legacy-1" {
		t.Fatalf("Capture(legacy-1) = %q err=%v", capLegacy.Text, err)
	}
}

type strictStubBackend struct {
	*stubBackend
	failStrict bool
}

func (s *strictStubBackend) ListStrict(ctx context.Context) ([]SessionSummary, error) {
	if s.failStrict {
		return nil, errors.New("partial native host snapshot")
	}
	return s.List(ctx)
}

func TestRouterForwardsListStrictToNestedBackend(t *testing.T) {
	ctx := context.Background()
	native := &strictStubBackend{
		stubBackend: &stubBackend{kind: BackendNative, sessions: map[string]string{"nat-1": "demo"}},
		failStrict:  true,
	}
	api := &stubBackend{kind: BackendAgentAPI, sessions: map[string]string{"api-1": "agent"}}
	router := NewRouter(string(BackendNative), map[string]SessionBackend{
		string(BackendNative):   native,
		string(BackendAgentAPI): api,
	})

	if rows, err := router.List(ctx); err != nil || len(rows) != 2 {
		t.Fatalf("List = %+v err=%v", rows, err)
	}
	if _, err := router.ListStrict(ctx); err == nil {
		t.Fatal("ListStrict ignored nested backend strict failure")
	}
	if _, err := router.ListByKind(ctx, BackendNative); err == nil {
		t.Fatal("ListByKind(native) ignored nested backend strict failure")
	}
	native.failStrict = false
	if rows, err := router.ListByKind(ctx, BackendNative); err != nil || len(rows) != 1 || rows[0].ID != "nat-1" {
		t.Fatalf("ListByKind(native) = %+v err=%v", rows, err)
	}
}
