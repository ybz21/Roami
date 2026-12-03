package agentexecution

import (
	"context"
	"os/exec"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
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
