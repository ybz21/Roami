package agentexecution

import (
	"context"
	"testing"

	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
)

const mcodeTestID = "mvs_021813f393244ed09bfa34fc8eeac235"

func TestMCodeResidentTUIContract(t *testing.T) {
	adapter, ok := residentTUIAdapter("mcode")
	if !ok || !adapter.StrictInitialBinding() {
		t.Fatal("missing strict resident adapter")
	}
	if _, ok := adapter.(ForeignCompletionExemptor); ok {
		t.Fatal("MCode must not exempt foreign completion")
	}
	for _, id := range []string{"../" + mcodeTestID, mcodeTestID + ";", mcodeTestID + "*", "/" + mcodeTestID, ""} {
		if adapter.ValidConversationID(id) {
			t.Errorf("accepted %q", id)
		}
	}
	if !adapter.ValidConversationID(mcodeTestID) {
		t.Fatal("rejected the real session format")
	}
	args, clear, ok := agentlifecycle.ResumeInteractiveArgs("mcode", mcodeTestID)
	if !ok || !clear || len(args) != 2 || args[0] != "--session" || args[1] != mcodeTestID {
		t.Fatalf("resume flags: %q, %v, %v", args, clear, ok)
	}
	_, completed, ignored := adapter.NormalizeEvent(SessionEvent{Hook: "Stop", ProviderID: mcodeTestID, TurnID: "turn_mxgaujhw_tey21k", StopAssistant: "reply"})
	if completed || ignored {
		t.Fatal("Stop must record a foreign-session conflict without proving completion")
	}
	decoded, _, _ := adapter.NormalizeEvent(SessionEvent{Hook: "UserPromptSubmit", ProviderID: mcodeTestID, TurnID: "turn_bad/format"})
	if decoded.TurnID != "" {
		t.Fatal("invalid turn identity was retained")
	}
}

func TestMCodePreparerFailsClosedWhenMissingBinary(t *testing.T) {
	path := t.TempDir()
	_, env, supported, err := agentlifecycle.PrepareInteractiveConfig(context.Background(), "mcode", agentlifecycle.SessionOptions{
		Binary: path + "/missing", Executable: path + "/roami", Directory: path, DataDir: path,
	})
	if !supported || err == nil || env != nil {
		t.Fatalf("unsupported installation returned profile: %v %v %v", env, supported, err)
	}
}
