package agentexecution

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestUntrackedCodexReconciliationPreservesMemberAndNeverReplaysInput(t *testing.T) {
	s, binding, spec, records := changedInputFixture(t)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	for _, r := range records {
		r["timestamp"] = stamp
	}
	more := fixture.CompletionRecords(binding, "later-turn", "later manual instruction")[1:]
	for _, r := range more {
		r["timestamp"] = stamp
	}
	records = append(records, more...)
	fixture.SaveCompletionRecords(t, os.Getenv("CODEX_HOME"), records)
	path, _ := s.lifecycleFile(binding)
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	state.UnknownReason, state.TurnID, state.PromptHash = "SESSION_START_UNTRACKED", "old-turn", record.Hash("old assignment")
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(s.Runtime.DataDir, "submits"))
	result, err := s.ReconcileSession(context.Background(), spec.Key)
	if err != nil || result.State != "failed" || result.Result == nil || result.Result.InputStopped == nil || !*result.Result.InputStopped || result.Result.OutcomeKnown == nil || !*result.Result.OutcomeKnown {
		t.Fatalf("not reconciled: %+v %v", result, err)
	}
	if result.Binding.ProviderID != binding.ProviderID || result.Binding.Pane != binding.Pane {
		t.Fatal("original member changed")
	}
	after, _ := os.ReadFile(filepath.Join(s.Runtime.DataDir, "submits"))
	if string(before) != string(after) {
		t.Fatal("replayed input")
	}
	next := spec
	next.Key = "continue-original"
	next.Prompt = "Reconcile publication, do not resend"
	resumed, err := s.Launch(context.Background(), next)
	if err != nil || resumed.Binding == nil || resumed.Binding.ProviderID != binding.ProviderID {
		t.Fatalf("cannot continue original: %+v %v", resumed, err)
	}
}

func TestStatusAutomaticallySettlesOnlyProvenUntrackedCodexLaunch(t *testing.T) {
	for _, mode := range []string{"valid", "cancelled", "wrong-prompt", "pending-tool", "foreign-hook", "other-spec", "old-transcript"} {
		t.Run(mode, func(t *testing.T) {
			s, binding, spec, records := changedInputFixture(t)
			stamp := time.Now().UTC().Format(time.RFC3339Nano)
			if mode != "old-transcript" {
				for _, r := range records {
					r["timestamp"] = stamp
				}
			}
			if mode == "wrong-prompt" {
				records[2]["payload"].(map[string]any)["content"] = []any{map[string]any{"type": "input_text", "text": "unrelated task"}}
			}
			fixture.SaveCompletionRecords(t, os.Getenv("CODEX_HOME"), records)
			path, _ := s.lifecycleFile(binding)
			var state record.Lifecycle
			if err := journal.Read(path, &state); err != nil {
				t.Fatal(err)
			}
			state.UnknownReason, state.TurnID, state.PromptHash = "SESSION_START_UNTRACKED", "stale-turn", record.Hash("stale-prompt")
			switch mode {
			case "pending-tool":
				state.Tools["pending"] = true
			case "foreign-hook":
				state.ProviderConflict = &record.ProviderConflict{Executor: "codex", Hook: "PreToolUse", ProviderID: "foreign"}
			case "other-spec":
				spec.SessionID = "other-session"
				dir, _ := s.directory(spec.Key)
				if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
					t.Fatal(err)
				}
			}
			if err := journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			if mode == "cancelled" {
				dir, _ := s.directory(spec.Key)
				if err := os.WriteFile(filepath.Join(dir, "cancel.json"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadFile(filepath.Join(s.Runtime.DataDir, "submits"))
			status, err := s.Status(spec.Key)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "valid" || mode == "cancelled" {
				expected := "failed"
				if mode == "cancelled" {
					expected = "cancelled"
				}
				if status.State != expected || status.Result == nil || status.Result.InputStopped == nil || !*status.Result.InputStopped || status.Result.OutcomeKnown == nil || !*status.Result.OutcomeKnown || len(status.Result.StopEvidence) != 64 {
					t.Fatalf("no automatic stop: %+v", status)
				}
				dir, _ := s.directory(spec.Key)
				var proof record.CompletionSource
				if err := journal.Read(filepath.Join(dir, "completion-source.json"), &proof); err != nil || proof.TurnID != "" {
					t.Fatalf("stale turn claimed: %+v %v", proof, err)
				}
			} else if status.State != "unknown" || status.Result != nil {
				t.Fatalf("unproven stop: %+v", status)
			}
			after, _ := os.ReadFile(filepath.Join(s.Runtime.DataDir, "submits"))
			if string(after) != string(before) {
				t.Fatal("replayed input")
			}
		})
	}
}
