package agentexecution

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestCodexCompletionReconcilesWithoutResubmission(t *testing.T) {
	for _, mode := range []string{"unknown", "busy", "cancelled", "cancelled-manual-input", "lost-post-hook", "pending-subagent", "evidence-conflict", "aborted", "aborted-without-request", "aborted-other-turn", "aborted-live-process", "aborted-manual-input", "aborted-pending-hook", "aborted-pending-hook-unbound", "aborted-pending-subagent", "native-completed-hook", "native-failed-hook", "native-cancelled-hook", "native-foreign-provider", "native-foreign-turn", "native-running-hook", "native-missing-exit", "native-future-hook", "native-missing-process", "native-duplicate-hook", "native-noncommand", "native-unobserved-hook", "native-pending-subagent", "native-live-process", "native-multiple-commands", "native-partial-commands", "native-reversed-time", "native-no-thread-id", "native-no-turn-id", "native-mcp-completed", "native-mcp-failed", "native-mcp-running", "native-mcp-missing-server", "native-mcp-missing-tool", "native-mcp-foreign-provider", "native-mcp-foreign-turn", "native-mcp-future", "native-mcp-duplicate", "native-mcp-live-process", "native-mcp-pending-subagent"} {
		t.Run(mode, func(t *testing.T) {
			cancelled := strings.HasPrefix(mode, "cancelled") || strings.HasPrefix(mode, "aborted") && mode != "aborted-without-request" || mode == "native-cancelled-hook"
			s, binding := sessionFixture(t)
			// The pane must not own unrelated subprocesses of the Go test runner.
			pane := exec.Command("sleep", "120")
			if err := pane.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = pane.Process.Kill()
				_ = pane.Wait()
			})
			binding.PID = pane.Process.Pid
			identity := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%d\t%s\n", binding.Name, binding.TmuxID, binding.Created, binding.Server, binding.Pane, binding.PID, binding.Directory)
			if err := os.WriteFile(filepath.Join(s.Runtime.DataDir, "identity"), []byte(identity), 0600); err != nil {
				t.Fatal(err)
			}
			if err := s.applySessionEvent("codex", binding, SessionEvent{Hook: "UserPromptSubmit", ProviderID: fixture.CompletionThread, TurnID: "seed", Prompt: "manual"}); err != nil {
				t.Fatal(err)
			}
			if err := s.applySessionEvent("codex", binding, SessionEvent{Type: "agent-turn-complete", ThreadID: fixture.CompletionThread, NotificationTurn: "seed", Inputs: []string{"manual"}, LastAssistant: "Ready"}); err != nil {
				t.Fatal(err)
			}
			spec := Spec{Key: "reconciled", Executor: "codex", SessionID: binding.ID, Prompt: "Work", TimeoutSeconds: 30}
			if _, err := s.Launch(context.Background(), spec); err != nil {
				t.Fatal(err)
			}
			prompt, _ := os.ReadFile(filepath.Join(s.Runtime.DataDir, "prompt"))
			if err := s.applySessionEvent("codex", binding, SessionEvent{Hook: "UserPromptSubmit", ProviderID: fixture.CompletionThread, TurnID: "turn-1", Prompt: string(prompt)}); err != nil {
				t.Fatal(err)
			}
			path, _ := s.lifecycleFile(binding)
			var state record.Lifecycle
			if err := journal.Read(path, &state); err != nil {
				t.Fatal(err)
			}
			state.State = "unknown"
			if mode == "busy" {
				state.State = "busy"
			}
			if mode == "lost-post-hook" {
				state.Tools = map[string]bool{"call-1": true}
			}
			if mode == "pending-subagent" || mode == "aborted-pending-subagent" {
				state.Tools = map[string]bool{"subagent:child": true}
			}
			if strings.HasPrefix(mode, "aborted-pending-hook") {
				state.Tools = map[string]bool{"exec-pending": true}
			}
			if mode == "aborted-manual-input" || mode == "cancelled-manual-input" {
				state.UnknownReason = "SESSION_PROMPT_MISMATCH"
			}
			if mode == "aborted" {
				state.UnknownReason = "SESSION_INTERRUPTED"
			}
			native := strings.HasPrefix(mode, "native-")
			const commandID = "exec-00000000-0000-4000-8000-000000000002"
			if native {
				state.Tools = map[string]bool{commandID: true}
				if mode == "native-multiple-commands" || mode == "native-partial-commands" {
					state.Tools["exec-00000000-0000-4000-8000-000000000003"] = true
				}
				if mode == "native-pending-subagent" || mode == "native-mcp-pending-subagent" {
					state.Tools["subagent:child"] = true
				}
			}
			if err := journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CODEX_HOME", t.TempDir())
			binding.ProviderID = fixture.CompletionThread
			records := fixture.CompletionRecords(binding, "turn-1", string(prompt))
			if native && mode != "native-unobserved-hook" {
				item := map[string]any{"type": "CommandExecution", "id": commandID, "process_id": "123", "status": "completed", "exit_code": 0}
				payload := map[string]any{"type": "item_completed", "thread_id": fixture.CompletionThread, "turn_id": "turn-1", "started_at_ms": int64(1793013335000), "completed_at_ms": int64(1793013335600), "item": item}
				if strings.HasPrefix(mode, "native-mcp-") {
					item = map[string]any{"type": "McpToolCall", "id": commandID, "server": "fixture", "tool": "read", "status": "completed"}
					payload["item"] = item
					state.UnknownReason = "SESSION_COMPLETION_MISMATCH"
					if err := journal.Write(path, state); err != nil {
						t.Fatal(err)
					}
				}
				switch mode {
				case "native-mcp-failed":
					item["status"] = "failed"
				case "native-mcp-missing-server":
					delete(item, "server")
				case "native-mcp-missing-tool":
					delete(item, "tool")
				case "native-failed-hook":
					item["status"], item["exit_code"] = "failed", 143
				case "native-foreign-provider", "native-mcp-foreign-provider":
					payload["thread_id"] = "other-provider"
				case "native-foreign-turn", "native-mcp-foreign-turn":
					payload["turn_id"] = "other-turn"
				case "native-running-hook", "native-mcp-running":
					item["status"] = "inProgress"
				case "native-missing-exit":
					delete(item, "exit_code")
				case "native-future-hook", "native-mcp-future":
					payload["completed_at_ms"] = int64(1793013336000)
				case "native-missing-process":
					delete(item, "process_id")
				case "native-noncommand":
					item["type"] = "AgentMessage"
				case "native-reversed-time":
					payload["started_at_ms"] = int64(1793013335700)
				case "native-no-thread-id":
					delete(payload, "thread_id")
				case "native-no-turn-id":
					delete(payload, "turn_id")
				}
				command := map[string]any{"type": "event_msg", "timestamp": "2026-10-26T11:15:35.600Z", "payload": payload}
				inserted := []map[string]any{command}
				if mode == "native-duplicate-hook" || mode == "native-mcp-duplicate" {
					inserted = append(inserted, command)
				}
				if mode == "native-multiple-commands" {
					otherItem := map[string]any{"type": "CommandExecution", "id": "exec-00000000-0000-4000-8000-000000000003", "process_id": "124", "status": "failed", "exit_code": 143}
					otherPayload := map[string]any{"type": "item_completed", "thread_id": fixture.CompletionThread, "turn_id": "turn-1", "started_at_ms": int64(1793013335001), "completed_at_ms": int64(1793013335601), "item": otherItem}
					inserted = append(inserted, map[string]any{"type": "event_msg", "timestamp": "2026-10-26T11:15:35.601Z", "payload": otherPayload})
				}
				records = append(records[:6], append(inserted, records[6:]...)...)
			}
			if strings.HasPrefix(mode, "aborted") {
				abort := map[string]any{"type": "event_msg", "timestamp": "2026-10-26T11:15:35.727Z", "payload": map[string]any{"type": "turn_aborted", "turn_id": "turn-1", "reason": "interrupted"}}
				if mode == "aborted-other-turn" {
					abort["payload"].(map[string]any)["turn_id"] = "other-turn"
				}
				records = append(records[:5], abort)
			}
			fixture.SaveCompletionRecords(t, os.Getenv("CODEX_HOME"), records)
			dir, _ := s.directory(spec.Key)
			if mode == "aborted-pending-hook" || mode == "aborted-pending-subagent" {
				intent := record.Interrupt{ResourceID: state.Binding.ResourceID(), ProviderID: state.Binding.ProviderID, TurnID: state.TurnID, PromptHash: state.PromptHash, Delivered: true, ToolSignalsDelivered: true}
				if err := journal.Write(filepath.Join(dir, "interrupt-request.json"), intent); err != nil {
					t.Fatal(err)
				}
			}
			if cancelled {
				if err := os.WriteFile(filepath.Join(dir, "cancel.json"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "aborted-live-process" || mode == "native-live-process" || mode == "native-mcp-live-process" {
				var receipt Receipt
				if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
					t.Fatal(err)
				}
				receipt.Binding.Processes[binding.PID] = "unconfirmed-process-token"
				if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "evidence-conflict" {
				if err := journal.Write(filepath.Join(dir, "completion-source.json"), record.CompletionSource{ProviderID: fixture.CompletionThread, TurnID: "turn-1", TranscriptSHA256: "conflicting"}); err != nil {
					t.Fatal(err)
				}
				status, err := s.Status(spec.Key)
				if err == nil || err.Error() != "SESSION_COMPLETION_EVIDENCE_CHANGED" || status.Result != nil {
					t.Fatalf("conflicting proof accepted: %v", err)
				}
				if _, err := os.Stat(filepath.Join(dir, "result.json")); !os.IsNotExist(err) {
					t.Fatal("conflicting proof published a result")
				}
				return
			}
			status, err := s.Status(spec.Key)
			invalidNative := native && mode != "native-completed-hook" && mode != "native-failed-hook" && mode != "native-cancelled-hook" && mode != "native-multiple-commands" && mode != "native-mcp-completed" && mode != "native-mcp-failed"
			if invalidNative || mode == "lost-post-hook" || mode == "pending-subagent" || mode == "aborted-without-request" || mode == "aborted-other-turn" || mode == "aborted-live-process" || mode == "aborted-manual-input" || mode == "cancelled-manual-input" || mode == "aborted-pending-hook-unbound" || mode == "aborted-pending-subagent" {
				if err != nil || status.Result != nil || status.State != "unknown" {
					t.Fatalf("pending work accepted: %v", err)
				}
				return
			}
			if err != nil || status.Result == nil {
				t.Fatalf("reconcile: %+v %v", status, err)
			}
			expected := "succeeded"
			if cancelled {
				expected = "cancelled"
			}
			if status.State != expected || status.Result.InputStopped == nil || !*status.Result.InputStopped {
				t.Fatalf("result: %+v", status)
			}
			again, err := s.Status(spec.Key)
			if err != nil || again.Result.FinishedMS != status.Result.FinishedMS {
				t.Fatal("result was not stable")
			}
			submits, _ := os.ReadFile(filepath.Join(s.Runtime.DataDir, "submits"))
			if strings.Count(string(submits), "submitted") != 1 {
				t.Fatal("input replayed")
			}
			state = record.Lifecycle{}
			if err := journal.Read(path, &state); err != nil || state.State != "idle" || state.LaunchKey != "" {
				t.Fatalf("session not recovered: state=%s key=%s error=%v", state.State, state.LaunchKey, err)
			}
		})
	}
}
