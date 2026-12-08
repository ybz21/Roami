package agentexecution

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeExplicitReconciliationPreservesOriginalSession(t *testing.T) {
	s, binding, spec, path, _ := rejectedClaudeTask(t)
	dir, _ := s.directory(spec.Key)
	event := fixture.ClaudeEvent("UserPromptSubmit", "followup")
	event.ProviderID = fixture.ReportProviderID
	event.Prompt = "Continue"
	if err := s.applySessionEvent("claude", binding, event); err != nil {
		t.Fatal(err)
	}
	records := fixture.ClaudeChangedFailureRecords(binding, record.SessionPrompt(dir, spec), "prompt", true)
	fixture.WriteReportRecords(t, path, records)
	before, err := s.Status(spec.Key)
	if err != nil || before.State != "unknown" || before.Result != nil {
		t.Fatalf("changed input settled automatically: %+v %v", before, err)
	}
	status, err := s.ReconcileSession(context.Background(), spec.Key)
	if err != nil || status.State != "failed" || status.Result == nil || status.Result.Summary != "SESSION_SCOPE_CHANGED_STOPPED" || status.Result.InputStopped == nil || !*status.Result.InputStopped || status.Result.OutcomeKnown == nil || !*status.Result.OutcomeKnown || len(status.Result.StopEvidence) != 64 || status.Binding.ProviderID != fixture.ReportProviderID {
		t.Fatalf("reconcile %+v %v", status, err)
	}
	again, err := s.ReconcileSession(context.Background(), spec.Key)
	if err != nil || again.Result.FinishedMS != status.Result.FinishedMS {
		t.Fatal("repeated reconcile changed receipt")
	}
	spec.Key = "claude-recovered"
	spec.Prompt = "Read current evidence"
	next, err := s.Launch(context.Background(), spec)
	if err != nil || next.Session != binding.ID || next.Binding.ProviderID != fixture.ReportProviderID {
		t.Fatalf("original provider not reusable: %+v %v", next, err)
	}
}

func TestClaudeExplicitReconciliationRejectsLiveProcess(t *testing.T) {
	s, binding, spec, path, _ := rejectedClaudeTask(t)
	dir, _ := s.directory(spec.Key)
	event := fixture.ClaudeEvent("UserPromptSubmit", "followup")
	event.ProviderID = fixture.ReportProviderID
	event.Prompt = "Continue"
	if err := s.applySessionEvent("claude", binding, event); err != nil {
		t.Fatal(err)
	}
	fixture.WriteReportRecords(t, path, fixture.ClaudeChangedFailureRecords(binding, record.SessionPrompt(dir, spec), "prompt", false))
	process := exec.Command("sleep", "30")
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = process.Process.Kill(); _ = process.Wait() }()
	if status, err := s.ReconcileSession(context.Background(), spec.Key); err == nil || status.Result != nil {
		t.Fatalf("live work reconciled: %+v %v", status, err)
	}
}

func TestPreparedClaudeReconcilesChangedInputWithPendingToolHooks(t *testing.T) {
	for _, scenario := range []string{
		"folded original only", "unlimited", "failed stop hook", "plain original only",
		"missing result", "unseen tool", "missing duration", "unlinked duration", "later input", "live process",
	} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			s, binding, spec, transcript, _ := rejectedClaudeTask(t)
			dir, _ := s.directory(spec.Key)
			path, _ := s.lifecycleFile(binding)
			var state record.Lifecycle
			var receipt Receipt
			if err := journal.Read(path, &state); err != nil {
				t.Fatal(err)
			}
			if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
				t.Fatal(err)
			}
			spec.Persistent, spec.PreparedFrom = true, "prepared-main"
			since := receipt.DeadlineMS - int64(spec.TimeoutSeconds)*1000
			if scenario == "unlimited" {
				spec.TimeoutSeconds, receipt.DeadlineMS = 0, 0
				if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
					t.Fatal(err)
				}
			}
			specPath := filepath.Join(dir, "spec.json")
			if err := journal.Write(specPath, spec); err != nil {
				t.Fatal(err)
			}
			if scenario == "unlimited" {
				info, err := os.Stat(specPath)
				if err != nil {
					t.Fatal(err)
				}
				since = info.ModTime().UnixMilli()
			}
			state.State = "busy"
			if err := journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			tool := fixture.ClaudeEvent("PreToolUse", "prompt")
			tool.ProviderID, tool.ToolID = binding.ProviderID, "denied-bash"
			if err := s.applySessionEvent("claude", binding, tool); err != nil {
				t.Fatal(err)
			}
			if scenario == "unseen tool" {
				tool.ToolID = "unseen"
				if err := s.applySessionEvent("claude", binding, tool); err != nil {
					t.Fatal(err)
				}
			}
			changed := fixture.ClaudeEvent("UserPromptSubmit", "followup")
			changed.ProviderID, changed.Prompt = binding.ProviderID, "Continue"
			if err := s.applySessionEvent("claude", binding, changed); err != nil {
				t.Fatal(err)
			}

			prompt := record.SessionPrompt(dir, spec)
			if scenario != "plain original only" {
				prompt = "\n\n<pasted_content id=\"transport\">\n" + prompt + "\n</pasted_content id=\"transport\">\n"
			}
			rows := fixture.ClaudeDeniedCompletionTrace(binding, prompt, since)
			stop := rows[4]
			duration := map[string]any{
				"type": "system", "subtype": "turn_duration", "durationMs": 4,
				"parentUuid": rows[3]["uuid"], "sessionId": binding.ProviderID,
				"cwd": binding.Directory, "timestamp": stop["timestamp"],
			}
			rows[4] = duration
			switch scenario {
			case "failed stop hook":
				stop["hookErrors"] = []string{"roami: not found"}
				rows[4] = stop
				rows = append(rows, duration)
			case "missing result":
				rows[3]["parentUuid"] = rows[1]["uuid"]
				rows = append(rows[:2], rows[3:]...)
			case "missing duration":
				rows = rows[:4]
			case "unlinked duration":
				duration["parentUuid"] = rows[1]["uuid"]
			case "later input":
				rows = append(rows, map[string]any{"type": "user", "uuid": "later", "promptId": "followup", "sessionId": binding.ProviderID, "cwd": binding.Directory, "message": map[string]any{"content": changed.Prompt}})
			case "live process":
				child := exec.Command("sleep", "30")
				if err := child.Start(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
			}
			fixture.WriteReportRecords(t, transcript, rows)

			status, err := s.ReconcileSession(ctx, spec.Key)
			var settled record.Lifecycle
			if readErr := journal.Read(path, &settled); readErr != nil {
				t.Fatal(readErr)
			}
			root, errRoot := s.workspaceWriterRoot(ctx, binding.Directory)
			if errRoot != nil {
				t.Fatal(errRoot)
			}
			fence := s.workspaceWriterReady(root)
			if scenario != "folded original only" && scenario != "unlimited" && scenario != "failed stop hook" {
				if err == nil || err.Error() != "SESSION_RECONCILIATION_STOP_UNCONFIRMED" || status.Result != nil {
					t.Fatalf("unconfirmed work reconciled: %+v %v", status, err)
				}
				var blocked *workspaceClaimError
				if settled.State != "unknown" || settled.UnknownReason != "SESSION_PROMPT_MISMATCH" || !settled.Tools[tool.ToolID] || !errors.As(fence, &blocked) {
					t.Fatalf("uncertain work lost its fence: %+v %v", settled, fence)
				}
				return
			}
			r := status.Result
			if err != nil || status.State != "failed" || r == nil || r.Summary != "SESSION_SCOPE_CHANGED_STOPPED" || r.InputStopped == nil || !*r.InputStopped || r.OutcomeKnown == nil || !*r.OutcomeKnown || !record.EvidenceDigest.MatchString(r.StopEvidence) {
				t.Fatalf("changed input was not reconciled: %+v %v", status, err)
			}
			if settled.State != "idle" || settled.UnknownReason != "" || settled.LaunchKey != "" || settled.CompletedKey != spec.Key || len(settled.Tools) != 0 || settled.Binding.ProviderID != binding.ProviderID || fence != nil {
				t.Fatalf("original session or workspace was not released: %+v %v", settled, fence)
			}
			again, err := s.ReconcileSession(ctx, spec.Key)
			if err != nil || again.Result == nil || again.Result.StopEvidence != r.StopEvidence {
				t.Fatalf("repeated reconciliation changed evidence: %+v %v", again, err)
			}
		})
	}
}

func TestPreparedClaudeReconcilesManualTurnsAcrossCompaction(t *testing.T) {
	for _, scenario := range []string{
		"complete", "no tracked tools", "wrong original input", "missing original tool result",
		"missing later tool result", "later user", "later assistant", "later API request", "stale branch",
		"blocked stop", "stop added context", "invalid duration", "foreign duration",
	} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			s, binding, spec, transcript, _ := rejectedClaudeTask(t)
			dir, _ := s.directory(spec.Key)
			path, _ := s.lifecycleFile(binding)
			var state record.Lifecycle
			var receipt Receipt
			if err := journal.Read(path, &state); err != nil {
				t.Fatal(err)
			}
			if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
				t.Fatal(err)
			}
			spec.Persistent, spec.PreparedFrom = true, "prepared-main"
			if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
				t.Fatal(err)
			}
			state.State = "busy"
			if err := journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			if scenario != "no tracked tools" {
				tool := fixture.ClaudeEvent("PreToolUse", state.TurnID)
				tool.ProviderID, tool.ToolID = binding.ProviderID, "denied-bash"
				if err := s.applySessionEvent("claude", binding, tool); err != nil {
					t.Fatal(err)
				}
			}
			changed := fixture.ClaudeEvent("UserPromptSubmit", "manual-1")
			changed.ProviderID, changed.Prompt = binding.ProviderID, "继续"
			if err := s.applySessionEvent("claude", binding, changed); err != nil {
				t.Fatal(err)
			}

			since := receipt.DeadlineMS - int64(spec.TimeoutSeconds)*1000
			prompt := record.SessionPrompt(dir, spec)
			if scenario == "wrong original input" {
				prompt += "\nchanged"
			}
			rows := fixture.ClaudeDeniedCompletionTrace(binding, prompt, since)[:4]
			entry := func(kind, id, parent string, offset int64) map[string]any {
				return map[string]any{"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID,
					"cwd": binding.Directory, "timestamp": time.UnixMilli(since + offset).UTC().Format(time.RFC3339Nano)}
			}
			user := func(id, parent, promptID string, offset int64, content any) map[string]any {
				row := entry("user", id, parent, offset)
				row["promptId"], row["message"] = promptID, map[string]any{"content": content}
				return row
			}
			duration := func(id, parent string, offset int64) map[string]any {
				row := entry("system", id, parent, offset)
				row["subtype"], row["durationMs"] = "turn_duration", 0
				return row
			}
			if scenario == "missing original tool result" {
				rows[3]["parentUuid"] = rows[1]["uuid"]
				rows = append(rows[:2], rows[3])
			}
			firstManual := user("manual-1", "owned-final", "manual-1", 6, changed.Prompt)
			caveat := user("compact-caveat", "manual-1", "compact", 7, claude.ClaudeLocalCommandCaveat)
			caveat["isMeta"] = true
			boundary := entry("system", "compact", "", 8)
			boundary["subtype"], boundary["parentUuid"] = "compact_boundary", nil
			boundary["logicalParentUuid"] = "compact-caveat"
			summary := user("compact-summary", "compact", "compact", 9, "This session is being continued from a previous conversation.")
			summary["isCompactSummary"], summary["isVisibleInTranscriptOnly"] = true, true
			command := user("compact-command", "compact-summary", "compact", 10, "<command-name>/compact</command-name>\n<command-message>compact</command-message>\n<command-args></command-args>")
			output := user("compact-output", "compact-command", "compact", 11, "<local-command-stdout>Compacted</local-command-stdout>")
			rows = append(rows, duration("original-duration", "owned-final", 5), firstManual, caveat, boundary, summary, command, output,
				map[string]any{"type": "api-request-route", "sessionId": binding.ProviderID},
				map[string]any{"type": "queue-operation", "operation": "dequeue", "sessionId": binding.ProviderID},
				user("manual-2", "compact-output", "manual-2", 12, "怎么都不干活了"))
			toolCall := entry("assistant", "later-tool", "manual-2", 13)
			toolCall["message"] = map[string]any{"content": []map[string]any{{"type": "tool_use", "name": "Read", "id": "later-read"}}}
			rows = append(rows, toolCall)
			finalParent := "later-tool"
			if scenario != "missing later tool result" {
				rows = append(rows, user("later-result", "later-tool", "manual-2", 14,
					[]map[string]any{{"type": "tool_result", "tool_use_id": "later-read", "content": "found"}}))
				finalParent = "later-result"
			}
			final := entry("assistant", "final-answer", finalParent, 15)
			final["promptId"] = "manual-2"
			final["message"] = map[string]any{"stop_reason": "end_turn", "content": "已完成"}
			hook := entry("system", "stop", "final-answer", 16)
			hook["subtype"], hook["hookErrors"] = "stop_hook_summary", []string{"roami: not found"}
			hook["preventedContinuation"], hook["failedHookErrorIndexes"] = false, []int{0}
			end := duration("final-duration", "stop", 17)
			rows = append(rows, final, hook, end, map[string]any{"type": "last-prompt", "sessionId": binding.ProviderID})
			switch scenario {
			case "later user":
				rows = append(rows, user("manual-3", "final-answer", "manual-3", 18, "还有一件事"))
			case "later assistant":
				later := entry("assistant", "later-answer", "final-answer", 18)
				later["message"] = final["message"]
				rows = append(rows, later)
			case "later API request":
				rows = append(rows, map[string]any{"type": "api-request-route"})
			case "stale branch":
				final["parentUuid"] = "compact-output"
			case "blocked stop":
				hook["preventedContinuation"] = true
			case "stop added context":
				hook["hookAdditionalContext"] = []string{"Continue working"}
			case "invalid duration":
				end["durationMs"] = -1
			case "foreign duration":
				end["sessionId"] = "other-session"
			}
			fixture.WriteReportRecords(t, transcript, rows)

			status, err := s.ReconcileSession(ctx, spec.Key)
			var settled record.Lifecycle
			if err := journal.Read(path, &settled); err != nil {
				t.Fatal(err)
			}
			if scenario != "complete" && scenario != "no tracked tools" {
				if err == nil || err.Error() != "SESSION_RECONCILIATION_STOP_UNCONFIRMED" || status.Result != nil ||
					settled.State != "unknown" || settled.UnknownReason != "SESSION_PROMPT_MISMATCH" ||
					settled.LaunchKey != spec.Key || !settled.Tools["denied-bash"] {
					t.Fatalf("unconfirmed window settled: status=%+v lifecycle=%+v err=%v", status, settled, err)
				}
				return
			}
			data, errRead := os.ReadFile(transcript)
			if errRead != nil {
				t.Fatal(errRead)
			}
			result := status.Result
			if err != nil || status.State != "failed" || result == nil || result.State != "failed" ||
				result.Summary != "SESSION_SCOPE_CHANGED_STOPPED" || result.ExitCode != -1 ||
				result.InputStopped == nil || !*result.InputStopped || result.OutcomeKnown == nil || !*result.OutcomeKnown ||
				result.StopEvidence != record.Hash(string(data)) || result.FinishedMS != since+17 {
				t.Fatalf("stopped window was not settled: %+v %v", result, err)
			}
			if settled.State != "idle" || settled.UnknownReason != "" || settled.LaunchKey != "" ||
				settled.CompletedKey != spec.Key || len(settled.Tools) != 0 || settled.Binding.ProviderID != binding.ProviderID {
				t.Fatalf("session was not released: %+v", settled)
			}
		})
	}
}
