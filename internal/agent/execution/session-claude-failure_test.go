package agentexecution

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func rejectedClaudeTask(t *testing.T) (Service, SessionBinding, Spec, string, []map[string]any) {
	t.Helper()
	s, binding := sessionFixture(t)
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	for _, event := range []SessionEvent{fixture.ClaudeEvent("UserPromptSubmit", "seed"), fixture.ClaudeEvent("Stop", "seed"), fixture.ClaudeEvent("Notification", "seed")} {
		event.ProviderID = fixture.ReportProviderID
		event.Prompt = "manual seed"
		event.StopAssistant = "ready"
		event.NotificationType = "idle_prompt"
		if err := s.applySessionEvent("claude", binding, event); err != nil {
			t.Fatal(err)
		}
	}
	spec := Spec{Key: "claude-rejected", Executor: "claude", SessionID: binding.ID, Prompt: "Read evidence without publication", TimeoutSeconds: 120}
	receipt, err := s.Launch(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	binding = *receipt.Binding
	prompt, _ := os.ReadFile(filepath.Join(s.Runtime.DataDir, "prompt"))
	event := fixture.ClaudeEvent("UserPromptSubmit", "prompt")
	event.ProviderID = fixture.ReportProviderID
	event.Prompt = string(prompt)
	if err := s.applySessionEvent("claude", binding, event); err != nil {
		t.Fatal(err)
	}
	failure := fixture.ClaudeEvent("StopFailure", "prompt")
	failure.ProviderID = fixture.ReportProviderID
	if err := s.applySessionEvent("claude", binding, failure); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(home, "projects", "workspace")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	return s, binding, spec, filepath.Join(directory, fixture.ReportProviderID+".jsonl"), fixture.ClaudeFailureRecords(binding, string(prompt), "prompt")
}

func TestClaudeRejectionSettlesAndReusesOriginalProvider(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "failed", true: "cancelled"}[cancel], func(t *testing.T) {
			s, binding, spec, path, records := rejectedClaudeTask(t)
			if cancel {
				if _, err := s.Cancel(spec.Key); err != nil {
					t.Fatal(err)
				}
			}
			fixture.WriteReportRecords(t, path, records)
			status, err := s.Status(spec.Key)
			want := "failed"
			if cancel {
				want = "cancelled"
			}
			if err != nil || status.State != want || status.Result == nil || status.Result.InputStopped == nil || !*status.Result.InputStopped || status.Result.OutcomeKnown == nil || !*status.Result.OutcomeKnown || len(status.Result.StopEvidence) != 64 || status.Binding.ProviderID != fixture.ReportProviderID {
				t.Fatalf("status %+v %v", status, err)
			}
			again, err := s.Status(spec.Key)
			if err != nil || again.Result.FinishedMS != status.Result.FinishedMS {
				t.Fatal("receipt changed")
			}
			spec.Key = "claude-followup"
			spec.Prompt = "Continue after model repair"
			continued, err := s.Launch(context.Background(), spec)
			if err != nil || continued.Session != binding.ID || continued.Binding.ProviderID != fixture.ReportProviderID {
				t.Fatalf("provider replaced: %+v %v", continued, err)
			}
			old, _ := s.Status("claude-rejected")
			if old.Result == nil || old.State != want {
				t.Fatal("old failure receipt lost")
			}
		})
	}
}

func TestClaudeRejectionRetainsUnknownWithPendingWork(t *testing.T) {
	for _, mode := range []string{"tool", "process"} {
		t.Run(mode, func(t *testing.T) {
			s, binding, spec, path, records := rejectedClaudeTask(t)
			fixture.WriteReportRecords(t, path, records)
			if mode == "tool" {
				file, _ := s.lifecycleFile(binding)
				var state record.Lifecycle
				if err := journal.Read(file, &state); err != nil {
					t.Fatal(err)
				}
				state.Tools["pending"] = true
				if err := journal.Write(file, state); err != nil {
					t.Fatal(err)
				}
			} else {
				command := exec.Command("sleep", "30")
				if err := command.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = command.Process.Kill(); _ = command.Wait() }()
			}
			status, err := s.Status(spec.Key)
			if err != nil || status.Result != nil || status.State != "unknown" {
				t.Fatalf("pending work settled: %+v %v", status, err)
			}
		})
	}
}
