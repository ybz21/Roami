package agentexecution

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func claudeModelLocalSelection(binding SessionBinding, timestamp string) []map[string]any {
	message := []string{
		claudeLocalCommandCaveat,
		"<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args></command-args>",
		"<local-command-stdout>Set model to `gateway/model:free` and saved as your default for new sessions</local-command-stdout>",
	}
	ids := []string{"10000000-0000-4000-8000-000000000001", "10000000-0000-4000-8000-000000000002", "10000000-0000-4000-8000-000000000003"}
	var records []map[string]any
	for index, content := range message {
		record := map[string]any{
			"type": "user", "isMeta": index == 0, "uuid": ids[index], "promptId": "model-dialog",
			"cwd": binding.Directory, "sessionId": binding.ProviderID, "timestamp": timestamp,
			"message": map[string]any{"role": "user", "content": content},
		}
		if index > 0 {
			record["parentUuid"] = ids[index-1]
		}
		records = append(records, record)
	}
	return records
}

func TestMissingClaudeUnsubmittedModelSelectionRequiresPriorStopAndLocalOnlySuffix(t *testing.T) {
	for _, mode := range []string{"confirmed", "ended", "later model request", "stale selection", "foreign directory", "unverified prefix", "pending tool", "changed proof"} {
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
				if err := writeJSON(path, value); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chtimes(filepath.Join(dir, "spec.json"), since, since); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(filepath.Join(priorDir, "spec.json"), priorStamp, priorStamp); err != nil {
				t.Fatal(err)
			}
			prompt := sessionPrompt(priorDir, previous)
			records := claudeFailureRecords(binding, prompt, "previous-prompt")[:2]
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
			writeReportRecords(t, transcript, records)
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
			if err := writeJSON(filepath.Join(priorDir, "result.json"), stopped); err != nil {
				t.Fatal(err)
			}
			localTime := now.Add(-5 * time.Second)
			if mode == "stale selection" {
				localTime = since.Add(-time.Millisecond)
			}
			local := claudeModelLocalSelection(binding, localTime.UTC().Format(time.RFC3339Nano))
			if mode == "foreign directory" {
				local[0]["cwd"] = t.TempDir()
			}
			records = append(records, map[string]any{"type": "file-history-snapshot"})
			records = append(records, local...)
			if mode == "later model request" {
				records = append(records, map[string]any{"type": "api-request"})
			}
			writeReportRecords(t, transcript, records)
			statePath, _ := s.lifecycleFile(binding)
			state := sessionLifecycle{
				Binding: binding, Workspace: receipt.Workspace, Executor: "claude", State: "submitting",
				LaunchKey: spec.Key, CompletedKey: previous.Key, TurnID: "previous-prompt", PromptHash: workspaceHash(prompt),
			}
			if mode == "ended" {
				state.State, state.UnknownReason = "unknown", "SESSION_INTERRUPTED"
			}
			if mode == "pending tool" {
				state.Tools = map[string]bool{"pending": true}
			}
			if err := writeJSON(statePath, state); err != nil {
				t.Fatal(err)
			}
			status, err := s.ReconcileSession(context.Background(), spec.Key)
			switch mode {
			case "confirmed", "ended", "changed proof":
			default:
				if err == nil || status.Result != nil {
					t.Fatalf("uncertain input was settled: %+v %v", status, err)
				}
				return
			}
			if err != nil || status.Result == nil || status.Result.ErrorCode != claudeUnsubmittedModelCode ||
				status.Result.ExecutionStarted == nil || *status.Result.ExecutionStarted || !*status.Result.InputStopped || !*status.Result.OutcomeKnown {
				t.Fatalf("local only input was not recovered: %+v %v", status, err)
			}
			state = sessionLifecycle{}
			if err := readJSON(statePath, &state); err != nil {
				t.Fatal(err)
			}
			next := Spec{Key: "same-provider", Executor: "claude", SessionID: binding.ID, Persistent: true,
				ResumeFrom: spec.Key, ResumeProvider: binding.ProviderID, Model: "free"}
			source := providerRecoverySource{Spec: spec, Receipt: receipt, Lifecycle: state}
			if mode == "changed proof" {
				records = append(records, map[string]any{"type": "api-request"})
				writeReportRecords(t, transcript, records)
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
