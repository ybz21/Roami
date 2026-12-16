package application

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/session"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/store"
)

// InvalidKeyError identifies a key token rejected by the shared session key contract.
type InvalidKeyError struct {
	Key string
}

func (e *InvalidKeyError) Error() string {
	return fmt.Sprintf("invalid session key: %s", e.Key)
}

// SessionService shares domain operations without parsing or capturing CLI output.
type SessionService struct {
	rt      runtime.Runtime
	meta    *sessmeta.Store
	exclude map[string]bool
	backend sessionbackend.SessionBackend
}

func NewSessionsWithBackend(rt runtime.Runtime, meta *sessmeta.Store, exclude map[string]bool, backend sessionbackend.SessionBackend) SessionService {
	return SessionService{rt: rt, meta: meta, exclude: exclude, backend: backend}
}

func (s SessionService) Backend() sessionbackend.SessionBackend {
	return s.backend
}

func (s SessionService) Layout() (sessionbackend.LayoutBackend, bool) {
	if s.backend == nil {
		return nil, false
	}
	lb, ok := s.backend.(sessionbackend.LayoutBackend)
	return lb, ok
}

func (s SessionService) List(ctx context.Context) ([]session.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return session.Collect(s.meta, s.exclude), nil
}

func (s SessionService) CreateWithSpec(ctx context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	if err := ctx.Err(); err != nil {
		return sessionbackend.SessionRef{}, err
	}
	if s.backend == nil {
		return sessionbackend.SessionRef{}, fmt.Errorf("native terminal host unavailable")
	}
	return s.backend.Create(ctx, spec)
}

func (s SessionService) Observe(ctx context.Context, id string) (sessionbackend.SessionState, error) {
	if err := ctx.Err(); err != nil {
		return sessionbackend.SessionState{}, err
	}
	if s.backend == nil {
		return sessionbackend.SessionState{}, fmt.Errorf("native terminal host unavailable")
	}
	return s.backend.Observe(ctx, id)
}

func (s SessionService) Rename(ctx context.Context, id, label string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.backend == nil {
		return fmt.Errorf("native terminal host unavailable")
	}
	if err := s.backend.Rename(ctx, id, label); err != nil {
		return err
	}
	if s.meta != nil {
		_ = s.meta.SetLabel(id, label)
	}
	return nil
}

func (s SessionService) Send(ctx context.Context, id, prompt string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.backend == nil {
		return fmt.Errorf("native terminal host unavailable")
	}
	_, err := s.backend.Submit(ctx, sessionbackend.Target{SessionID: id}, sessionbackend.SubmitReq{
		Payload:        prompt,
		SubmitEnter:    true,
		BracketedPaste: true,
	})
	return err
}

func (s SessionService) Kill(ctx context.Context, id string, cascade bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.backend == nil {
		return fmt.Errorf("native terminal host unavailable")
	}
	if err := s.backend.Close(ctx, id); err != nil {
		return err
	}
	if s.meta != nil {
		_ = s.meta.OnKill(id)
	}
	return nil
}

func (s SessionService) Capture(ctx context.Context, id, lines string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.backend == nil {
		return "", fmt.Errorf("native terminal host unavailable")
	}
	var n int
	_, _ = fmt.Sscanf(lines, "%d", &n)
	res, err := s.backend.Capture(ctx, sessionbackend.Target{SessionID: id}, sessionbackend.CaptureOpts{Lines: n, IncludeHistory: true})
	return res.Text, err
}

func (s SessionService) Resolve(ctx context.Context, id string) (map[string]string, error) {
	if s.backend == nil {
		return nil, fmt.Errorf("native terminal host unavailable")
	}
	st, err := s.backend.Observe(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("session not found: %s", id)
	}
	label := st.Label
	if label == "" {
		label = st.SessionID
	}
	return map[string]string{"name": st.SessionID, "label": label, "id": st.SessionID}, nil
}

func (s SessionService) InspectNativeProcesses(ctx context.Context, state sessionbackend.SessionState) (memguard.ProcessSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return memguard.ProcessSnapshot{}, err
	}
	return session.InspectNativeProcesses(ctx, state)
}

func (s SessionService) StopNativeProcess(ctx context.Context, state sessionbackend.SessionState, pid int, start string, force bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rt := s.rt
	rt.Context = ctx
	release, err := rt.InputLease("=" + state.SessionID)
	if err != nil {
		return err
	}
	defer release()
	return session.StopNativeProcess(state, pid, start, force)
}

func (s SessionService) SendKeys(ctx context.Context, id string, keys []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var buf []byte
	for _, k := range keys {
		if !session.ValidKey(k) {
			return &InvalidKeyError{Key: k}
		}
		b, _ := sessionbackend.KeyBytes(k)
		buf = append(buf, b...)
	}
	if s.backend == nil {
		return fmt.Errorf("native terminal host unavailable")
	}
	target := sessionbackend.Target{SessionID: id}
	var controlGen uint64
	lease, err := s.backend.ClaimControl(ctx, target, "api-keys-"+uuid.NewString())
	if err == nil {
		controlGen = lease.ControlGen
		defer func() {
			_ = s.backend.ReleaseControl(context.Background(), target, lease.Controller, lease.ControlGen)
		}()
	} else if !errors.Is(err, sessionbackend.ErrUnsupported) {
		return err
	}
	return s.backend.WriteInput(ctx, target, controlGen, buf)
}
