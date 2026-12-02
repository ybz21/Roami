package spawn

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
)

type startupTerminal struct {
	sessionbackend.SessionBackend
	state   sessionbackend.SessionState
	targets []sessionbackend.Target
	pastes  []string
	attempt int
}

func (s *startupTerminal) Observe(context.Context, string) (sessionbackend.SessionState, error) {
	return s.state, nil
}

func (s *startupTerminal) Capture(_ context.Context, target sessionbackend.Target, _ sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	s.attempt++
	s.targets = append(s.targets, target)
	if s.attempt == 1 {
		return sessionbackend.CaptureResult{}, errors.New("temporary capture error")
	}
	if s.attempt == 2 {
		return sessionbackend.CaptureResult{Text: "trust this folder"}, nil
	}
	return sessionbackend.CaptureResult{Text: "Bypass Permissions mode"}, nil
}

func (s *startupTerminal) Submit(_ context.Context, target sessionbackend.Target, request sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	s.targets = append(s.targets, target)
	if !request.SubmitEnter {
		return sessionbackend.SubmitReceipt{}, errors.New("missing Enter")
	}
	s.pastes = append(s.pastes, request.Payload)
	return sessionbackend.SubmitReceipt{}, nil
}

func TestAutoconfirmKeepsBoundPaneAfterFocusChanges(t *testing.T) {
	target := sessionbackend.Target{SessionID: "worker", PaneID: "p-worker"}
	terminal := &startupTerminal{state: sessionbackend.SessionState{
		SessionID: "worker", HostInstanceID: "host", Status: sessionbackend.StatusAlive, ActivePaneID: "p-other",
		Windows: []sessionbackend.Window{{Layout: &sessionbackend.LayoutNode{PaneID: target.PaneID}}},
	}}
	ticks := make(chan time.Time, 3)
	for range cap(ticks) {
		ticks <- time.Now()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	confirmStartup(ctx, terminal, target, "host", ticks)
	if len(terminal.pastes) != 2 || terminal.pastes[0] != "" || terminal.pastes[1] != "\x1b[B" {
		t.Fatalf("startup responses: %q", terminal.pastes)
	}
	for _, got := range terminal.targets {
		if got != target {
			t.Fatalf("startup responses left the bound pane: %+v", got)
		}
	}
}
