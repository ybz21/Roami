package revive

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

type stubReviveAgent struct {
	kind string
}

func (a stubReviveAgent) Kind() string                             { return a.kind }
func (a stubReviveAgent) DisplayName() string                      { return "Stub Revive" }
func (a stubReviveAgent) Bin() string                              { return "stub-revive-cli" }
func (a stubReviveAgent) PinsConversationID() bool                 { return false }
func (a stubReviveAgent) InteractiveArgs(agent.StartOpts) []string { return nil }
func (a stubReviveAgent) OneShotArgs(agent.StartOpts) []string     { return nil }
func (a stubReviveAgent) ResumeCommand(id string) string {
	return "stub-revive-cli --conversation " + id
}
func (a stubReviveAgent) DetectConversationID(string) string { return "" }
func (a stubReviveAgent) ConversationDir(string) string      { return "" }

type stubRevivePreparer struct {
	kind string
}

func (p stubRevivePreparer) Kind() string { return p.kind }

func (p stubRevivePreparer) PrepareInteractive(_ context.Context, _ agentlifecycle.SessionOptions) ([]string, error) {
	return []string{"--revive-hook", "scoped"}, nil
}

func (p stubRevivePreparer) ResumeArgs(conversation string) ([]string, bool) {
	return []string{"--conversation", conversation}, true
}

type stubReviveBackend struct {
	submitted string
}

func (b *stubReviveBackend) Kind() sessionbackend.BackendKind { return sessionbackend.BackendNative }
func (b *stubReviveBackend) Capabilities() sessionbackend.CapabilitySet {
	return sessionbackend.CapabilitySet{}
}

func (b *stubReviveBackend) Create(_ context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	return sessionbackend.SessionRef{
		SessionID: spec.SessionID, PaneID: "p-1", Label: spec.Label,
		Backend: sessionbackend.BackendNative, HostInstanceID: "host-1",
	}, nil
}

func (b *stubReviveBackend) Submit(_ context.Context, _ sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	b.submitted = req.Payload
	return sessionbackend.SubmitReceipt{}, nil
}

func (b *stubReviveBackend) Close(context.Context, string) error { return nil }
func (b *stubReviveBackend) Observe(context.Context, string) (sessionbackend.SessionState, error) {
	return sessionbackend.SessionState{}, sessionbackend.ErrSessionNotFound
}
func (b *stubReviveBackend) List(context.Context) ([]sessionbackend.SessionSummary, error) {
	return nil, nil
}
func (b *stubReviveBackend) Capture(context.Context, sessionbackend.Target, sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	return sessionbackend.CaptureResult{}, nil
}
func (b *stubReviveBackend) Attach(context.Context, sessionbackend.Target, sessionbackend.AttachOpts) (sessionbackend.PaneStream, error) {
	return nil, nil
}
func (b *stubReviveBackend) WriteInput(context.Context, sessionbackend.Target, uint64, []byte) error {
	return nil
}
func (b *stubReviveBackend) Resize(context.Context, sessionbackend.Target, uint64, uint16, uint16) error {
	return nil
}
func (b *stubReviveBackend) MoveCursor(context.Context, sessionbackend.Target, uint64, int, int) error {
	return nil
}
func (b *stubReviveBackend) ClaimControl(context.Context, sessionbackend.Target, string) (sessionbackend.ControlLease, error) {
	return sessionbackend.ControlLease{}, nil
}
func (b *stubReviveBackend) ReleaseControl(context.Context, sessionbackend.Target, string, uint64) error {
	return nil
}
func (b *stubReviveBackend) Rename(context.Context, string, string) error { return nil }

func TestReviveUsesRegisteredInteractivePreparerForCustomAgent(t *testing.T) {
	const kind = "custom-revive-agent"
	agent.Register(stubReviveAgent{kind: kind})
	if err := agentlifecycle.RegisterInteractivePreparer(stubRevivePreparer{kind: kind}); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	workdir := t.TempDir()
	meta := sessmeta.New(root)
	meta.DataDir = root
	if err := meta.Put(sessmeta.Row{
		Session: "2026-1209-1000-dead", Label: "dead-custom", InitialCwd: workdir,
		Home: workdir, Backend: string(sessionbackend.BackendNative), HostInstanceID: "host-old",
	}); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetAgentKind("2026-1209-1000-dead", kind); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetAgentSession("2026-1209-1000-dead", "conv-custom-1"); err != nil {
		t.Fatal(err)
	}
	meta.ReconcileHostGone(string(sessionbackend.BackendNative), "host-old", "")

	backend := &stubReviveBackend{}
	rt := runtime.Runtime{HomeDir: root, DataDir: root, Now: time.Now}
	res, err := ReviveDormantWithBackend(rt, meta, "2026-1209-1000-dead", backend)
	if err != nil {
		t.Fatalf("ReviveDormantWithBackend: %v", err)
	}
	if res.Resumed != "conv-custom-1" {
		t.Fatalf("resumed=%q", res.Resumed)
	}
	if !strings.Contains(backend.submitted, "'--revive-hook' 'scoped'") || !strings.Contains(backend.submitted, "--conversation 'conv-custom-1'") {
		t.Fatalf("revive did not use registered interactive preparer: %s", backend.submitted)
	}
}
