package swarm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/storage"
)

type fakeSessionBackend struct {
	mu           sync.Mutex
	created      []sessionbackend.CreateSpec
	submits      []submittedCall
	closed       []string
	states       map[string]sessionbackend.SessionState
	captures     map[string]sessionbackend.CaptureResult
	captureCalls map[string]int
	createErr    error
	submitErr    error
	observeErr   error
	closeErr     error
	onClose      func(sessionID string)
	onCapture    func(ctx context.Context, sessionID string) (sessionbackend.CaptureResult, error, bool)
	nextOverride string
}

type submittedCall struct {
	Target sessionbackend.Target
	Req    sessionbackend.SubmitReq
}

func newFakeSessionBackend() *fakeSessionBackend {
	return &fakeSessionBackend{
		states:       make(map[string]sessionbackend.SessionState),
		captures:     make(map[string]sessionbackend.CaptureResult),
		captureCalls: make(map[string]int),
	}
}

func (f *fakeSessionBackend) Kind() sessionbackend.BackendKind { return sessionbackend.BackendNative }
func (f *fakeSessionBackend) Capabilities() sessionbackend.CapabilitySet {
	return sessionbackend.CapabilitySet{ManagedSubmit: true, ProcessInspect: true}
}

func (f *fakeSessionBackend) Create(_ context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return sessionbackend.SessionRef{}, f.createErr
	}
	f.created = append(f.created, spec)
	sid := spec.SessionID
	if f.nextOverride != "" {
		sid = f.nextOverride
		f.nextOverride = ""
	}
	now := time.Now()
	f.states[sid] = sessionbackend.SessionState{
		SessionID:      sid,
		Label:          spec.Label,
		Backend:        sessionbackend.BackendNative,
		Status:         sessionbackend.StatusAlive,
		PID:            1001,
		PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "pane-1", PID: 1001}},
		CreatedAt:      now,
		LastActivityAt: now,
	}
	return sessionbackend.SessionRef{
		SessionID: sid,
		Label:     spec.Label,
		Backend:   sessionbackend.BackendNative,
		PID:       1001,
	}, nil
}

func (f *fakeSessionBackend) Observe(_ context.Context, sessionID string) (sessionbackend.SessionState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.observeErr != nil {
		return sessionbackend.SessionState{}, f.observeErr
	}
	st, ok := f.states[sessionID]
	if !ok {
		return sessionbackend.SessionState{}, sessionbackend.ErrSessionNotFound
	}
	return st, nil
}

func (f *fakeSessionBackend) List(_ context.Context) ([]sessionbackend.SessionSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]sessionbackend.SessionSummary, 0, len(f.states))
	for id, st := range f.states {
		out = append(out, sessionbackend.SessionSummary{
			ID:             id,
			Status:         st.Status,
			LastActivityAt: st.LastActivityAt,
		})
	}
	return out, nil
}

func (f *fakeSessionBackend) Close(_ context.Context, sessionID string) error {
	f.mu.Lock()
	f.closed = append(f.closed, sessionID)
	hook := f.onClose
	closeErr := f.closeErr
	f.mu.Unlock()
	if hook != nil {
		hook(sessionID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if closeErr != nil {
		return closeErr
	}
	if _, ok := f.states[sessionID]; !ok {
		return sessionbackend.ErrSessionNotFound
	}
	delete(f.states, sessionID)
	return nil
}

func (f *fakeSessionBackend) Rename(_ context.Context, _, _ string) error { return nil }
func (f *fakeSessionBackend) Attach(_ context.Context, _ sessionbackend.Target, _ sessionbackend.AttachOpts) (sessionbackend.PaneStream, error) {
	return nil, sessionbackend.ErrUnsupported
}
func (f *fakeSessionBackend) ClaimControl(_ context.Context, _ sessionbackend.Target, _ string) (sessionbackend.ControlLease, error) {
	return sessionbackend.ControlLease{}, sessionbackend.ErrUnsupported
}
func (f *fakeSessionBackend) ReleaseControl(_ context.Context, _ sessionbackend.Target, _ string, _ uint64) error {
	return sessionbackend.ErrUnsupported
}
func (f *fakeSessionBackend) WriteInput(_ context.Context, _ sessionbackend.Target, _ uint64, _ []byte) error {
	return sessionbackend.ErrUnsupported
}
func (f *fakeSessionBackend) Submit(_ context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.submitErr != nil {
		return sessionbackend.SubmitReceipt{}, f.submitErr
	}
	if _, ok := f.states[target.SessionID]; !ok {
		return sessionbackend.SubmitReceipt{}, sessionbackend.ErrSessionNotFound
	}
	f.submits = append(f.submits, submittedCall{Target: target, Req: req})
	return sessionbackend.SubmitReceipt{RequestID: req.RequestID, Accepted: true, At: time.Now()}, nil
}
func (f *fakeSessionBackend) Resize(_ context.Context, _ sessionbackend.Target, _ uint64, _, _ uint16) error {
	return sessionbackend.ErrUnsupported
}
func (f *fakeSessionBackend) MoveCursor(_ context.Context, _ sessionbackend.Target, _ uint64, _, _ int) error {
	return sessionbackend.ErrUnsupported
}
func (f *fakeSessionBackend) Capture(ctx context.Context, target sessionbackend.Target, _ sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	f.mu.Lock()
	f.captureCalls[target.SessionID]++
	hook := f.onCapture
	f.mu.Unlock()
	if hook != nil {
		if res, err, handled := hook(ctx, target.SessionID); handled {
			return res, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if capRes, ok := f.captures[target.SessionID]; ok {
		return capRes, nil
	}
	return sessionbackend.CaptureResult{}, sessionbackend.ErrUnsupported
}

func (f *fakeSessionBackend) setState(sessionID string, st sessionbackend.SessionState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[sessionID] = st
}

func (f *fakeSessionBackend) setCapture(sessionID string, capRes sessionbackend.CaptureResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captures[sessionID] = capRes
}

func (f *fakeSessionBackend) captureCount(sessionID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.captureCalls[sessionID]
}

func (f *fakeSessionBackend) submitCallsFor(sessionID string) []submittedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []submittedCall
	for _, c := range f.submits {
		if c.Target.SessionID == sessionID {
			out = append(out, c)
		}
	}
	return out
}

type gatewaySyncCall struct {
	executor string
	model    string
}

type fakeGatewaySyncer struct {
	mu          sync.Mutex
	calls       []gatewaySyncCall
	err         error
	resolveFunc func(executor, model string) string
}

func (g *fakeGatewaySyncer) PrepareLaunch(_ context.Context, executor, model string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, gatewaySyncCall{executor: executor, model: model})
	return g.err
}

type fakeResolvingGatewaySyncer struct {
	fakeGatewaySyncer
}

func (g *fakeResolvingGatewaySyncer) PrepareLaunchModel(_ context.Context, executor, model string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, gatewaySyncCall{executor: executor, model: model})
	if g.err != nil {
		return model, g.err
	}
	if g.resolveFunc != nil {
		return g.resolveFunc(executor, model), nil
	}
	return model, nil
}

type fakeNativeDriver struct {
	launched []LaunchRequest
	sent     []string
	stopped  []string
	obs      RuntimeObservation
}

func (n *fakeNativeDriver) Launch(_ context.Context, req LaunchRequest) (string, error) {
	n.launched = append(n.launched, req)
	return "native-sess-1", nil
}
func (n *fakeNativeDriver) SendText(_ context.Context, sessionID, _, text string) error {
	n.sent = append(n.sent, sessionID+":"+text)
	return nil
}
func (n *fakeNativeDriver) Observe(_ context.Context, _ string) (RuntimeObservation, error) {
	return n.obs, nil
}
func (n *fakeNativeDriver) Stop(_ context.Context, sessionID string) error {
	n.stopped = append(n.stopped, sessionID)
	return nil
}

func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			out[k] = v
		}
	}
	return out
}

func TestTerminalDriverLaunchAllFrameworksAndEnv(t *testing.T) {
	// Isolate PATH/HOME so binaries fall back deterministically to canonical names.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	cases := []struct {
		executor      string
		model         string
		wantSubstrs   []string
		notWantSubstr string
	}{
		{
			executor: "claude",
			model:    "claude-sonnet-4-5",
			wantSubstrs: []string{
				"cd '/workspace/demo' && ",
				"claude --model claude-sonnet-4-5 --dangerously-skip-permissions",
				`"$(cat '`,
			},
		},
		{
			executor: "codex",
			model:    "gpt-5-codex",
			wantSubstrs: []string{
				"cd '/workspace/demo' && ",
				"codex -m gpt-5-codex --dangerously-bypass-approvals-and-sandbox",
				`"$(cat '`,
			},
		},
		{
			executor: "mcode",
			model:    "custom_provider:roami_gw/roami-default",
			wantSubstrs: []string{
				"cd '/workspace/demo' && ",
				"mcode --model custom_provider:roami_gw/roami-default -- ",
				`"$(cat '`,
			},
		},
		{
			executor: "opencode",
			model:    "roami_gw/roami-default",
			wantSubstrs: []string{
				"cd '/workspace/demo' && ",
				`OPENCODE_CONFIG_CONTENT='{"model":"roami_gw/roami-default"}'`,
				"opencode --auto --prompt",
				`"$(cat '`,
			},
		},
		{
			executor: "pi",
			model:    "gpt-5",
			wantSubstrs: []string{
				"cd '/workspace/demo' && ",
				`pi --model gpt-5 -- "$(cat '`,
			},
		},
		{
			executor: "antigravity",
			model:    "gemini-2.5-pro",
			wantSubstrs: []string{
				"cd '/workspace/demo' && ",
				"agy --model gemini-2.5-pro --dangerously-skip-permissions --prompt-interactive",
				`"$(cat '`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.executor, func(t *testing.T) {
			backend := newFakeSessionBackend()
			gw := &fakeGatewaySyncer{}
			promptDir := t.TempDir()
			drv := NewTerminalDriver(TerminalDriverConfig{
				Backend:    backend,
				Gateway:    gw,
				SwarmSock:  "/tmp/roami/swarm-v2.sock",
				APIBaseURL: "http://127.0.0.1:41155",
				PromptDir:  promptDir,
			})

			req := LaunchRequest{
				SwarmID:    "sw-a7k9m2p4",
				SwarmName:  "Roami 团队",
				ProjectID:  "proj-42",
				ProjectDir: "/workspace/demo",
				Member: Member{
					ID:       "mem-01",
					Name:     "数据分析",
					Role:     RoleMember,
					Mission:  "每日汇总渠道指标并同步结论。",
					Executor: tc.executor,
					Model:    tc.model,
				},
				Teammates: []string{"Main", "数据分析", "内容策划"},
			}

			sid, err := drv.Launch(context.Background(), req)
			if err != nil {
				t.Fatalf("Launch(%s) failed: %v", tc.executor, err)
			}
			if sid == "" {
				t.Fatalf("Launch(%s) returned empty session id", tc.executor)
			}
			if len(gw.calls) != 1 || gw.calls[0].executor != tc.executor || gw.calls[0].model != tc.model {
				t.Fatalf("GatewaySyncer calls = %+v, want [{%s %s}]", gw.calls, tc.executor, tc.model)
			}
			if len(backend.created) != 1 {
				t.Fatalf("backend.Create calls = %d, want 1", len(backend.created))
			}

			spec := backend.created[0]
			if spec.Exe != "/bin/sh" || len(spec.Args) != 2 || spec.Args[0] != "-c" {
				t.Fatalf("unexpected shell invocation: exe=%q args=%q", spec.Exe, spec.Args)
			}
			cmd := spec.Args[1]
			for _, sub := range tc.wantSubstrs {
				if !strings.Contains(cmd, sub) {
					t.Errorf("command %q missing %q", cmd, sub)
				}
			}

			env := envMap(spec.Env)
			if env["ROAMI_SWARM_ID"] != "sw-a7k9m2p4" {
				t.Errorf("ROAMI_SWARM_ID = %q", env["ROAMI_SWARM_ID"])
			}
			if env["ROAMI_MEMBER_ID"] != "mem-01" {
				t.Errorf("ROAMI_MEMBER_ID = %q", env["ROAMI_MEMBER_ID"])
			}
			if env["ROAMI_PROJECT_ID"] != "proj-42" {
				t.Errorf("ROAMI_PROJECT_ID = %q", env["ROAMI_PROJECT_ID"])
			}
			if env["ROAMI_SWARM_SOCK"] != "/tmp/roami/swarm-v2.sock" {
				t.Errorf("ROAMI_SWARM_SOCK = %q", env["ROAMI_SWARM_SOCK"])
			}
			if env["ROAMI_SWARM_API"] != "http://127.0.0.1:41155" {
				t.Errorf("ROAMI_SWARM_API = %q", env["ROAMI_SWARM_API"])
			}

			// Verify minimal bootstrap prompt file was written and contains key identity fields.
			entries, err := os.ReadDir(promptDir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("expected 1 prompt file in %s, got %d (err=%v)", promptDir, len(entries), err)
			}
			raw, err := os.ReadFile(filepath.Join(promptDir, entries[0].Name()))
			if err != nil {
				t.Fatal(err)
			}
			promptText := string(raw)
			for _, want := range []string{"sw-a7k9m2p4", "mem-01", "数据分析", "每日汇总渠道指标并同步结论。"} {
				if !strings.Contains(promptText, want) {
					t.Errorf("prompt file missing %q: %s", want, promptText)
				}
			}

			// Stopping cleans up the prompt file.
			if err := drv.Stop(context.Background(), sid); err != nil {
				t.Fatalf("Stop(%s) failed: %v", sid, err)
			}
			entries, _ = os.ReadDir(promptDir)
			if len(entries) != 0 {
				t.Errorf("expected prompt file cleanup on Stop, remaining=%d", len(entries))
			}
		})
	}
}

func TestTerminalDriverNativeAndUnsupportedExecutor(t *testing.T) {
	backend := newFakeSessionBackend()
	drv := NewTerminalDriver(TerminalDriverConfig{Backend: backend})

	baseReq := LaunchRequest{
		SwarmID:    "sw-12345678",
		SwarmName:  "Test",
		ProjectDir: "/tmp/proj",
		Member:     Member{ID: "m1", Name: "Main", Role: RoleMain},
	}

	// Unsupported executor -> ErrInvalid
	badReq := baseReq
	badReq.Member.Executor = "unknown-cli"
	if _, err := drv.Launch(context.Background(), badReq); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown executor, got %v", err)
	}

	// Native without injected bridge -> ErrLaunchFailed
	nativeReq := baseReq
	nativeReq.Member.Executor = "native"
	if _, err := drv.Launch(context.Background(), nativeReq); !errors.Is(err, ErrLaunchFailed) {
		t.Fatalf("expected ErrLaunchFailed for unbridged native executor, got %v", err)
	}

	// Native with injected bridge -> delegates Launch / SendText / Observe / Stop
	nativeBridge := &fakeNativeDriver{obs: RuntimeObservation{State: StateIdle}}
	bridged := NewTerminalDriver(TerminalDriverConfig{
		Backend:      backend,
		NativeDriver: nativeBridge,
	})
	sid, err := bridged.Launch(context.Background(), nativeReq)
	if err != nil || sid != "native-sess-1" {
		t.Fatalf("bridged native Launch = (%q, %v)", sid, err)
	}
	if err := bridged.SendText(context.Background(), sid, "req-1", "hello"); err != nil {
		t.Fatalf("bridged native SendText: %v", err)
	}
	obs, err := bridged.Observe(context.Background(), sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("bridged native Observe = (%+v, %v)", obs, err)
	}
	if err := bridged.Stop(context.Background(), sid); err != nil {
		t.Fatalf("bridged native Stop: %v", err)
	}
	if len(nativeBridge.stopped) != 1 || nativeBridge.stopped[0] != sid {
		t.Fatalf("expected native bridge Stop call, got %+v", nativeBridge.stopped)
	}
}

func TestMCodeLaunchTriggersGatewaySyncAndResolvesModel(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	ctx := context.Background()

	// 1. Verify TerminalDriver triggers GatewaySyncer.PrepareLaunch for mcode.
	t.Run("plain GatewaySyncer", func(t *testing.T) {
		backend := newFakeSessionBackend()
		gw := &fakeGatewaySyncer{}
		drv := NewTerminalDriver(TerminalDriverConfig{
			Backend:   backend,
			Gateway:   gw,
			PromptDir: t.TempDir(),
		})
		sid, err := drv.Launch(ctx, LaunchRequest{
			SwarmID:    "sw-mcode001",
			SwarmName:  "测试团队",
			ProjectDir: "/workspace/proj",
			Member: Member{
				ID:       "mem-mcode",
				Name:     "执行员",
				Role:     RoleMember,
				Executor: "mcode",
				Model:    "roami-default",
			},
		})
		if err != nil || sid == "" {
			t.Fatalf("mcode Launch failed: sid=%q err=%v", sid, err)
		}
		if len(gw.calls) != 1 || gw.calls[0].executor != "mcode" || gw.calls[0].model != "roami-default" {
			t.Fatalf("expected GatewaySyncer.PrepareLaunch(mcode, roami-default), got %+v", gw.calls)
		}
	})

	// 2. Verify ProviderGatewaySyncer routes mcode to EnsureMCodeGatewayLaunchConfig,
	// resolves custom_provider:* into the CLI command, and never blocks on optional failures.
	t.Run("ProviderGatewaySyncer mcode resolution and non-blocking pre-sync", func(t *testing.T) {
		store := agentproviders.NewStore(t.TempDir())
		syncer := NewProviderGatewaySyncer(store)
		if syncer.ensureMCode == nil {
			t.Fatalf("expected ensureMCode to be wired to store.EnsureMCodeGatewayLaunchConfig")
		}

		mcodeCalls := 0
		wantModel := "custom_provider:roami_gw01/roami-default"
		syncer.ensureMCode = func(_ context.Context, model string) (string, error) {
			mcodeCalls++
			if model == "roami-default" {
				return wantModel, nil
			}
			return model, errors.New("simulated non-fatal config sync error")
		}

		hookCalls := 0
		syncer.WithPreLaunchHook(func(_ context.Context, _, _ string) error {
			hookCalls++
			return errors.New("optional pre-sync unavailable")
		})

		backend := newFakeSessionBackend()
		drv := NewTerminalDriver(TerminalDriverConfig{
			Backend:   backend,
			Gateway:   syncer,
			PromptDir: t.TempDir(),
		})

		sid, err := drv.Launch(ctx, LaunchRequest{
			SwarmID:    "sw-mcode002",
			SwarmName:  "测试团队",
			ProjectDir: "/workspace/proj",
			Member: Member{
				ID:       "mem-mcode",
				Name:     "执行员",
				Role:     RoleMember,
				Executor: "mcode",
				Model:    "roami-default",
			},
		})
		if err != nil || sid == "" {
			t.Fatalf("mcode Launch failed: sid=%q err=%v", sid, err)
		}
		if mcodeCalls != 1 {
			t.Fatalf("expected ensureMCode called once, got %d", mcodeCalls)
		}
		if hookCalls != 1 {
			t.Fatalf("expected optional pre-launch hook called once, got %d", hookCalls)
		}
		cmd := backend.created[0].Args[1]
		if !strings.Contains(cmd, "--model "+wantModel+" -- ") {
			t.Fatalf("expected resolved gateway model %q in command, got %q", wantModel, cmd)
		}

		// Non-fatal mcode sync error must never block launch; provider/model passes through,
		// while bare opaque IDs without "/" are dropped so mcode falls back to defaultModel.
		if resolved, err := syncer.PrepareLaunchModel(ctx, "mcode", "minimax/fallback-model"); err != nil || resolved != "minimax/fallback-model" {
			t.Fatalf("expected non-blocking provider/model fallback on sync error, got (%q, %v)", resolved, err)
		}
		if resolved, err := syncer.PrepareLaunchModel(ctx, "mcode", "8262b57d-14d7-46c6-a394-97ecdd0c0d21"); err != nil || resolved != "" {
			t.Fatalf("expected unresolved opaque UUID dropped for mcode, got (%q, %v)", resolved, err)
		}
		if resolved, err := syncer.PrepareLaunchModel(ctx, "codex", "8262b57d-14d7-46c6-a394-97ecdd0c0d21"); err != nil || resolved != "" {
			t.Fatalf("expected unresolved opaque UUID dropped for codex, got (%q, %v)", resolved, err)
		}

		// Gateway catalog UUID resolves to published roami.gateway/... before ensureMCode runs.
		const uuidModel = "8262b57d-14d7-46c6-a394-97ecdd0c0d21"
		const publishedPool = "roami.gateway/local/node/gateway/pool/workbuddy/674a4676"
		const resolvedCustom = "custom_provider:roami_demo/" + publishedPool
		uuidSyncer := NewProviderGatewaySyncer(store).WithPublishedModelResolver(func(_ context.Context, model string) string {
			if model == uuidModel {
				return publishedPool
			}
			return model
		})
		uuidSyncer.ensureMCode = func(_ context.Context, model string) (string, error) {
			if model == publishedPool {
				return resolvedCustom, nil
			}
			return model, errors.New("unexpected model")
		}
		if resolved, err := uuidSyncer.PrepareLaunchModel(ctx, "mcode", uuidModel); err != nil || resolved != resolvedCustom {
			t.Fatalf("expected UUID resolved through published catalog + ensureMCode, got (%q, %v)", resolved, err)
		}

		// When PrepareLaunchModel drops an unresolved UUID to "", Launch must omit --model instead of reverting to raw UUID.
		dropBackend := newFakeSessionBackend()
		dropSyncer := NewProviderGatewaySyncer(store)
		dropSyncer.ensureMCode = func(_ context.Context, model string) (string, error) {
			return model, errors.New("gateway offline")
		}
		dropDrv := NewTerminalDriver(TerminalDriverConfig{
			Backend:   dropBackend,
			Gateway:   dropSyncer,
			PromptDir: t.TempDir(),
		})
		if _, err := dropDrv.Launch(ctx, LaunchRequest{
			SwarmID:    "sw-mcode003",
			SwarmName:  "测试团队",
			ProjectDir: "/workspace/proj",
			Member: Member{
				ID:       "mem-uuid-drop",
				Name:     "执行员",
				Role:     RoleMember,
				Executor: "mcode",
				Model:    uuidModel,
			},
		}); err != nil {
			t.Fatalf("Launch with unresolved UUID failed: %v", err)
		}
		dropCmd := dropBackend.created[0].Args[1]
		if strings.Contains(dropCmd, "--model") || strings.Contains(dropCmd, uuidModel) {
			t.Fatalf("expected unresolved UUID omitted from launch command, got %q", dropCmd)
		}

		// Optional pre-sync for all other frameworks never fails.
		for _, kind := range []string{"claude", "codex", "opencode", "pi", "antigravity", "native"} {
			if err := syncer.PrepareLaunch(ctx, kind, "some-model"); err != nil {
				t.Errorf("PrepareLaunch(%s) should not fail on optional pre-sync, got %v", kind, err)
			}
		}

		// Real store call must never fail launch even if mcode config dir is unavailable.
		realSyncer := NewProviderGatewaySyncer(store)
		if err := realSyncer.PrepareLaunch(ctx, "mcode", "roami-default"); err != nil {
			t.Errorf("realSyncer.PrepareLaunch(mcode) should not block launch, got %v", err)
		}
	})
}

func TestConsecutiveFrameworkHotSwitchStopAndLaunch(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	backend := newFakeSessionBackend()
	gw := &fakeResolvingGatewaySyncer{
		fakeGatewaySyncer: fakeGatewaySyncer{
			resolveFunc: func(executor, model string) string {
				if executor == "mcode" && model == "roami-default" {
					return "custom_provider:roami_demo/roami-default"
				}
				return model
			},
		},
	}
	promptDir := t.TempDir()
	drv := NewTerminalDriver(TerminalDriverConfig{
		Backend:   backend,
		Gateway:   gw,
		SwarmSock: "/tmp/swarm.sock",
		PromptDir: promptDir,
	})
	ctx := context.Background()

	steps := []struct {
		executor string
		model    string
		wantBin  string
	}{
		{"claude", "claude-opus-4", "claude --model claude-opus-4"},
		{"codex", "gpt-5-codex", "codex -m gpt-5-codex"},
		{"mcode", "roami-default", "mcode --model custom_provider:roami_demo/roami-default -- "},
	}

	var prevSession string
	for i, step := range steps {
		if prevSession != "" {
			if err := drv.Stop(ctx, prevSession); err != nil {
				t.Fatalf("step %d Stop(%s): %v", i, prevSession, err)
			}
			// Idempotent stop on already-closed session must succeed.
			if err := drv.Stop(ctx, prevSession); err != nil {
				t.Fatalf("step %d duplicate Stop(%s) should succeed, got %v", i, prevSession, err)
			}
		}

		sid, err := drv.Launch(ctx, LaunchRequest{
			SwarmID:    "sw-switch01",
			SwarmName:  "热切换测试",
			ProjectDir: "/workspace/shared",
			Member: Member{
				ID:       "mem-main",
				Name:     "Main",
				Role:     RoleMain,
				Mission:  "统筹推进任务。",
				Executor: step.executor,
				Model:    step.model,
			},
		})
		if err != nil {
			t.Fatalf("step %d Launch(%s): %v", i, step.executor, err)
		}
		if sid == prevSession {
			t.Fatalf("step %d expected a fresh session ID, got %q", i, sid)
		}
		cmd := backend.created[i].Args[1]
		if !strings.Contains(cmd, step.wantBin) {
			t.Errorf("step %d command %q missing %q", i, cmd, step.wantBin)
		}
		prevSession = sid
	}

	if len(backend.created) != 3 {
		t.Fatalf("expected 3 created sessions across claude->codex->mcode, got %d", len(backend.created))
	}
	if len(gw.calls) != 3 || gw.calls[2].executor != "mcode" {
		t.Fatalf("expected 3 gateway sync calls ending with mcode, got %+v", gw.calls)
	}
}

func TestObserveSilenceThresholdsPostSendGraceAndSubprocessFallback(t *testing.T) {
	backend := newFakeSessionBackend()
	currentTime := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	drv := NewTerminalDriver(TerminalDriverConfig{
		Backend:              backend,
		IdleSilenceThreshold: 12 * time.Second,
		MaxSubprocessSilence: 60 * time.Second,
		PostSendGrace:        5 * time.Second,
		PromptDir:            t.TempDir(),
		Now:                  func() time.Time { return currentTime },
	})
	ctx := context.Background()

	sid, err := drv.Launch(ctx, LaunchRequest{
		SwarmID:    "sw-obs12345",
		SwarmName:  "ObserveTest",
		ProjectDir: "/workspace/obs",
		Member: Member{
			ID:       "mem-1",
			Name:     "Worker",
			Executor: "claude",
		},
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}

	// 1. Active output 5s ago -> StateWorking.
	backend.setState(sid, sessionbackend.SessionState{
		SessionID:      sid,
		Status:         sessionbackend.StatusAlive,
		PID:            1001,
		PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 1001}},
		LastActivityAt: currentTime.Add(-5 * time.Second),
	})
	obs, err := drv.Observe(ctx, sid)
	if err != nil || obs.State != StateWorking {
		t.Fatalf("5s silence: got (%+v, %v), want working", obs, err)
	}

	// 2. Quiet for 12s with only root pane process -> StateIdle.
	backend.setState(sid, sessionbackend.SessionState{
		SessionID:      sid,
		Status:         sessionbackend.StatusAlive,
		PID:            1001,
		PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 1001}},
		LastActivityAt: currentTime.Add(-12 * time.Second),
	})
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("12s silence: got (%+v, %v), want idle", obs, err)
	}

	// 3. SendText uses BracketedPaste + SubmitEnter and enforces 5s anti-race grace even if Waiting=true.
	if err := drv.SendText(ctx, sid, "req-42", "请汇报进展"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if len(backend.submits) != 1 {
		t.Fatalf("expected 1 Submit call, got %d", len(backend.submits))
	}
	sub := backend.submits[0].Req
	if !sub.BracketedPaste || !sub.SubmitEnter || sub.RequestID != "req-42" || sub.Payload != "请汇报进展" {
		t.Fatalf("unexpected SubmitReq: %+v", sub)
	}
	backend.setState(sid, sessionbackend.SessionState{
		SessionID:      sid,
		Status:         sessionbackend.StatusAlive,
		Waiting:        true,
		PID:            1001,
		PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 1001}},
		LastActivityAt: currentTime.Add(-30 * time.Second),
	})
	currentTime = currentTime.Add(3 * time.Second)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateWorking {
		t.Fatalf("3s after SendText (within 5s grace): got (%+v, %v), want working", obs, err)
	}

	// 4. After 5s grace expires, Waiting=true returns StateIdle immediately.
	currentTime = currentTime.Add(3 * time.Second) // total 6s after SendText
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("6s after SendText with Waiting=true: got (%+v, %v), want idle", obs, err)
	}

	// 5. Active child process holds StateWorking past 12s (e.g. 25s)...
	backend.setState(sid, sessionbackend.SessionState{
		SessionID: sid,
		Status:    sessionbackend.StatusAlive,
		PID:       1001,
		PaneProcesses: []sessionbackend.PaneProcess{
			{PaneID: "p1", PID: 1001},
			{PaneID: "p1", PID: 2048},
		},
		LastActivityAt: currentTime.Add(-25 * time.Second),
	})
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateWorking {
		t.Fatalf("25s silence with active child process: got (%+v, %v), want working", obs, err)
	}

	// 6. ...but 60s silence fallback caps it back to StateIdle so it never hangs forever.
	backend.setState(sid, sessionbackend.SessionState{
		SessionID: sid,
		Status:    sessionbackend.StatusAlive,
		PID:       1001,
		PaneProcesses: []sessionbackend.PaneProcess{
			{PaneID: "p1", PID: 1001},
			{PaneID: "p1", PID: 2048},
		},
		LastActivityAt: currentTime.Add(-60 * time.Second),
	})
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("60s silence fallback with active child process: got (%+v, %v), want idle", obs, err)
	}

	// 7. StatusExited -> StateOffline with exit code preserved.
	exitCode := 137
	backend.setState(sid, sessionbackend.SessionState{
		SessionID: sid,
		Status:    sessionbackend.StatusExited,
		ExitCode:  &exitCode,
	})
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateOffline || obs.ExitCode == nil || *obs.ExitCode != 137 {
		t.Fatalf("StatusExited: got (%+v, %v), want offline exit=137", obs, err)
	}

	// 8. Running=true without extra PaneProcesses must still idle at 12s (not degrade to 60s).
	backend.setState(sid, sessionbackend.SessionState{
		SessionID:      sid,
		Status:         sessionbackend.StatusAlive,
		Running:        true,
		Waiting:        false,
		PID:            1001,
		PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 1001}},
		LastActivityAt: currentTime.Add(-12 * time.Second),
	})
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("12s silence with Running=true and no child process: got (%+v, %v), want idle", obs, err)
	}

	// 9. Zero LastActivityAt and zero CreatedAt use local first-observed fallback instead of hanging forever.
	backend.setState(sid, sessionbackend.SessionState{
		SessionID:     sid,
		Status:        sessionbackend.StatusAlive,
		PID:           1001,
		PaneProcesses: []sessionbackend.PaneProcess{{PaneID: "p1", PID: 1001}},
	})
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateWorking {
		t.Fatalf("zero timestamps first observe: got (%+v, %v), want working", obs, err)
	}
	currentTime = currentTime.Add(12 * time.Second)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("zero timestamps after 12s: got (%+v, %v), want idle", obs, err)
	}

	// 10. Missing session -> StateOffline without error.
	obs, err = drv.Observe(ctx, "non-existent-session")
	if err != nil || obs.State != StateOffline {
		t.Fatalf("missing session: got (%+v, %v), want offline nil err", obs, err)
	}
}

func TestPiDashPrefixedPromptAndStopCleansPromptAfterClose(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	backend := newFakeSessionBackend()
	promptDir := t.TempDir()
	drv := NewTerminalDriver(TerminalDriverConfig{
		Backend:   backend,
		PromptDir: promptDir,
	})
	ctx := context.Background()

	sid, err := drv.Launch(ctx, LaunchRequest{
		SwarmID:       "sw-pi0001",
		SwarmName:     "Pi Team",
		ProjectDir:    "/workspace/it's $(safe) dir",
		BootstrapText: "--starts-with-dash prompt with `backticks` and $(subshell)",
		Member: Member{
			ID:       "mem-pi",
			Name:     "PiWorker",
			Role:     RoleMember,
			Executor: "pi",
			Model:    "gpt-5",
		},
	})
	if err != nil {
		t.Fatalf("Launch(pi): %v", err)
	}
	cmd := backend.created[0].Args[1]
	if !strings.Contains(cmd, ` -- "$(cat '`) {
		t.Fatalf("pi command must separate prompt with -- before $(cat ...), got %q", cmd)
	}
	if !strings.Contains(cmd, `cd '/workspace/it'\''s $(safe) dir' && `) {
		t.Fatalf("workdir not safely single-quoted in %q", cmd)
	}

	entries, err := os.ReadDir(promptDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 prompt file, got %d (err=%v)", len(entries), err)
	}
	promptPath := filepath.Join(promptDir, entries[0].Name())

	// If backend.Close fails, prompt file must not be deleted prematurely.
	backend.closeErr = errors.New("temporary close failure")
	if err := drv.Stop(ctx, sid); err == nil {
		t.Fatalf("expected Stop to surface non-NotFound Close error")
	}
	if _, statErr := os.Stat(promptPath); statErr != nil {
		t.Fatalf("prompt file should remain when Close fails: %v", statErr)
	}

	// When backend.Close succeeds, prompt file must still exist during Close and be deleted after.
	backend.closeErr = nil
	existedDuringClose := false
	backend.onClose = func(_ string) {
		if _, statErr := os.Stat(promptPath); statErr == nil {
			existedDuringClose = true
		}
	}
	if err := drv.Stop(ctx, sid); err != nil {
		t.Fatalf("Stop(%s): %v", sid, err)
	}
	if !existedDuringClose {
		t.Fatalf("expected prompt file to still exist while backend.Close was executing")
	}
	if _, statErr := os.Stat(promptPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected prompt file to be deleted after Stop completes, statErr=%v", statErr)
	}
}

func TestBootstrapPromptInboxAndIdleTickFormatting(t *testing.T) {
	req := LaunchRequest{
		SwarmID:    "sw-a7k9m2p4",
		SwarmName:  "Roami 宣传",
		ProjectID:  "proj-roami",
		ProjectDir: "/home/ai/codes/roami-promo",
		Member: Member{
			ID:      "mem-x01",
			Name:    "X维护",
			Role:    RoleMember,
			Mission: "每日围绕 Roami 核心亮点撰写并排期推文，记录互动数据。",
		},
		Teammates: []string{"Main", "X维护", "B站维护", "数据分析", "Main"},
	}

	prompt := BuildBootstrapPrompt(req)
	runeLen := utf8.RuneCountInString(prompt)
	if runeLen < 200 || runeLen > 500 {
		t.Errorf("bootstrap prompt rune length = %d, want compact ~350 chars (200..500):\n%s", runeLen, prompt)
	}
	for _, want := range []string{
		"Roami 宣传",
		"sw-a7k9m2p4",
		"X维护",
		"mem-x01",
		"member",
		"Main、B站维护、数据分析",
		"/home/ai/codes/roami-promo",
		"每日围绕 Roami 核心亮点撰写并排期推文，记录互动数据。",
		"roami swarm tasks --mine",
		"roami swarm inbox --unread",
		"roami swarm say",
		"roami swarm submit",
		"roami swarm cron",
		"roami okr",
		"@human",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("bootstrap prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "作为 Main") {
		t.Errorf("non-main member prompt should not include Main skill hint:\n%s", prompt)
	}

	mainReq := req
	mainReq.Member = Member{
		ID:      "mem-main",
		Name:    "Main",
		Role:    RoleMain,
		Mission: "统筹团队分工与每日推进。",
	}
	mainPrompt := BuildBootstrapPrompt(mainReq)
	for _, want := range []string{"作为 Main", "swarm Skill", "okr-dashboard Skill", "roami swarm", "roami okr"} {
		if !strings.Contains(mainPrompt, want) {
			t.Errorf("main bootstrap prompt missing %q:\n%s", want, mainPrompt)
		}
	}

	if got := BuildInboxDeliveryText(nil); got != "" {
		t.Errorf("empty inbox should return empty string, got %q", got)
	}
	delivery := BuildInboxDeliveryText([]Message{
		{ID: 10, Kind: MsgGroup, AuthorKind: AuthorHuman, AuthorName: "主人", Body: "@X维护 今天重点推多框架热切换"},
		{ID: 11, Kind: MsgDirect, AuthorKind: AuthorMember, AuthorName: "Main", Body: "草稿放 materials/post.md"},
	})
	for _, want := range []string{"2 条", "[群聊] 主人", "[私信] Main", "materials/post.md", "roami swarm say"} {
		if !strings.Contains(delivery, want) {
			t.Errorf("inbox delivery text missing %q:\n%s", want, delivery)
		}
	}

	if got := BuildIdleTickText(IdleTickSummary{MemberName: "X维护"}); got != "" {
		t.Errorf("empty idle tick summary should stay silent, got %q", got)
	}
	tick := BuildIdleTickText(IdleTickSummary{
		MemberName:     "X维护",
		MissionChanged: true,
		MissionVersion: 3,
		OpenTasks: []Task{
			{ID: "t-1", Title: "整理本周数据", Status: TaskDoing},
			{ID: "t-2", Title: "准备周五发布稿", Status: TaskTodo},
		},
		UnreadCount: 2,
	})
	for _, want := range []string{"X维护", "v3", "2 项未完成任务", "[doing] 整理本周数据", "2 条未读消息"} {
		if !strings.Contains(tick, want) {
			t.Errorf("idle tick text missing %q:\n%s", want, tick)
		}
	}

	if !strings.Contains(SwarmSkillMarkdown, "roami swarm") || !strings.Contains(SwarmSkillMarkdown, "roami okr") {
		t.Errorf("SwarmSkillMarkdown missing expected CLI quick reference")
	}
}

func TestObserveMCodeIdleTransitionWithRedrawsBlinkingCursorAndResize(t *testing.T) {
	backend := newFakeSessionBackend()
	currentTime := time.Date(2026, 12, 18, 0, 30, 0, 0, time.UTC)
	drv := NewTerminalDriver(TerminalDriverConfig{
		Backend:              backend,
		IdleSilenceThreshold: 12 * time.Second,
		MaxSubprocessSilence: 60 * time.Second,
		PostSendGrace:        5 * time.Second,
		PromptDir:            t.TempDir(),
		Now:                  func() time.Time { return currentTime },
	})
	ctx := context.Background()

	sid, err := drv.Launch(ctx, LaunchRequest{
		SwarmID:    "sw-63020cb635af47eeb76d1025a865aa56",
		SwarmName:  "Roami 宣传",
		ProjectDir: "/workspace/roami-promo",
		Member: Member{
			ID:       "mem-main",
			Name:     "Main",
			Role:     RoleMain,
			Executor: "mcode",
		},
	})
	if err != nil {
		t.Fatalf("Launch(mcode): %v", err)
	}

	setLive := func(rawAct time.Time, screen string, cols, rows uint16) {
		backend.setState(sid, sessionbackend.SessionState{
			SessionID:      sid,
			Status:         sessionbackend.StatusAlive,
			PID:            4201,
			PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 4201}},
			LastActivityAt: rawAct,
		})
		backend.setCapture(sid, sessionbackend.CaptureResult{
			Text: screen,
			Mode: sessionbackend.TerminalMode{Cols: cols, Rows: rows, AltScreen: true},
		})
	}

	// 1. Active turn with streaming output and busy indicator -> StateWorking.
	setLive(currentTime, "Drafting #699...\n⠋ Thinking... (2s)\nesc to interrupt\n", 220, 50)
	obs, err := drv.Observe(ctx, sid)
	if err != nil || obs.State != StateWorking {
		t.Fatalf("active turn: got (%+v, %v), want working", obs, err)
	}

	// 2. Turn finishes cleanly at t+10s and returns to idle mcode prompt.
	currentTime = currentTime.Add(10 * time.Second)
	turnFinishedAt := currentTime
	setLive(turnFinishedAt, "Posted #699 cleanly.\n────────────────────\n❯ █\nmcode · 00:30:10 · ? for shortcuts\n", 220, 50)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateWorking {
		t.Fatalf("just finished turn (0s quiet): got (%+v, %v), want working", obs, err)
	}

	// 3. Periodic cursor blink + status clock ticks keep bumping roami-term LastActivityAt every 2s.
	for step := 1; step <= 5; step++ {
		currentTime = currentTime.Add(2 * time.Second) // +2, +4, +6, +8, +10s after turn finish
		cursor := "█"
		if step%2 == 1 {
			cursor = " "
		}
		screen := "Posted #699 cleanly.\n────────────────────\n❯ " + cursor + "\nmcode · " + currentTime.Format("15:04:05") + " · ? for shortcuts\n"
		setLive(currentTime.Add(-500*time.Millisecond), screen, 220, 50)
		obs, err = drv.Observe(ctx, sid)
		if err != nil || obs.State != StateWorking {
			t.Fatalf("at +%ds after turn finish: got (%+v, %v), want working", step*2, obs, err)
		}
	}

	// 4. At +12s since real content changed, despite raw LastActivityAt being only 500ms ago,
	// runtimeState must transition to StateIdle and report true content LastActivityAt.
	currentTime = currentTime.Add(2 * time.Second) // +12s
	setLive(currentTime.Add(-500*time.Millisecond), "Posted #699 cleanly.\n────────────────────\n❯ █\nmcode · 00:30:22 · ? for shortcuts\n", 220, 50)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("at +12s idle with blinking cursor redraws: got (%+v, %v), want idle", obs, err)
	}
	if !obs.LastActivityAt.Equal(turnFinishedAt) {
		t.Fatalf("LastActivityAt = %v, want true turn finish %v", obs.LastActivityAt, turnFinishedAt)
	}

	// 5. Resizing the terminal pane while idle re-wraps lines but must not falsely flip back to working.
	currentTime = currentTime.Add(3 * time.Second)
	setLive(currentTime, "Posted #699\ncleanly.\n──────────\n❯  \nmcode · 00:30:25 · ? for shortcuts\n", 100, 40)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("resize while idle: got (%+v, %v), want idle", obs, err)
	}

	// 6. Truly silent observations reuse cached screen state without redundant Capture RPCs.
	countBefore := backend.captureCount(sid)
	currentTime = currentTime.Add(5 * time.Second)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("silent confirm observe: got (%+v, %v), want idle", obs, err)
	}
	countAfterConfirm := backend.captureCount(sid)
	currentTime = currentTime.Add(5 * time.Second)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("second silent observe: got (%+v, %v), want idle", obs, err)
	}
	if backend.captureCount(sid) != countAfterConfirm || countAfterConfirm > countBefore+1 {
		t.Fatalf("expected at most 1 confirming capture while silent: before=%d after1=%d after2=%d", countBefore, countAfterConfirm, backend.captureCount(sid))
	}

	// 7. Static busy indicator ("esc to interrupt") holds StateWorking past 12s, but caps at 60s.
	currentTime = currentTime.Add(2 * time.Second)
	busyStart := currentTime
	setLive(busyStart, "Running slow build...\nesc to interrupt\n", 100, 40)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateWorking {
		t.Fatalf("static busy start: got (%+v, %v), want working", obs, err)
	}
	currentTime = busyStart.Add(25 * time.Second)
	setLive(currentTime.Add(-1*time.Second), "Running slow build...\nesc to interrupt\n", 100, 40)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateWorking {
		t.Fatalf("static busy at 25s: got (%+v, %v), want working", obs, err)
	}
	currentTime = busyStart.Add(60 * time.Second)
	setLive(currentTime.Add(-1*time.Second), "Running slow build...\nesc to interrupt\n", 100, 40)
	obs, err = drv.Observe(ctx, sid)
	if err != nil || obs.State != StateIdle {
		t.Fatalf("static busy capped at 60s: got (%+v, %v), want idle", obs, err)
	}
}

func TestServiceMCodeIdleTransitionAutoWakesQueuedMentionsAndDMs(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	paths, err := storage.ResolvePaths(root, root)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	store, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	var mu sync.Mutex
	now := time.Date(2026, 12, 18, 0, 35, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) time.Time {
		mu.Lock()
		now = now.Add(d)
		tNow := now
		mu.Unlock()
		return tNow
	}

	backend := newFakeSessionBackend()
	drv := NewTerminalDriver(TerminalDriverConfig{
		Backend:              backend,
		IdleSilenceThreshold: 12 * time.Second,
		MaxSubprocessSilence: 60 * time.Second,
		PostSendGrace:        5 * time.Second,
		PromptDir:            t.TempDir(),
		Now:                  clock,
	})
	svc := NewService(ServiceOptions{
		Store:  store,
		Driver: drv,
		Now:    clock,
	})

	projectDir := t.TempDir()
	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		ID:         "sw-63020cb635af47eeb76d1025a865aa56",
		Name:       "Roami 宣传",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{ID: "mem-main", Name: "Main", Role: RoleMain, Executor: "mcode", StartNow: true},
			{ID: "mem-worker", Name: "Worker", Role: RoleMember, Executor: "codex", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	mainMember := memberByName(t, snap.Members, "Main")
	workerMember := memberByName(t, snap.Members, "Worker")

	updateMainScreen := func(rawAct time.Time, screen string) {
		backend.setState(mainMember.SessionID, sessionbackend.SessionState{
			SessionID:      mainMember.SessionID,
			Status:         sessionbackend.StatusAlive,
			PID:            5001,
			PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 5001}},
			LastActivityAt: rawAct,
		})
		backend.setCapture(mainMember.SessionID, sessionbackend.CaptureResult{
			Text: screen,
			Mode: sessionbackend.TerminalMode{Cols: 220, Rows: 50, AltScreen: true},
		})
	}

	// Main is actively working on #699.
	updateMainScreen(clock(), "Working on #699...\n⠙ Generating...\nesc to interrupt\n")
	view, err := svc.GetMember(ctx, snap.Swarm.ID, mainMember.ID)
	if err != nil || view.RuntimeState != StateWorking {
		t.Fatalf("Main while working: got (%+v, %v), want working", view, err)
	}

	// Worker sends @Main group message (#708) and DM (#709) while Main is working -> must queue, not interrupt.
	if _, err := svc.SendMessage(ctx, snap.Swarm.ID, SendMessageRequest{
		AuthorMemberID: workerMember.ID,
		Body:           "@Main 请验收 #708 推文草稿",
	}); err != nil {
		t.Fatalf("SendMessage @Main: %v", err)
	}
	if _, err := svc.SendMessage(ctx, snap.Swarm.ID, SendMessageRequest{
		AuthorMemberID:    workerMember.ID,
		RecipientMemberID: mainMember.ID,
		Body:              "补充说明 #709 封面已放 artifacts/",
	}); err != nil {
		t.Fatalf("SendMessage DM: %v", err)
	}
	if got := len(backend.submitCallsFor(mainMember.SessionID)); got != 0 {
		t.Fatalf("working Main must not be interrupted immediately, got %d submits", got)
	}

	// Main finishes #699 and sits idle at the mcode prompt, blinking cursor every 3s.
	finishedAt := advance(4 * time.Second)
	updateMainScreen(finishedAt, "已完成 #699 汇报。\n──────────────────\n❯ █\nmcode · ? for shortcuts\n")
	svc.FlushInboxesOnce(ctx)
	if got := len(backend.submitCallsFor(mainMember.SessionID)); got != 0 {
		t.Fatalf("Main just finished turn (0s quiet), expected 0 submits yet, got %d", got)
	}

	// 3s, 6s, 9s after turn finish: cursor blinks keep LastActivityAt fresh, still within 12s silence.
	for i := 1; i <= 3; i++ {
		tNow := advance(3 * time.Second)
		cursor := " "
		if i%2 == 0 {
			cursor = "█"
		}
		updateMainScreen(tNow.Add(-500*time.Millisecond), "已完成 #699 汇报。\n──────────────────\n❯ "+cursor+"\nmcode · ? for shortcuts\n")
		svc.FlushInboxesOnce(ctx)
		if got := len(backend.submitCallsFor(mainMember.SessionID)); got != 0 {
			t.Fatalf("at +%ds quiet, expected 0 submits yet, got %d", i*3, got)
		}
	}

	// +12s after turn finish: despite raw LastActivityAt being 500ms ago from cursor blink,
	// Main transitions to StateIdle and FlushInboxesOnce automatically delivers both queued messages!
	tIdle := advance(3 * time.Second)
	updateMainScreen(tIdle.Add(-500*time.Millisecond), "已完成 #699 汇报。\n──────────────────\n❯ █\nmcode · ? for shortcuts\n")

	beforeWake, err := svc.GetMember(ctx, snap.Swarm.ID, mainMember.ID)
	if err != nil || beforeWake.RuntimeState != StateIdle || beforeWake.UnreadCount < 2 {
		t.Fatalf("expected Main idle with unread>=2 before flush, got %+v err=%v", beforeWake, err)
	}

	svc.FlushInboxesOnce(ctx)
	submits := backend.submitCallsFor(mainMember.SessionID)
	if len(submits) != 1 {
		t.Fatalf("expected 1 auto-wake batch delivery after idle transition, got %d", len(submits))
	}
	payload := submits[0].Req.Payload
	if !strings.Contains(payload, "#708") || !strings.Contains(payload, "#709") {
		t.Fatalf("expected both #708 and #709 in wake delivery payload, got:\n%s", payload)
	}

	// Immediately after wake delivery (within 5s post-send grace), Main is working again and next flush is a no-op.
	advance(2 * time.Second)
	afterWake, err := svc.GetMember(ctx, snap.Swarm.ID, mainMember.ID)
	if err != nil || afterWake.RuntimeState != StateWorking {
		t.Fatalf("expected Main back to working right after wake delivery, got %+v err=%v", afterWake, err)
	}
	svc.FlushInboxesOnce(ctx)
	if got := len(backend.submitCallsFor(mainMember.SessionID)); got != 1 {
		t.Fatalf("expected no duplicate delivery on subsequent flush, got %d", got)
	}
}

func TestScreenShowsBusyAlignedWithWaitingFixtures(t *testing.T) {
	cases := []struct {
		name    string
		capture string
		busy    bool
	}{
		{"pi working", "── ⠸ Working ──────────\n~/codes/project\n↑46k ↓18k", true},
		{"pi idle", "Result delivered\n~/codes/project\n↑46k ↓18k", false},
		{"opencode running", "Output in progress\nesc interrupt\n", true},
		{"opencode progress bar", "Output in progress\n⬝■■■⬝⬝⬝⬝ esc interrupt      79.8K (8%)  ctrl+p commands\n", true},
		{"opencode progress armed", "Output in progress\n■■⬝⬝⬝ esc again to interrupt      79.8K (8%)\n", true},
		{"opencode interrupt armed", "Output in progress\nesc again to interrupt\n", true},
		{"opencode idle", "Output complete\n~/codes/project\n", false},
		{"historical opencode status", "esc interrupt\n" + strings.Repeat("new output\n", 12), false},
		{"claude esc to interrupt", "Running tool...\nesc to interrupt\n", true},
		{"claude finished summary", "Done.\n✻ Crunched for 17s\n❯ █\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := screenShowsBusy(tc.capture); got != tc.busy {
				t.Fatalf("screenShowsBusy(%q) = %v, want %v", tc.name, got, tc.busy)
			}
		})
	}
}

func TestObserveScreenNormalizationClockChromeAndBusyCap(t *testing.T) {
	ctx := context.Background()
	backend := newFakeSessionBackend()
	currentTime := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	drv := NewTerminalDriver(TerminalDriverConfig{
		Backend:              backend,
		IdleSilenceThreshold: 12 * time.Second,
		MaxSubprocessSilence: 60 * time.Second,
		PostSendGrace:        5 * time.Second,
		PromptDir:            t.TempDir(),
		Now:                  func() time.Time { return currentTime },
	})

	sid := "sw-norm-session"
	setLive := func(rawAct time.Time, screen string) {
		backend.setState(sid, sessionbackend.SessionState{
			SessionID:      sid,
			Status:         sessionbackend.StatusAlive,
			PID:            7001,
			PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 7001}},
			LastActivityAt: rawAct,
		})
		backend.setCapture(sid, sessionbackend.CaptureResult{
			Text: screen,
			Mode: sessionbackend.TerminalMode{Cols: 200, Rows: 45, AltScreen: true},
		})
	}

	// (a) Clock outside last 3 non-empty lines (both HH:MM:SS and HH:MM with 4 footer lines below)
	// must still transition to StateIdle at 12s.
	idleBase := currentTime
	makeClockScreen := func(tNow time.Time, cursor string) string {
		return "Summary ready.\n" +
			"❯ " + cursor + "\n" +
			"status · " + tNow.Format("15:04:05") + " · " + tNow.Format("15:04") + " · main\n" +
			"footer hint 1\n" +
			"footer hint 2\n" +
			"footer hint 3\n" +
			"footer hint 4\n"
	}
	setLive(idleBase, makeClockScreen(idleBase, "█"))
	if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateWorking {
		t.Fatalf("clock baseline: got (%+v, %v), want working", obs, err)
	}
	for step := 1; step <= 5; step++ {
		currentTime = idleBase.Add(time.Duration(step*2) * time.Second)
		cursor := " "
		if step%2 == 0 {
			cursor = "█"
		}
		setLive(currentTime.Add(-200*time.Millisecond), makeClockScreen(currentTime, cursor))
		if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateWorking {
			t.Fatalf("clock outside last 3 lines at +%ds: got (%+v, %v), want working", step*2, obs, err)
		}
	}
	currentTime = idleBase.Add(12 * time.Second)
	setLive(currentTime.Add(-200*time.Millisecond), makeClockScreen(currentTime.Add(time.Minute), "█"))
	if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateIdle {
		t.Fatalf("clock outside last 3 lines at +12s: got (%+v, %v), want idle", obs, err)
	}

	// (b) busy=true with OpenCode esc interrupt + ticking clock + rotating spinner/progress bar
	// stays working past 12s (at 25s) and STILL hits the 60s maxSubprocessSilence cap.
	currentTime = currentTime.Add(5 * time.Second)
	busyStart := currentTime
	spinners := []string{"⠋", "⠙", "⠹", "⠸"}
	bars := []string{"⬝■■■⬝⬝⬝⬝", "■■⬝⬝⬝⬝⬝⬝", "⬝⬝■■■⬝⬝⬝", "⬝⬝⬝■■■⬝⬝"}
	makeBusyScreen := func(i int, elapsedSec int, tNow time.Time) string {
		return "Running OpenCode tool call...\n" +
			spinners[i%len(spinners)] + " Working... (" + time.Duration(elapsedSec*int(time.Second)).String() + ")\n" +
			bars[i%len(bars)] + " esc interrupt      79.8K (8%)  " + tNow.Format("15:04:05") + "\n"
	}
	setLive(busyStart, makeBusyScreen(0, 1, busyStart))
	if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateWorking {
		t.Fatalf("opencode busy start: got (%+v, %v), want working", obs, err)
	}
	for i, sec := range []int{10, 20, 25, 45, 55} {
		currentTime = busyStart.Add(time.Duration(sec) * time.Second)
		setLive(currentTime.Add(-200*time.Millisecond), makeBusyScreen(i+1, sec+1, currentTime))
		if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateWorking {
			t.Fatalf("opencode ticking busy at +%ds: got (%+v, %v), want working", sec, obs, err)
		}
	}
	currentTime = busyStart.Add(60 * time.Second)
	setLive(currentTime.Add(-200*time.Millisecond), makeBusyScreen(6, 61, currentTime))
	if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateIdle {
		t.Fatalf("opencode ticking busy at +60s cap: got (%+v, %v), want idle", obs, err)
	}

	// (c) Ticking chrome line like "✻ Working for 1s" -> "✻ Working for 12s" on an idle screen
	// must not defeat 12s idle detection.
	currentTime = currentTime.Add(5 * time.Second)
	chromeStart := currentTime
	setLive(chromeStart, "Final report written.\n✻ Working for 1s\n❯ █\n")
	if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateWorking {
		t.Fatalf("chrome baseline: got (%+v, %v), want working", obs, err)
	}
	for sec := 3; sec <= 9; sec += 3 {
		currentTime = chromeStart.Add(time.Duration(sec) * time.Second)
		setLive(currentTime.Add(-100*time.Millisecond), "Final report written.\n✻ Working for "+time.Duration(sec*int(time.Second)).String()+"\n❯  \n")
		if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateWorking {
			t.Fatalf("chrome at +%ds: got (%+v, %v), want working", sec, obs, err)
		}
	}
	currentTime = chromeStart.Add(12 * time.Second)
	setLive(currentTime.Add(-100*time.Millisecond), "Final report written.\n✻ Working for 12s\n❯ █\n")
	if obs, err := drv.Observe(ctx, sid); err != nil || obs.State != StateIdle {
		t.Fatalf("chrome ticking at +12s: got (%+v, %v), want idle", obs, err)
	}
}

func TestObserveCaptureTimeoutAndConcurrencyEpochGuard(t *testing.T) {
	ctx := context.Background()

	// 1. Bounded Capture timeout prevents a stalled PTY capture from hanging Observe.
	t.Run("capture timeout", func(t *testing.T) {
		backend := newFakeSessionBackend()
		now := time.Date(2026, 12, 18, 2, 0, 0, 0, time.UTC)
		sid := "sw-timeout-session"
		backend.setState(sid, sessionbackend.SessionState{
			SessionID:      sid,
			Status:         sessionbackend.StatusAlive,
			PID:            8001,
			PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 8001}},
			LastActivityAt: now.Add(-20 * time.Second),
		})
		var sawDeadline bool
		backend.onCapture = func(capCtx context.Context, _ string) (sessionbackend.CaptureResult, error, bool) {
			_, sawDeadline = capCtx.Deadline()
			<-capCtx.Done()
			return sessionbackend.CaptureResult{}, capCtx.Err(), true
		}

		drv := NewTerminalDriver(TerminalDriverConfig{
			Backend:              backend,
			IdleSilenceThreshold: 12 * time.Second,
			MaxSubprocessSilence: 60 * time.Second,
			CaptureTimeout:       40 * time.Millisecond,
			PromptDir:            t.TempDir(),
			Now:                  func() time.Time { return now },
		})

		start := time.Now()
		obs, err := drv.Observe(ctx, sid)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("Observe with timed-out Capture returned error: %v", err)
		}
		if !sawDeadline {
			t.Fatal("Capture context must have a bounded deadline")
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("Observe took %v on stalled Capture, expected prompt timeout", elapsed)
		}
		if obs.State != StateIdle {
			t.Fatalf("fallback on stalled first Capture = %+v, want idle", obs)
		}
	})

	// 2. Observe racing Stop/forgetSession must NEVER resurrect deleted screenActivity/screenEpoch entries.
	t.Run("observe racing stop does not resurrect", func(t *testing.T) {
		backend := newFakeSessionBackend()
		now := time.Date(2026, 12, 18, 2, 5, 0, 0, time.UTC)
		sid := "sw-stop-race"
		backend.setState(sid, sessionbackend.SessionState{
			SessionID:      sid,
			Status:         sessionbackend.StatusAlive,
			PID:            8002,
			PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 8002}},
			LastActivityAt: now.Add(-20 * time.Second),
		})

		inCapture := make(chan struct{})
		releaseCapture := make(chan struct{})
		backend.onCapture = func(_ context.Context, _ string) (sessionbackend.CaptureResult, error, bool) {
			close(inCapture)
			<-releaseCapture
			return sessionbackend.CaptureResult{
				Text: "Idle prompt\n❯ █\n",
				Mode: sessionbackend.TerminalMode{Cols: 120, Rows: 40},
			}, nil, true
		}

		drv := NewTerminalDriver(TerminalDriverConfig{
			Backend:              backend,
			IdleSilenceThreshold: 12 * time.Second,
			MaxSubprocessSilence: 60 * time.Second,
			CaptureTimeout:       2 * time.Second,
			PromptDir:            t.TempDir(),
			Now:                  func() time.Time { return now },
		})

		done := make(chan struct{})
		go func() {
			_, _ = drv.Observe(ctx, sid)
			close(done)
		}()

		<-inCapture
		if err := drv.Stop(ctx, sid); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		close(releaseCapture)
		<-done

		drv.mu.Lock()
		_, hasScreen := drv.screenActivity[sid]
		_, hasEpoch := drv.screenEpoch[sid]
		_, hasLock := drv.screenLocks[sid]
		drv.mu.Unlock()
		if hasScreen || hasEpoch || hasLock {
			t.Fatalf("Stop/forgetSession race leaked state: hasScreen=%v hasEpoch=%v hasLock=%v", hasScreen, hasEpoch, hasLock)
		}
	})

	// 3. Observe racing SendText must discard the pre-send idle snapshot and return StateWorking.
	t.Run("observe racing sendtext discards stale snapshot", func(t *testing.T) {
		backend := newFakeSessionBackend()
		var clockMu sync.Mutex
		now := time.Date(2026, 12, 18, 2, 10, 0, 0, time.UTC)
		clock := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}

		sid := "sw-send-race"
		backend.setState(sid, sessionbackend.SessionState{
			SessionID:      sid,
			Status:         sessionbackend.StatusAlive,
			PID:            8003,
			PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 8003}},
			LastActivityAt: now.Add(-30 * time.Second),
		})

		inCapture := make(chan struct{})
		releaseCapture := make(chan struct{})
		backend.onCapture = func(_ context.Context, _ string) (sessionbackend.CaptureResult, error, bool) {
			close(inCapture)
			<-releaseCapture
			return sessionbackend.CaptureResult{
				Text: "Old idle screen\n❯ █\n",
				Mode: sessionbackend.TerminalMode{Cols: 120, Rows: 40},
			}, nil, true
		}

		drv := NewTerminalDriver(TerminalDriverConfig{
			Backend:              backend,
			IdleSilenceThreshold: 12 * time.Second,
			MaxSubprocessSilence: 60 * time.Second,
			PostSendGrace:        5 * time.Second,
			CaptureTimeout:       2 * time.Second,
			PromptDir:            t.TempDir(),
			Now:                  clock,
		})

		type obsResult struct {
			obs RuntimeObservation
			err error
		}
		resCh := make(chan obsResult, 1)
		go func() {
			obs, err := drv.Observe(ctx, sid)
			resCh <- obsResult{obs: obs, err: err}
		}()

		<-inCapture
		clockMu.Lock()
		now = now.Add(1 * time.Second)
		clockMu.Unlock()
		if err := drv.SendText(ctx, sid, "req-race-1", "wake up"); err != nil {
			t.Fatalf("SendText: %v", err)
		}
		close(releaseCapture)

		res := <-resCh
		if res.err != nil {
			t.Fatalf("Observe error: %v", res.err)
		}
		if res.obs.State != StateWorking {
			t.Fatalf("Observe racing SendText = %+v, want working", res.obs)
		}
		drv.mu.Lock()
		_, hasScreen := drv.screenActivity[sid]
		drv.mu.Unlock()
		if hasScreen {
			t.Fatal("stale pre-send capture must not populate screenActivity")
		}
	})

	// 4. Concurrent Observe + SendText + Stop/forgetSession stress test under -race.
	t.Run("concurrent observe sendtext stop race", func(t *testing.T) {
		backend := newFakeSessionBackend()
		sid := "sw-concurrent-race"
		base := time.Now()
		backend.setState(sid, sessionbackend.SessionState{
			SessionID:      sid,
			Status:         sessionbackend.StatusAlive,
			PID:            8004,
			PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: "p1", PID: 8004}},
			LastActivityAt: base.Add(-15 * time.Second),
		})
		backend.setCapture(sid, sessionbackend.CaptureResult{
			Text: "Ready\n❯ █\n",
			Mode: sessionbackend.TerminalMode{Cols: 120, Rows: 40},
		})

		drv := NewTerminalDriver(TerminalDriverConfig{
			Backend:              backend,
			IdleSilenceThreshold: 12 * time.Second,
			MaxSubprocessSilence: 60 * time.Second,
			PostSendGrace:        5 * time.Second,
			CaptureTimeout:       1 * time.Second,
			PromptDir:            t.TempDir(),
		})

		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				for j := 0; j < 25; j++ {
					_, _ = drv.Observe(ctx, sid)
					if j%5 == 0 {
						_ = drv.SendText(ctx, sid, "", "ping")
					}
					if idx == 0 && j == 20 {
						_ = drv.Stop(ctx, sid)
					}
				}
			}(i)
		}
		wg.Wait()

		// Final cleanup check after all goroutines finish.
		_ = drv.Stop(ctx, sid)
		drv.mu.Lock()
		_, hasScreen := drv.screenActivity[sid]
		_, hasEpoch := drv.screenEpoch[sid]
		_, hasLock := drv.screenLocks[sid]
		drv.mu.Unlock()
		if hasScreen || hasEpoch || hasLock {
			t.Fatalf("final Stop left stale state: hasScreen=%v hasEpoch=%v hasLock=%v", hasScreen, hasEpoch, hasLock)
		}
	})
}

func TestCleanupStaleMemberSessions(t *testing.T) {
	backend := newFakeSessionBackend()
	drv := NewTerminalDriver(TerminalDriverConfig{
		Backend:   backend,
		PromptDir: t.TempDir(),
	})
	ctx := context.Background()

	staleA := swarmMemberSessionPrefix("sw-63020cb63", "mem-dkg6szrv") + "a662a7c0"
	active := swarmMemberSessionPrefix("sw-63020cb63", "mem-dkg6szrv") + "b8eeb6a9"
	otherMember := swarmMemberSessionPrefix("sw-63020cb63", "mem-other001") + "11223344"
	exited := swarmMemberSessionPrefix("sw-63020cb63", "mem-dkg6szrv") + "deadbeef"

	backend.setState(staleA, sessionbackend.SessionState{SessionID: staleA, Status: sessionbackend.StatusAlive})
	backend.setState(active, sessionbackend.SessionState{SessionID: active, Status: sessionbackend.StatusAlive})
	backend.setState(otherMember, sessionbackend.SessionState{SessionID: otherMember, Status: sessionbackend.StatusAlive})
	backend.setState(exited, sessionbackend.SessionState{SessionID: exited, Status: sessionbackend.StatusExited})

	cleaned := drv.CleanupStaleMemberSessions(ctx, "sw-63020cb63", "mem-dkg6szrv", active)
	if cleaned != 1 {
		t.Fatalf("expected 1 stale duplicate session cleaned, got %d", cleaned)
	}
	if len(backend.closed) != 1 || backend.closed[0] != staleA {
		t.Fatalf("expected only %s closed, got %v", staleA, backend.closed)
	}
}
