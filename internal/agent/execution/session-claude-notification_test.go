package agentexecution

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeBackgroundNotificationPreservesTaskUntilStopAndIdle(t *testing.T) {
	s, binding := sessionFixture(t)
	seedClaudeSession(t, s, binding)
	spec := startClaudeTask(t, s, binding, "claude-notification")
	path, _ := s.lifecycleFile(binding)
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	state.Binding.ProviderID = fixture.ReportProviderID
	providerHome := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", providerHome)
	transcript := filepath.Join(providerHome, "projects", "workspace", fixture.ReportProviderID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0700); err != nil {
		t.Fatal(err)
	}
	tool := fixture.ClaudeEvent("PreToolUse", state.TurnID)
	tool.ProviderID, tool.ToolID = fixture.ReportProviderID, "background-launch"
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}
	dir, _ := s.directory(spec.Key)
	var receipt Receipt
	if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.Binding.ProviderID = fixture.ReportProviderID
	if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
		t.Fatal(err)
	}
	if err := s.applySessionEvent("claude", binding, tool); err != nil {
		t.Fatal(err)
	}
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	notice := "<task-notification><task-id>background</task-id><status>completed</status></task-notification>"
	fixture.WriteReportRecords(t, transcript, []map[string]any{
		{"type": "user", "sessionId": fixture.ReportProviderID, "promptId": state.TurnID, "cwd": binding.Directory, "message": map[string]any{"content": record.SessionPrompt(dir, spec)}},
		fixture.ClaudeNotificationRecord(state.Binding, notice),
	})
	notification := fixture.ClaudeEvent("UserPromptSubmit", state.TurnID)
	notification.ProviderID, notification.Prompt = fixture.ReportProviderID, notice
	for i := 0; i < 2; i++ {
		if err := s.applySessionEvent("claude", binding, notification); err != nil {
			t.Fatal(err)
		}
	}
	var after record.Lifecycle
	if err := journal.Read(path, &after); err != nil || !reflect.DeepEqual(after, state) {
		t.Fatalf("background notice changed task binding or tools: %+v %v", after, err)
	}
	if status, err := s.Status(spec.Key); err != nil || status.Result != nil || status.State != "running" {
		t.Fatalf("notification completed task: %+v %v", status, err)
	}
	stop := fixture.ClaudeEvent("Stop", state.TurnID)
	stop.ProviderID, stop.StopAssistant = fixture.ReportProviderID, "Verified report"
	idle := fixture.ClaudeEvent("Notification", state.TurnID)
	idle.ProviderID, idle.NotificationType = fixture.ReportProviderID, "idle_prompt"
	tool.Hook = "PostToolUseFailure"
	for _, event := range []SessionEvent{tool, stop, notification} {
		if err := s.applySessionEvent("claude", binding, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := journal.Read(path, &after); err != nil || after.ClaudeStop != nil || after.State != "busy" {
		t.Fatalf("notification retained a stale Stop: %+v %v", after, err)
	}
	probe := after
	probeIdle := idle
	probeIdle.TurnID = idle.PromptID
	if _, completed := claude.ObserveClaudeStop(&probe, &probeIdle); completed {
		t.Fatal("idle completed work using a Stop from before the notification")
	}
	for _, event := range []SessionEvent{stop, idle} {
		if err := s.applySessionEvent("claude", binding, event); err != nil {
			t.Fatal(err)
		}
	}
	if status, err := s.Status(spec.Key); err != nil || status.Result == nil || status.State != "succeeded" || status.Result.Summary != stop.StopAssistant {
		t.Fatalf("task failed to settle after notification: %+v %v", status, err)
	}
}
