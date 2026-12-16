package agentexecution

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func cancellationKeyLog(t *testing.T, s Service, fail bool) string {
	t.Helper()
	keys := filepath.Join(s.Runtime.DataDir, "keys")
	stub := stubOf(s)
	stub.mu.Lock()
	stub.keysFile = keys
	if fail {
		stub.writeErr = errors.New("write failed")
	} else {
		stub.writeErr = nil
	}
	stub.mu.Unlock()
	return keys
}

func TestSessionCancelInterruptsOnlyOnceAndStillNeedsStopEvidence(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) {
			s, binding := sessionFixture(t)
			var spec Spec
			if provider == "codex" {
				seedSession(t, s, binding)
				spec, _ = startSessionTask(t, s, binding, "interrupt")
			} else {
				seedClaudeSession(t, s, binding)
				spec = startClaudeTask(t, s, binding, "interrupt")
			}
			keys := cancellationKeyLog(t, s, false)
			var callers sync.WaitGroup
			for range 4 {
				callers.Add(1)
				go func() {
					defer callers.Done()
					status, err := s.Cancel(spec.Key)
					if err != nil || status.State != "cancelling" || status.Result != nil {
						t.Errorf("cancel falsely settled: %+v %v", status, err)
					}
				}()
			}
			callers.Wait()
			input, err := os.ReadFile(keys)
			if err != nil || string(input) != "p-3 1b\n" {
				t.Fatalf("interrupt replayed or killed the TUI: %s %v", input, err)
			}
			status, err := s.Status(spec.Key)
			if err != nil || status.State != "cancelling" || status.Result != nil {
				t.Fatalf("delivery invented stop evidence: %+v %v", status, err)
			}
			var request record.Interrupt
			dir, _ := s.directory(spec.Key)
			if err = journal.Read(filepath.Join(dir, "interrupt-request.json"), &request); err != nil || !request.Delivered || request.TurnID == "" || request.ProviderID != "provider-thread" {
				t.Fatalf("missing bound interrupt receipt: %+v %v", request, err)
			}
		})
	}
}

func TestSessionCancelNeverInterruptsAnUncertainOrReusedTurn(t *testing.T) {
	for _, mode := range []string{"new-input", "other-launch", "other-provider", "other-prompt", "other-process", "other-pane", "other-directory", "unknown", "structured"} {
		t.Run(mode, func(t *testing.T) {
			s, binding := sessionFixture(t)
			seedSession(t, s, binding)
			spec, _ := startSessionTask(t, s, binding, "stale-cancel")
			keys := cancellationKeyLog(t, s, false)
			path, _ := s.lifecycleFile(binding)
			var state record.Lifecycle
			if err := journal.Read(path, &state); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "new-input":
				if err := s.applySessionEvent("codex", binding, SessionEvent{Hook: "UserPromptSubmit", ProviderID: "provider-thread", TurnID: "manual-turn", Prompt: "user work"}); err != nil {
					t.Fatal(err)
				}
			case "other-launch":
				state.LaunchKey = "another-execution"
			case "other-provider":
				state.Binding.ProviderID = "another-provider"
			case "other-prompt":
				state.PromptHash = record.Hash("another prompt")
			case "other-process":
				state.Binding.Processes[binding.PID] = "recycled-pid"
			case "other-pane", "other-directory":
				changed := binding
				if mode == "other-pane" {
					changed.Pane = "p-99"
				} else {
					changed.Directory = t.TempDir()
				}
				stubOf(s).setBinding(changed)
			case "unknown":
				state.State = "unknown"
			case "structured":
				state.Structured = true
			}
			if mode != "new-input" {
				if err := journal.Write(path, state); err != nil {
					t.Fatal(err)
				}
			}
			status, err := s.Cancel(spec.Key)
			if err != nil || status.Result != nil {
				t.Fatalf("cancel: %+v %v", status, err)
			}
			if input, _ := os.ReadFile(keys); len(input) != 0 {
				t.Fatalf("unsafe %s interrupt: %s", mode, input)
			}
		})
	}
}

func TestSessionCancelDoesNotReplayUnknownInputDelivery(t *testing.T) {
	s, binding := sessionFixture(t)
	seedSession(t, s, binding)
	spec, _ := startSessionTask(t, s, binding, "unknown-interrupt")
	keys := cancellationKeyLog(t, s, true)
	for range 2 {
		status, err := s.Cancel(spec.Key)
		if err != nil || status.State != "cancelling" || status.Result != nil || status.ObservationErrorCode != "SESSION_INTERRUPT_UNKNOWN" {
			t.Fatalf("uncertain interrupt claimed completion: %+v %v", status, err)
		}
	}
	input, err := os.ReadFile(keys)
	if err != nil || strings.Count(string(input), "1b") != 1 {
		t.Fatalf("uncertain input replayed: %s %v", input, err)
	}
}

func TestSessionCancelRechecksThePaneBeforeSendingInput(t *testing.T) {
	s, binding := sessionFixture(t)
	seedSession(t, s, binding)
	spec, _ := startSessionTask(t, s, binding, "changed-binding")
	status, err := s.Status(spec.Key)
	if err != nil {
		t.Fatal(err)
	}
	keys := cancellationKeyLog(t, s, false)
	stub := stubOf(s)
	calls := 0
	stub.mu.Lock()
	stub.onObserve = func(string) (sessionbackend.SessionState, error, bool) {
		calls++
		if calls > 1 {
			return sessionbackend.SessionState{}, errors.New("pane gone"), true
		}
		return sessionbackend.SessionState{}, nil, false
	}
	stub.mu.Unlock()
	status, err = s.cancelSession(spec.Key, status)
	if err != nil || status.State != "unknown" || status.ObservationErrorCode != "SESSION_BINDING_UNAVAILABLE" {
		t.Fatalf("stale identity accepted: %+v %v", status, err)
	}
	if input, _ := os.ReadFile(keys); len(input) != 0 {
		t.Fatalf("changed pane received input: %s", input)
	}
}

func TestSessionCancelAfterDeadlineStillInterruptsBoundTurn(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) {
			s, binding := sessionFixture(t)
			var spec Spec
			if provider == "codex" {
				seedSession(t, s, binding)
				spec, _ = startSessionTask(t, s, binding, "expired-cancel")
			} else {
				seedClaudeSession(t, s, binding)
				spec = startClaudeTask(t, s, binding, "expired-cancel")
			}
			dir, _ := s.directory(spec.Key)
			var receipt Receipt
			if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
				t.Fatal(err)
			}
			receipt.DeadlineMS = 1
			if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
				t.Fatal(err)
			}
			before, err := s.Status(spec.Key)
			if err != nil || before.ObservationErrorCode != "EXECUTION_DEADLINE" {
				t.Fatalf("expected overdue observation: %+v %v", before, err)
			}
			keys := cancellationKeyLog(t, s, false)
			for range 2 {
				status, err := s.Cancel(spec.Key)
				if err != nil || status.State != "cancelling" || status.Result != nil || status.ObservationErrorCode != "" {
					t.Fatalf("deadline prevented cancellation: %+v %v", status, err)
				}
			}
			input, err := os.ReadFile(keys)
			if err != nil || string(input) != "p-3 1b\n" {
				t.Fatalf("overdue interrupt missing or replayed: %s %v", input, err)
			}
			status, err := s.Status(spec.Key)
			if err != nil || status.State != "cancelling" || status.Result != nil || status.ObservationErrorCode != "" {
				t.Fatalf("deadline hid pending cancellation: %+v %v", status, err)
			}
		})
	}
}

func TestSessionProviderConflictPreservesBoundIdentityAndCannotInterrupt(t *testing.T) {
	s, binding := sessionFixture(t)
	seedSession(t, s, binding)
	spec, _ := startSessionTask(t, s, binding, "provider-conflict")
	keys := cancellationKeyLog(t, s, false)
	event := SessionEvent{Hook: "PostToolUse", ProviderID: "foreign-thread", TurnID: "foreign-turn", ToolID: "foreign-tool", Prompt: "private input"}
	if err := s.applySessionEvent("codex", binding, event); err != nil {
		t.Fatal(err)
	}
	path, _ := s.lifecycleFile(binding)
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.UnknownReason != "SESSION_PROVIDER_CHANGED" || state.Binding.ProviderID != "provider-thread" || state.ProviderConflict == nil || state.ProviderConflict.ProviderID != "foreign-thread" || state.ProviderConflict.TurnID != "foreign-turn" || state.ProviderConflict.Hook != "PostToolUse" {
		t.Fatalf("missing identity-only conflict evidence: %+v", state)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "private input") || strings.Contains(string(raw), "foreign-tool") {
		t.Fatalf("conflict leaked event content: %s %v", raw, err)
	}
	status, err := s.Cancel(spec.Key)
	if err != nil || status.State != "unknown" || status.ObservationErrorCode != "SESSION_PROVIDER_CHANGED" || status.Result != nil {
		t.Fatalf("provider conflict was accepted: %+v %v", status, err)
	}
	if input, _ := os.ReadFile(keys); len(input) != 0 {
		t.Fatalf("foreign callback caused interrupt: %s", input)
	}
}

func TestForeignCodexNotificationCannotFinishOrPoisonBoundTurn(t *testing.T) {
	s, binding := sessionFixture(t)
	seedSession(t, s, binding)
	spec, prompt := startSessionTask(t, s, binding, "foreign-notification")
	event := SessionEvent{Type: "agent-turn-complete", ThreadID: "internal-thread", NotificationTurn: "internal-turn", Inputs: []string{"internal work"}, LastAssistant: "internal result"}
	if err := s.applySessionEvent("codex", binding, event); err != nil {
		t.Fatal(err)
	}
	status, err := s.Status(spec.Key)
	if err != nil || status.State != "running" || status.Result != nil || status.Binding.ProviderID != "provider-thread" {
		t.Fatalf("foreign notify altered the bound turn: %+v %v", status, err)
	}
	path, _ := s.lifecycleFile(binding)
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil || state.TurnID != "task-turn" || state.LaunchKey != spec.Key || state.ProviderConflict == nil || state.ProviderConflict.ProviderID != "internal-thread" {
		t.Fatalf("lost bound identity or rejected notification evidence: %+v %v", state, err)
	}
	event.ThreadID, event.NotificationTurn, event.Inputs = "provider-thread", "task-turn", []string{prompt}
	if err := s.applySessionEvent("codex", binding, event); err != nil {
		t.Fatal(err)
	}
	status, err = s.Status(spec.Key)
	if err != nil || status.State != "succeeded" || status.Result == nil {
		t.Fatalf("matching completion did not settle: %+v %v", status, err)
	}
}
