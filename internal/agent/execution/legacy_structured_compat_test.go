package agentexecution

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestLegacyStructuredRecordsDecodeSafelyAndRefuseNewContinuations(t *testing.T) {
	for _, provider := range []string{"antigravity", "opencode", "pi"} {
		t.Run(provider, func(t *testing.T) {
			s, binding := sessionFixture(t)
			snapshot, scope, scoped, err := process.PaneSnapshot(binding.PID)
			if err != nil {
				t.Fatal(err)
			}
			binding.ProviderID, binding.Scope, binding.Processes = "fixture-session", scope, scoped
			if provider == "antigravity" {
				binding.ProviderID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
			}
			binding.ForeignProcesses = map[int]string{}
			descendants := process.Descendants(snapshot, binding.PID)
			for pid, token := range scoped {
				if descendants[pid] == "" {
					binding.ForeignProcesses[pid] = token
				}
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

			// Finished historical structured records still decode cleanly via Status().
			doneKey := "legacy-finished-" + provider
			doneDir, err := s.directory(doneKey)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.MkdirAll(doneDir, 0700); err != nil {
				t.Fatal(err)
			}
			stopped := true
			if err = journal.Write(filepath.Join(doneDir, "spec.json"), Spec{Key: doneKey, Executor: provider, Persistent: true}); err != nil {
				t.Fatal(err)
			}
			if err = journal.Write(filepath.Join(doneDir, "receipt.json"), Receipt{State: "running", Session: binding.ID, Binding: &binding}); err != nil {
				t.Fatal(err)
			}
			if err = journal.Write(filepath.Join(doneDir, "result.json"), Result{State: "succeeded", Summary: "legacy answer", InputStopped: &stopped, OutcomeKnown: &stopped}); err != nil {
				t.Fatal(err)
			}
			status, err := s.Status(doneKey)
			if err != nil || status.State != "succeeded" || status.Result == nil || status.Result.Summary != "legacy answer" {
				t.Fatalf("finished historical structured record failed to decode: %+v %v", status, err)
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
