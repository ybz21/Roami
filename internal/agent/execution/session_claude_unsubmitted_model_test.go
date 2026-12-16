package agentexecution

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/agents/claude"
)

func TestMissingClaudeUnsubmittedModelSelectionRequiresPriorStopAndLocalOnlySuffix(t *testing.T) {
	for _, mode := range []string{"confirmed", "metered binding restore", "ended", "later model request", "stale selection", "foreign directory", "unverified prefix", "pending tool", "changed proof"} {
		t.Run(mode, func(t *testing.T) {
			s, spec, receipt, transcript := missingClaudeRejection(t)
			binding := *receipt.Binding
			dir, _ := s.directory(spec.Key)
			origin := "prepared"
			previous := Spec{Key: "previous", Persistent: true, Executor: "claude", SessionID: receipt.Session, PreparedFrom: origin, Prompt: "Previous work"}
			priorDir, _ := s.directory(previous.Key)
			if err := os.MkdirAll(priorDir, 0700); err != nil {
				t.Fatal(err)
			}
			receipt.State = "submitting"
			spec.TimeoutSeconds, receipt.DeadlineMS, spec.PreparedFrom = 0, 0, origin
			now := time.Now()
			priorStamp, since := now.Add(-time.Minute), now.Add(-30*time.Second)
			for path, value := range map[string]any{
				filepath.Join(dir, "spec.json"):         spec,
				filepath.Join(dir, "receipt.json"):      receipt,
				filepath.Join(priorDir, "spec.json"):    previous,
				filepath.Join(priorDir, "receipt.json"): receipt,
			} {
				if err := journal.Write(path, value); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chtimes(filepath.Join(dir, "spec.json"), since, since); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(filepath.Join(priorDir, "spec.json"), priorStamp, priorStamp); err != nil {
				t.Fatal(err)
			}
			prompt := record.SessionPrompt(priorDir, previous)
			records := fixture.ClaudeFailureRecords(binding, prompt, "previous-prompt")[:2]
			records[0]["uuid"] = "previous-user"
			records[1]["parentUuid"] = "previous-user"
			records[0]["timestamp"] = priorStamp.Add(time.Millisecond).UTC().Format(time.RFC3339Nano)
			finished := priorStamp.Add(2 * time.Millisecond)
			records[1]["timestamp"] = finished.UTC().Format(time.RFC3339Nano)
			records[1]["apiErrorStatus"] = 503
			records[1]["error"] = "server_error"
			records[1]["message"].(map[string]any)["content"] = []any{map[string]any{
				"type": "text", "text": `API Error: 503 {"error":{"code":"MODEL_ROUTE_NO_AVAILABLE_MEMBER"}}`,
			}}
			fixture.WriteReportRecords(t, transcript, records)
			prefix, err := os.ReadFile(transcript)
			if err != nil {
				t.Fatal(err)
			}
			stop := fmt.Sprintf("%x", sha256.Sum256(prefix))
			if mode == "unverified prefix" {
				stop = fmt.Sprintf("%064x", 7)
			}
			known := true
			stopped := Result{State: "failed", ErrorCode: "MODEL_ROUTE_NO_AVAILABLE_MEMBER", FinishedMS: finished.UnixMilli(),
				InputStopped: &known, OutcomeKnown: &known, StopEvidence: stop}
			if err := journal.Write(filepath.Join(priorDir, "result.json"), stopped); err != nil {
				t.Fatal(err)
			}
			localTime := now.Add(-5 * time.Second)
			if mode == "stale selection" {
				localTime = since.Add(-time.Millisecond)
			}
			local := fixture.ClaudeModelLocalSelection(binding, localTime.UTC().Format(time.RFC3339Nano))
			if mode == "foreign directory" {
				local[0]["cwd"] = t.TempDir()
			}
			records = append(records, map[string]any{"type": "file-history-snapshot"})
			records = append(records, local...)
			if mode == "later model request" {
				records = append(records, map[string]any{"type": "api-request"})
			}
			fixture.WriteReportRecords(t, transcript, records)
			statePath, _ := s.lifecycleFile(binding)
			state := record.Lifecycle{
				Binding: binding, Workspace: receipt.Workspace, Executor: "claude", State: "submitting",
				LaunchKey: spec.Key, CompletedKey: previous.Key, TurnID: "previous-prompt", PromptHash: record.Hash(prompt),
			}
			if mode == "ended" {
				state.State, state.UnknownReason = "unknown", "SESSION_INTERRUPTED"
			}
			if mode == "pending tool" {
				state.Tools = map[string]bool{"pending": true}
			}
			if err := journal.Write(statePath, state); err != nil {
				t.Fatal(err)
			}
			status, err := s.ReconcileSession(context.Background(), spec.Key)
			switch mode {
			case "confirmed", "metered binding restore", "ended", "changed proof":
			default:
				if err == nil || status.Result != nil {
					t.Fatalf("uncertain input was settled: %+v %v", status, err)
				}
				return
			}
			if err != nil || status.Result == nil || status.Result.ErrorCode != claude.ClaudeUnsubmittedModelCode ||
				status.Result.ExecutionStarted == nil || *status.Result.ExecutionStarted || !*status.Result.InputStopped || !*status.Result.OutcomeKnown {
				t.Fatalf("local only input was not recovered: %+v %v", status, err)
			}
			state = record.Lifecycle{}
			if err := journal.Read(statePath, &state); err != nil {
				t.Fatal(err)
			}
			next := Spec{Key: "same-provider", Executor: "claude", SessionID: binding.ID, Persistent: true,
				ResumeFrom: spec.Key, ResumeProvider: binding.ProviderID, Model: "free"}
			if mode == "metered binding restore" {
				next.AllowMetered = true
				state.SelectedModel = &record.ClaudeModelSelection{ModelSelectionSpec: record.ModelSelectionSpec{Model: "free", AllowMetered: true}}
				source := providerRecoverySource{Spec: spec, Receipt: receipt, Lifecycle: state}
				if _, err := s.providerRecovery(context.Background(), next, source); err == nil || err.Error() != "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE" {
					t.Fatalf("metered model override accepted: %v", err)
				}
				next.RestoreBinding = true
			}
			source := providerRecoverySource{Spec: spec, Receipt: receipt, Lifecycle: state}
			if mode == "changed proof" {
				records = append(records, map[string]any{"type": "api-request"})
				fixture.WriteReportRecords(t, transcript, records)
			}
			got, err := s.providerRecovery(context.Background(), next, source)
			if mode == "changed proof" {
				if err == nil || err.Error() != "SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE" {
					t.Fatalf("altered transcript did not fail its proof: %v", err)
				}
			} else if err != nil || got.Directory != binding.Directory {
				t.Fatalf("original provider recovery rejected: %+v %v", got, err)
			}
		})
	}
}
