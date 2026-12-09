package agentexecution

import (
	"context"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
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
		t.Fatal("Stop cannot prove completion")
	}
	decoded, _, _ := adapter.NormalizeEvent(SessionEvent{Hook: "UserPromptSubmit", ProviderID: mcodeTestID, TurnID: "turn_bad/format"})
	if decoded.TurnID != "" {
		t.Fatal("invalid turn identity was retained")
	}
}

func TestMCodeForeignStopInvalidatesState(t *testing.T) {
	service, binding := fakePaneService(t)
	binding.ProviderID = mcodeTestID
	path, err := service.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	const foreign = "mvs_521813f393244ed09bfa34fc8eeac235"
	state := record.Lifecycle{
		Executor: "mcode", Binding: binding, State: "busy", LaunchKey: "local-turn",
		TurnID: "turn_mxgaujhw_tey21k",
	}
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}
	err = service.ObserveSessionEvent(context.Background(), "mcode", binding.Pane, SessionEvent{
		Hook: "Stop", ProviderID: foreign, TurnID: "turn_mxgaujhw_foreign", StopAssistant: "foreign output",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	if state.State != "unknown" || state.UnknownReason != "SESSION_PROVIDER_CHANGED" || state.ProviderConflict == nil ||
		state.ProviderConflict.ProviderID != foreign || state.Binding.ProviderID != mcodeTestID {
		t.Fatalf("foreign Stop did not fence the original turn: %+v", state)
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
