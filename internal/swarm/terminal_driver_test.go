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
)

type fakeSessionBackend struct {
	mu           sync.Mutex
	created      []sessionbackend.CreateSpec
	submits      []submittedCall
	closed       []string
	states       map[string]sessionbackend.SessionState
	createErr    error
	submitErr    error
	observeErr   error
	closeErr     error
	onClose      func(sessionID string)
	nextOverride string
}

type submittedCall struct {
	Target sessionbackend.Target
	Req    sessionbackend.SubmitReq
}

func newFakeSessionBackend() *fakeSessionBackend {
	return &fakeSessionBackend{
		states: make(map[string]sessionbackend.SessionState),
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
	return nil, nil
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
func (f *fakeSessionBackend) Capture(_ context.Context, _ sessionbackend.Target, _ sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	return sessionbackend.CaptureResult{}, sessionbackend.ErrUnsupported
}

func (f *fakeSessionBackend) setState(sessionID string, st sessionbackend.SessionState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[sessionID] = st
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
