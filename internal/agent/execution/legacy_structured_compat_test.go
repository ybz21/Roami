package agentexecution

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestLegacyStructuredRecordsDecodeSafelyAndRefuseNewContinuations(t *testing.T) {
	for _, provider := range []string{"antigravity", "opencode", "pi"} {
		t.Run(provider, func(t *testing.T) {
			s, binding := preparedNativePane(t)
			binding.ProviderID = "fixture-session"
			if provider == "antigravity" {
				binding.ProviderID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
			}
			path, err := s.lifecycleFile(binding)
			if err != nil {
				t.Fatal(err)
			}
			state := record.Lifecycle{
				Structured: true,
				Model:      "fixture/model",
				Permission: "auto",
				Binding:    binding,
				Executor:   provider,
				State:      "idle",
				Tools:      map[string]bool{},
			}
			if err = journal.Write(path, state); err != nil {
				t.Fatal(err)
			}

			// Continuing a historical Structured: true session must fail closed, never emit a structured turn.
			spec := Spec{Key: "legacy-followup", Executor: provider, SessionID: binding.ID, Prompt: "continue"}
			if _, err = s.Launch(context.Background(), spec); err == nil || err.Error() != "SESSION_LIFECYCLE_UNAVAILABLE" {
				t.Fatalf("historical structured session was admitted for continuation: %v", err)
			}

			// Finished historical structured records still decode cleanly via Status(),
			// but PreparedSession, preparedSelection, and ObserveRecovery must reject them.
			doneKey := "legacy-finished-" + provider
			doneDir, err := s.directory(doneKey)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.MkdirAll(doneDir, 0700); err != nil {
				t.Fatal(err)
			}
			stopped := true
			doneSpec := Spec{Key: doneKey, Executor: provider, Model: state.Model, Persistent: true}
			doneWorkspace := Workspace{Directory: binding.Directory}
			doneReceipt := Receipt{State: "running", Session: binding.ID, Binding: &binding, Workspace: &doneWorkspace}
			doneResult := Result{State: "succeeded", Summary: "legacy answer", InputStopped: &stopped, OutcomeKnown: &stopped}
			state.State, state.LaunchKey, state.CompletedKey = "idle", "", doneKey
			state.Workspace = &doneWorkspace
			if err = journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			if err = journal.Write(filepath.Join(doneDir, "spec.json"), doneSpec); err != nil {
				t.Fatal(err)
			}
			if err = journal.Write(filepath.Join(doneDir, "receipt.json"), doneReceipt); err != nil {
				t.Fatal(err)
			}
			if err = journal.Write(filepath.Join(doneDir, "result.json"), doneResult); err != nil {
				t.Fatal(err)
			}
			status, err := s.Status(doneKey)
			if err != nil || status.State != "succeeded" || status.Result == nil || status.Result.Summary != "legacy answer" {
				t.Fatalf("finished historical structured record failed to decode: %+v %v", status, err)
			}
			if _, err = preparedSelection(doneKey, doneSpec, doneReceipt, state, doneResult); err == nil || err.Error() != "SESSION_PREPARATION_UNCONFIRMED" {
				t.Fatalf("preparedSelection admitted historical structured session: %v", err)
			}
			if _, err = s.PreparedSession(doneKey); err == nil || err.Error() != "SESSION_LIFECYCLE_UNAVAILABLE" {
				t.Fatalf("PreparedSession admitted historical structured session: %v", err)
			}
			if _, err = s.ObserveRecovery(context.Background(), doneKey); err == nil || err.Error() != "SESSION_LIFECYCLE_UNAVAILABLE" {
				t.Fatalf("ObserveRecovery admitted historical structured session: %v", err)
			}

			// Unfinished historical structured records decode safely as unknown without crashing.
			pendingKey := "legacy-pending-" + provider
			pendingDir, err := s.directory(pendingKey)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.MkdirAll(pendingDir, 0700); err != nil {
				t.Fatal(err)
			}
			state.State, state.LaunchKey = "submitting", pendingKey
			if err = journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			if err = journal.Write(filepath.Join(pendingDir, "spec.json"), Spec{Key: pendingKey, Executor: provider, Persistent: true}); err != nil {
				t.Fatal(err)
			}
			if err = journal.Write(filepath.Join(pendingDir, "receipt.json"), Receipt{State: "running", Session: binding.ID, Binding: &binding}); err != nil {
				t.Fatal(err)
			}
			pendingStatus, err := s.Status(pendingKey)
			if err != nil || pendingStatus.State != "unknown" {
				t.Fatalf("unfinished historical structured record should report unknown safely: %+v %v", pendingStatus, err)
			}
			if err = s.CheckExecutionPeer(binding.Pane, os.Getpid(), pendingKey); err == nil {
				t.Fatal("historical structured record must not pass resident peer check")
			}
		})
	}
}
