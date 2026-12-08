package agentexecution

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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
	for _, scenario := range []string{"complete", "unlimited", "failed stop hook", "missing result", "unseen tool", "missing duration", "unlinked duration", "later input", "live process"} {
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

			rows := fixture.ClaudeDeniedCompletionTrace(binding, record.SessionPrompt(dir, spec), since)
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
			if scenario != "complete" && scenario != "unlimited" && scenario != "failed stop hook" {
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
