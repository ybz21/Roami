package agentexecution

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func interruptedClaudeTask(t *testing.T) (Service, SessionBinding, Spec, string, []map[string]any) {
	t.Helper()
	s, binding := sessionFixture(t)
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	binding.HostProof, binding.DirectoryProof = sessionHostProof(), sessionDirectoryProof(binding.Directory)
	binding.ProviderHome, binding.ProviderHomeProof = home, sessionDirectoryProof(home)
	for _, event := range []SessionEvent{fixture.ClaudeEvent("UserPromptSubmit", "seed"), fixture.ClaudeEvent("Stop", "seed"), fixture.ClaudeEvent("Notification", "seed")} {
		event.ProviderID = fixture.ReportProviderID
		event.Prompt = "manual seed"
		event.NotificationType = "idle_prompt"
		if err := s.applySessionEvent("claude", binding, event); err != nil {
			t.Fatal(err)
		}
	}
	spec := Spec{Key: "claude-interrupted", Executor: "claude", SessionID: binding.ID, Prompt: "Read existing evidence", Persistent: true}
	status, err := s.Launch(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	binding = *status.Binding
	dir, _ := s.directory(spec.Key)
	prompt := record.SessionPrompt(dir, spec)
	start := fixture.ClaudeEvent("UserPromptSubmit", "turn")
	start.ProviderID = fixture.ReportProviderID
	start.Prompt = prompt
	if err := s.applySessionEvent("claude", binding, start); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"read", "blocked"} {
		tool := fixture.ClaudeEvent("PreToolUse", "turn")
		tool.ProviderID = fixture.ReportProviderID
		tool.ToolID = id
		if err := s.applySessionEvent("claude", binding, tool); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Cancel(spec.Key); err != nil {
		t.Fatal(err)
	}
	var intent record.Interrupt
	if err := journal.Read(filepath.Join(dir, "interrupt-request.json"), &intent); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(home, "projects", "fixture")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, fixture.ReportProviderID+".jsonl")
	records := fixture.InterruptedClaudeRecords(binding, prompt, "turn", intent.CreatedMS, true)
	fixture.WriteReportRecords(t, path, records)
	return s, binding, spec, path, records
}

func TestClaudeInterruptedReconciliationPreservesFailureAndOriginalProvider(t *testing.T) {
	s, binding, spec, _, _ := interruptedClaudeTask(t)
	before, err := s.Status(spec.Key)
	if err != nil || before.Result != nil || before.State != "cancelling" {
		t.Fatalf("ordinary status weakened: %+v %v", before, err)
	}
	result, err := s.ReconcileSession(t.Context(), spec.Key)
	if err != nil || result.Result == nil || result.State != "failed" || result.Result.ErrorCode != "CLAUDE_SESSION_INTERRUPTED" || result.Result.InputStopped == nil || !*result.Result.InputStopped || result.Result.OutcomeKnown == nil || !*result.Result.OutcomeKnown || result.Binding.ProviderID != binding.ProviderID {
		t.Fatalf("formal proof: %+v %v", result, err)
	}
	dir, _ := s.directory(spec.Key)
	var audit struct {
		Completed map[string]int64 `json:"completedTools"`
	}
	if err := journal.Read(filepath.Join(dir, "claude-interruption-reconciliation.json"), &audit); err != nil || len(audit.Completed) != 2 {
		t.Fatalf("audit missing: %+v %v", audit, err)
	}
	again, err := s.ReconcileSession(t.Context(), spec.Key)
	if err != nil || again.Result.StopEvidence != result.Result.StopEvidence {
		t.Fatalf("replay changed proof: %+v %v", again, err)
	}
	spec.Key = "same-role-next-turn"
	spec.Prompt = "Continue with retained evidence"
	next, err := s.Launch(t.Context(), spec)
	if err != nil || next.Session != binding.ID || next.Binding.ProviderID != binding.ProviderID {
		t.Fatalf("provider replaced: %+v %v", next, err)
	}
}

func TestClaudeInterruptedReconciliationRejectsMissingCustodyAndActiveWriters(t *testing.T) {
	for _, mode := range []string{"missing cancel", "missing intent", "undelivered", "wrong turn", "unrecorded hook", "subagent hook", "live writer", "other workspace", "foreign provider", "changed input"} {
		t.Run(mode, func(t *testing.T) {
			s, binding, spec, path, records := interruptedClaudeTask(t)
			dir, _ := s.directory(spec.Key)
			life, _ := s.lifecycleFile(binding)
			var state record.Lifecycle
			if err := journal.Read(life, &state); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "missing cancel":
				if err := os.Remove(filepath.Join(dir, "cancel.json")); err != nil {
					t.Fatal(err)
				}
			case "missing intent":
				if err := os.Remove(filepath.Join(dir, "interrupt-request.json")); err != nil {
					t.Fatal(err)
				}
			case "undelivered", "wrong turn":
				var intent record.Interrupt
				if err := journal.Read(filepath.Join(dir, "interrupt-request.json"), &intent); err != nil {
					t.Fatal(err)
				}
				if mode == "undelivered" {
					intent.Delivered = false
				} else {
					intent.TurnID = "other"
				}
				if err := journal.Write(filepath.Join(dir, "interrupt-request.json"), intent); err != nil {
					t.Fatal(err)
				}
			case "unrecorded hook":
				state.Tools["unproved"] = true
			case "subagent hook":
				state.Tools["subagent:unproved"] = true
			case "foreign provider":
				state.ProviderConflict = &record.ProviderConflict{ProviderID: "foreign"}
			case "live writer":
				worker, _ := claudeCancellationWorker(t)
				if worker.Process.Signal(syscall.Signal(0)) != nil {
					t.Fatal("fixture writer absent")
				}
			case "other workspace":
				root, release, err := s.lockWorkspaceWriter(t.Context(), binding.Directory)
				if err != nil {
					t.Fatal(err)
				}
				err = journal.Write(filepath.Join(root, "writer.json"), map[string]string{"key": "other"})
				release()
				if err != nil {
					t.Fatal(err)
				}
			case "changed input":
				records = append(records, map[string]any{"type": "user", "message": map[string]any{"content": "new input"}})
				fixture.WriteReportRecords(t, path, records)
			}
			if err := journal.Write(life, state); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ReconcileSession(t.Context(), spec.Key); err == nil {
				t.Fatal("uncertain scope settled")
			}
			if _, err := os.Stat(filepath.Join(dir, "result.json")); !os.IsNotExist(err) {
				t.Fatal("terminal result leaked")
			}
		})
	}
}

func TestClaudeInterruptedProviderRecoveryRevalidatesEvidenceAndExplicitClosure(t *testing.T) {
	s := testService(t)
	binding, transcript, _, _ := fixture.ReportFixture(t)
	binding.ID, binding.Name, binding.PID = "old", "old", 1073741824
	binding.HostProof, binding.DirectoryProof = sessionHostProof(), sessionDirectoryProof(binding.Directory)
	binding.ProviderHome = os.Getenv("CLAUDE_CONFIG_DIR")
	binding.ProviderHomeProof = sessionDirectoryProof(binding.ProviderHome)
	binding.Scope = "/sys/fs/cgroup/roami-disposable-proof/tmux-spawn-00000000-0000-4000-8000-000000000001.scope"
	binding.Processes = map[int]string{binding.PID: "old-token"}
	if !providerStopped(binding) {
		t.Skip("saved scope/proc proof unavailable")
	}
	workspace, err := s.rememberWorkspace(Workspace{Directory: binding.Directory})
	if err != nil {
		t.Fatal(err)
	}
	prior := Spec{Key: "interrupted-prior", Executor: "claude", Persistent: true, Directory: binding.Directory, Prompt: "Retained work"}
	dir, _ := s.directory(prior.Key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	turn := "turn"
	prompt := record.SessionPrompt(dir, prior)
	since := time.Now().UnixMilli()
	records := fixture.InterruptedClaudeRecords(binding, prompt, turn, since, false)
	fixture.WriteReportRecords(t, transcript, records)
	result, digest, _ := claude.ClaudeInterruptedEvidence(binding, turn, record.Hash(prompt), since)
	if result == nil {
		t.Fatal("fixture terminal absent")
	}
	result.InputStopped, result.OutcomeKnown, result.StopEvidence = boolPointer(true), boolPointer(true), digest
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "cancel.json"), map[string]bool{"cancel": true}); err != nil {
		t.Fatal(err)
	}
	intent := record.Interrupt{ResourceID: binding.ResourceID(), ProviderID: binding.ProviderID, TurnID: turn, PromptHash: record.Hash(prompt), CreatedMS: since, Delivered: true}
	if err := journal.Write(filepath.Join(dir, "interrupt-request.json"), intent); err != nil {
		t.Fatal(err)
	}
	state := record.Lifecycle{Binding: binding, Executor: "claude", Workspace: &workspace, State: "idle", CompletedKey: prior.Key, TurnID: turn, PromptHash: record.Hash(prompt), Tools: map[string]bool{}}
	source := providerRecoverySource{Spec: prior, Receipt: Receipt{Session: binding.ID, Workspace: &workspace, Binding: &binding}, Lifecycle: state}
	next := Spec{Key: "recovered", Executor: "claude", Persistent: true, SessionID: binding.ID, ResumeFrom: prior.Key, ResumeProvider: binding.ProviderID, Prompt: "Continue"}
	if got, err := s.providerRecovery(t.Context(), next, source); err != nil || got != workspace {
		t.Fatalf("original provider recovery: %+v %v", got, err)
	}
	records = append(records, map[string]any{"type": "mode"})
	fixture.WriteReportRecords(t, transcript, records)
	if _, err := s.providerRecovery(t.Context(), next, source); err == nil {
		t.Fatal("changed evidence accepted")
	}
	source.Lifecycle.EndedIdle = true
	source.Lifecycle.Model = "free"
	first, second := "00000000-0000-4000-8000-000000000090", "00000000-0000-4000-8000-000000000091"
	local := append(records[:len(records)-1:len(records)-1],
		map[string]any{"type": "system", "subtype": "local_command", "uuid": first, "sessionId": binding.ProviderID, "cwd": binding.Directory, "content": "<command-name>/model</command-name>\n <command-message>model</command-message>\n <command-args></command-args>"},
		map[string]any{"type": "system", "subtype": "local_command", "uuid": second, "parentUuid": first, "sessionId": binding.ProviderID, "cwd": binding.Directory, "content": "<local-command-stdout>Kept model as `free`</local-command-stdout>", "commandRun": map[string]string{"command": "model", "args": ""}},
	)
	parent := second
	for index, content := range []string{claude.ClaudeLocalCommandCaveat, "<command-name>/exit</command-name>\n <command-message>exit</command-message>\n <command-args></command-args>", "<local-command-stdout>Bye!</local-command-stdout>"} {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", 92+index)
		local = append(local, map[string]any{"type": "user", "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID, "cwd": binding.Directory, "promptId": "exit", "isMeta": index == 0, "message": map[string]string{"content": content}})
		parent = id
	}
	fixture.WriteReportRecords(t, transcript, local)
	if _, err := s.providerRecovery(t.Context(), next, source); err != nil {
		t.Fatalf("interruption with proved idle receipts: %v", err)
	}
	legacyExit := append(local[:len(local)-3:len(local)-3],
		map[string]any{"type": "cost-state"}, map[string]any{"type": "file-history-snapshot"},
	)
	fixture.WriteReportRecords(t, transcript, legacyExit)
	if _, err := s.providerRecovery(t.Context(), next, source); err != nil {
		t.Fatalf("interruption with legacy idle exit: %v", err)
	}
	source.Lifecycle.EndedIdle = false
	if _, err := s.providerRecovery(t.Context(), next, source); err == nil {
		t.Fatal("legacy receipt bypassed the native idle exit proof")
	}
	source.Lifecycle.EndedIdle = true
	late := map[string]any{"type": "assistant", "uuid": "late", "parentUuid": "interrupted", "sessionId": binding.ProviderID, "promptId": turn, "cwd": binding.Directory, "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": map[string]any{"content": "Late final answer", "stop_reason": "end_turn"}}
	fixture.WriteReportRecords(t, transcript, append(records[:len(records)-1], late))
	if claude.ClaudeReportedProgress(binding, turn, record.Hash(prompt), dir) == nil {
		t.Fatal("fixture must exercise progress fallback bypass")
	}
	if _, err := s.providerRecovery(t.Context(), next, source); err == nil {
		t.Fatal("later progress bypassed interrupted evidence")
	}
	fixture.WriteReportRecords(t, transcript, records[:len(records)-1])
	if err := journal.Write(filepath.Join(dir, "closed.json"), map[string]bool{"closed": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.providerRecovery(t.Context(), next, source); err == nil || err.Error() != "SESSION_RECOVERY_EXPLICITLY_CLOSED" {
		t.Fatalf("explicit closure bypassed: %v", err)
	}
}
