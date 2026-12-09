package driver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
)

type stubDriver struct {
	mode      Mode
	name      string
	executors []string
}

func (s *stubDriver) Mode() Mode { return s.mode }

func (s *stubDriver) Descriptor() DriverDescriptor {
	return DriverDescriptor{
		Mode:        s.mode,
		Name:        s.name,
		DisplayName: s.name,
		Executors:   append([]string(nil), s.executors...),
	}
}

func (s *stubDriver) SupportsExecutor(kind string) bool {
	for _, candidate := range s.executors {
		if candidate == kind {
			return true
		}
	}
	return false
}

func (s *stubDriver) Executors() []ExecutorDescriptor {
	out := make([]ExecutorDescriptor, 0, len(s.executors))
	for _, kind := range s.executors {
		out = append(out, ExecutorDescriptor{Kind: kind, DisplayName: kind, DriverMode: s.mode, Installed: true, Tracked: true})
	}
	return out
}

type stubAPIDriver struct {
	stubDriver
}

func (*stubAPIDriver) Hold(context.Context, NativeHoldSpec, *json.Decoder, io.Writer) error {
	return nil
}

func (*stubAPIDriver) Reconcile(context.Context, string, NativeStopConfirmation) (NativeReconciliation, error) {
	return NativeReconciliation{Released: true, InputStopped: true}, nil
}

func TestRegistryContractAndConcurrency(t *testing.T) {
	if !ModeTerm.Valid() || !ModeAPI.Valid() || Mode("other").Valid() {
		t.Fatal("unexpected mode validation")
	}

	reg := NewRegistry()
	var typedNil *stubDriver
	if err := reg.Register(nil); !errors.Is(err, ErrInvalidDriver) {
		t.Fatalf("nil driver accepted: %v", err)
	}
	if err := reg.Register(typedNil); !errors.Is(err, ErrInvalidDriver) {
		t.Fatalf("typed-nil driver accepted: %v", err)
	}
	if err := reg.Register(&stubDriver{mode: Mode("invalid"), name: "bad"}); !errors.Is(err, ErrInvalidDriver) {
		t.Fatalf("invalid mode accepted: %v", err)
	}

	apiStub := &stubAPIDriver{stubDriver{mode: ModeAPI, name: "roami-native", executors: []string{"native"}}}
	termStub := &stubDriver{mode: ModeTerm, name: "roami-term", executors: []string{"codex", "claude"}}
	if err := reg.Register(termStub); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(apiStub); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(termStub); !errors.Is(err, ErrDriverAlreadyRegistered) {
		t.Fatalf("duplicate driver accepted: %v", err)
	}

	mode, err := reg.ModeForExecutor("claude")
	if err != nil || mode != ModeTerm {
		t.Fatalf("claude resolved to %q, %v", mode, err)
	}
	mode, err = reg.ModeForExecutor("native")
	if err != nil || mode != ModeAPI {
		t.Fatalf("native resolved to %q, %v", mode, err)
	}
	if _, err := reg.ResolveAPI("native"); err != nil {
		t.Fatalf("ResolveAPI(native) failed: %v", err)
	}
	if _, err := reg.ResolveAPI("claude"); !errors.Is(err, ErrInvalidDriver) {
		t.Fatalf("ResolveAPI(claude) should fail with ErrInvalidDriver: %v", err)
	}
	if _, err := reg.ModeForExecutor("unknown"); !errors.Is(err, ErrExecutorNotFound) {
		t.Fatalf("unknown executor returned %v", err)
	}

	descs := reg.Descriptors()
	if len(descs) != 2 || descs[0].Mode != ModeAPI || descs[1].Mode != ModeTerm {
		t.Fatalf("unexpected descriptors order: %+v", descs)
	}
	if len(descs[1].Executors) != 2 || descs[1].Executors[0] != "claude" || descs[1].Executors[1] != "codex" {
		t.Fatalf("executors not sorted: %+v", descs[1].Executors)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = reg.Get(ModeTerm)
			_, _ = reg.ModeForExecutor("native")
			_, _ = reg.ResolveAPI("native")
			_ = reg.Descriptors()
			_ = reg.Executors()
		}()
	}
	wg.Wait()
}
