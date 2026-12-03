package agentexecution

import (
	"context"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
)

func TestModelOverrideRequiresClaudeProviderRecovery(t *testing.T) {
	service := testService(t)
	base := Spec{Key: "fixture", Executor: "claude", SessionID: "session", Model: "configured-vision", Prompt: "continue"}
	for _, spec := range []Spec{
		base,
		{Key: base.Key, Executor: "codex", SessionID: base.SessionID, Model: base.Model, Prompt: base.Prompt, ResumeFrom: "prior", ResumeProvider: fixture.CompletionThread},
		{Key: base.Key, Executor: base.Executor, SessionID: base.SessionID, Model: base.Model, Prompt: base.Prompt, ResumeFrom: "prior"},
	} {
		if _, err := service.Launch(context.Background(), spec); err == nil || err.Error() != "INVALID_SESSION_EXECUTION_SPEC" {
			t.Fatalf("unscoped override accepted: %v", err)
		}
	}
}
