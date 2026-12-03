package agentexecution

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestOriginalSessionClaimRetainsPreStartDiagnostics(t *testing.T) {
	for _, busy := range []bool{true, false} {
		name := "prior-unknown"
		if busy {
			name = "active-writer"
		}
		t.Run(name, func(t *testing.T) {
			s, binding := sessionFixture(t)
			seedSession(t, s, binding)
			lease, err := s.claimWorkspace(context.Background(), binding.Directory, "prior-writer")
			if err != nil {
				t.Fatal(err)
			}
			defer lease()
			prior, _ := s.directory("prior-writer")
			if err := os.MkdirAll(prior, 0700); err != nil {
				t.Fatal(err)
			}
			if err := journal.Write(filepath.Join(prior, "receipt.json"), Receipt{Session: "prior-session", State: "running"}); err != nil {
				t.Fatal(err)
			}
			if !busy {
				lease()
			}
			fence := filepath.Join(s.Runtime.DataDir, "agents", "workspace-leases", record.Hash(binding.Directory), "writer.json")
			before, err := os.ReadFile(fence)
			if err != nil {
				t.Fatal(err)
			}
			path, err := s.lifecycleFile(binding)
			if err != nil {
				t.Fatal(err)
			}
			lifecycle, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			spec := Spec{Key: "blocked-original", Executor: "codex", SessionID: binding.ID, Prompt: "Never submitted", TimeoutSeconds: 30}
			status, err := s.Launch(context.Background(), spec)
			if err != nil || status.Result == nil {
				t.Fatalf("missing refusal: %+v %v", status, err)
			}
			result := status.Result
			code, reason := "WORKSPACE_OUTCOME_UNKNOWN", "WORKSPACE_PRIOR_RESULT_MISSING"
			if busy {
				code, reason = "WORKSPACE_BUSY", "WORKSPACE_BUSY"
			}
			if result.ExecutionStarted == nil || *result.ExecutionStarted || result.ExitCodeSource != "not_started" || result.ErrorCode != code || result.Failure == nil || result.Failure.Phase != "workspace_claim" || result.Failure.ReasonCode != reason {
				t.Fatalf("missing diagnostics: %+v", result)
			}
			if !busy && (result.Failure.BlockingSessionID != "prior-session" || result.Failure.BlockingExecutionID != filepath.Base(prior)) {
				t.Fatalf("missing blocker: %+v", result.Failure)
			}
			if result.OutcomeKnown != nil || result.InputStopped != nil {
				t.Fatal("invented prior stop/effects")
			}
			after, _ := os.ReadFile(fence)
			current, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) || !bytes.Equal(lifecycle, current) {
				t.Fatal("prior writer/session changed")
			}
			if _, err := os.Stat(filepath.Join(s.Runtime.DataDir, "submits")); !os.IsNotExist(err) {
				t.Fatal("new prompt submitted")
			}
			again, err := s.Launch(context.Background(), spec)
			if err != nil || again.Result == nil || again.Result.ErrorCode != code {
				t.Fatalf("lost replay receipt: %+v %v", again, err)
			}
		})
	}
}

func TestPreparedSessionWaitsForConfirmedWorkspaceWriter(t *testing.T) {
	for _, prior := range []string{"running", "running-no-deadline", "lost-pane", "unknown-input", "deadline", "different-workspace"} {
		t.Run(prior, func(t *testing.T) {
			ctx := context.Background()
			s, writer := sessionFixture(t)
			target := writer
			target.Name, target.ID, target.TmuxID, target.Pane = "2026-1017-0900-0002", "2026-1017-0900-0002", "$2", "%4"
			root := s.Runtime.DataDir
			identity := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%d\t%s\n", target.Name, target.TmuxID, target.Created, target.Server, target.Pane, target.PID, target.Directory)
			if err := os.WriteFile(filepath.Join(root, "identity-target"), []byte(identity), 0600); err != nil {
				t.Fatal(err)
			}
			script := `#!/bin/sh
root=` + quote(root) + `
case "$1" in
 list-sessions)
   test -f "$root/writer-gone" || printf '$1\t1792200000\t2026-1017-0900-0001\twriter\n'
   printf '$2\t1792200000\t2026-1017-0900-0002\ttarget\n';;
 list-panes|display-message)
   case "$4" in
     '=2026-1017-0900-0002'|'%4') cat "$root/identity-target";;
     *) cat "$root/identity";;
   esac;;
 load-buffer) cat > "$root/prompt";;
 paste-buffer) printf '%s\n' "$*" >> "$root/submits";;
 send-keys|delete-buffer) exit 0;;
 *) exit 1;;
esac
`
			if err := os.WriteFile(s.Runtime.TmuxBin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			seedSession(t, s, writer)
			original, prompt := startSessionTask(t, s, writer, "prior-writer")

			target, err := s.paneBinding(target.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			_, scope, scoped, err := process.PaneSnapshot(target.PID)
			if err != nil {
				t.Fatal(err)
			}
			target.ProviderID, target.Scope = "target-thread", scope
			target.Processes = scoped
			origin := Spec{Key: "prepared-target", Persistent: true, Executor: "codex", Model: "free"}
			next := Spec{Key: "queued-target", Persistent: true, Executor: "codex", SessionID: target.ID, PreparedFrom: origin.Key, Prompt: "Submit once the writer stops"}
			originDir, _ := s.directory(origin.Key)
			if err = os.MkdirAll(originDir, 0700); err != nil {
				t.Fatal(err)
			}
			targetPath, _ := s.lifecycleFile(target)
			known := true
			for path, value := range map[string]any{
				targetPath:                               record.Lifecycle{Binding: target, Executor: origin.Executor, Model: origin.Model, State: "idle"},
				filepath.Join(originDir, "spec.json"):    origin,
				filepath.Join(originDir, "receipt.json"): Receipt{Session: target.ID, Binding: &target, Workspace: &Workspace{Directory: target.Directory}},
				filepath.Join(originDir, "result.json"):  Result{State: "succeeded", InputStopped: &known, OutcomeKnown: &known},
			} {
				if err := journal.Write(path, value); err != nil {
					t.Fatal(err)
				}
			}
			writerPath, _ := s.lifecycleFile(writer)
			writerDir, _ := s.directory(original.Key)
			switch prior {
			case "lost-pane":
				err = os.WriteFile(filepath.Join(root, "writer-gone"), nil, 0600)
			case "unknown-input":
				var state record.Lifecycle
				if err := journal.Read(writerPath, &state); err != nil {
					t.Fatal(err)
				}
				state.State = "unknown"
				err = journal.Write(writerPath, state)
			case "deadline", "different-workspace", "running-no-deadline":
				receiptPath := filepath.Join(writerDir, "receipt.json")
				var receipt Receipt
				if err := journal.Read(receiptPath, &receipt); err != nil {
					t.Fatal(err)
				}
				switch prior {
				case "deadline":
					receipt.DeadlineMS = 1
				case "running-no-deadline":
					receipt.DeadlineMS = 0
					next.PreparedFrom = ""
				case "different-workspace":
					receipt.Workspace.Directory = t.TempDir()
				}
				err = journal.Write(receiptPath, receipt)
			}
			if err != nil {
				t.Fatal(err)
			}
			status, err := s.Launch(ctx, next)
			submits := filepath.Join(root, "submits")
			log, readErr := os.ReadFile(submits)
			if readErr != nil || bytes.Count(log, []byte{'\n'}) != 1 {
				t.Fatalf("unexpected input during wait: %q %v", log, readErr)
			}
			if prior != "running" && prior != "running-no-deadline" {
				if err != nil || status.Result == nil || status.Result.ErrorCode != "WORKSPACE_OUTCOME_UNKNOWN" {
					t.Fatalf("unconfirmed writer must retain its fence: %+v %v", status, err)
				}
				return
			}
			if err == nil || err.Error() != "SESSION_WORKSPACE_OCCUPIED" {
				t.Fatalf("confirmed prior writer did not defer the new input: %+v %v", status, err)
			}
			status, err = s.Status(next.Key)
			if err != nil || status.State != "not_started" {
				t.Fatalf("waiting input was journaled: %+v %v", status, err)
			}
			if err = s.applySessionEvent("codex", writer, SessionEvent{Type: "agent-turn-complete", ThreadID: "provider-thread", NotificationTurn: "task-turn", Inputs: []string{prompt}, LastAssistant: "Writer stopped"}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				status, err = s.Launch(ctx, next)
				if err != nil || status.Binding == nil || status.Binding.ProviderID != target.ProviderID || status.Result != nil {
					t.Fatalf("same input did not reach the original target: %+v %v", status, err)
				}
			}
			log, err = os.ReadFile(submits)
			if err != nil || bytes.Count(log, []byte{'\n'}) != 2 || !bytes.Contains(log, []byte("-t %4")) {
				t.Fatalf("queued input was missed or duplicated: %q %v", log, err)
			}
		})
	}
}
