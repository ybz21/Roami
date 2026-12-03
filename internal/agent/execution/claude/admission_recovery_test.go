package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeRecoveryUsesBoundGatewayRefusalAndIdleCommandReceipts(t *testing.T) {
	for _, name := range []string{
		"exact", "exit", "unchanged model and exit", "saved same model and exit",
		"wrong receipt", "wrong finish", "wrong source digest", "wrong model", "partial exit",
		"foreign directory", "foreign provider", "new work", "no idle proof",
		"passive records without exit", "passive records without idle", "foreign passive record", "model without exit",
		"rejection cursor", "foreign rejection cursor", "later rejection cursor", "foreign cost directory",
		"long history with rejection cursor",
		"verified model change and exit", "unverified model change", "changed verified receipt", "foreign selection receipt",
	} {
		t.Run(name, func(t *testing.T) {
			binding, path, launch, prompt := fixture.ReportFixture(t)
			specPath := filepath.Join(launch, "spec.json")
			if err := os.WriteFile(specPath, []byte("{}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			since := time.Now().Add(-time.Minute)
			if err := os.Chtimes(specPath, since, since); err != nil {
				t.Fatal(err)
			}
			state := execrecord.Lifecycle{
				Binding: binding, EndedIdle: true, Model: "free", TurnID: "prompt", PromptHash: execrecord.Hash(prompt),
			}
			records := fixture.ClaudeFailureRecords(binding, prompt, state.TurnID)[:2]
			records[0]["uuid"], records[1]["parentUuid"] = "request", "request"
			rejectionID := "00000000-0000-4000-8000-000000000201"
			records[1]["uuid"] = rejectionID
			records[1]["apiErrorType"], records[1]["error"] = "api_error", "unknown"
			records[1]["message"].(map[string]any)["content"] = []any{map[string]any{
				"type": "text", "text": "API Error: 400 MODEL_HTTP_400",
			}}
			fixture.WriteReportRecords(t, path, records)
			longHistory := name == "long history with rejection cursor"
			if longHistory {
				prependClaudeHistory(t, path)
			}
			rejected, evidence, _ := claudeAdmissionRejectedEvidence(binding, state.TurnID, state.PromptHash, since.UnixMilli())
			if rejected == nil {
				t.Fatal("missing original gateway refusal")
			}
			result := *rejected
			result.StopEvidence = evidence
			commandID := 0
			command := func(name string) string {
				return fmt.Sprintf("<command-name>/%s</command-name>\n <command-message>%s</command-message>\n <command-args></command-args>", name, name)
			}
			local := func(name, output string) []map[string]any {
				commandID++
				caveatID := fmt.Sprintf("00000000-0000-4000-8000-%012d", 10*commandID)
				requestID := fmt.Sprintf("00000000-0000-4000-8000-%012d", 10*commandID+1)
				outputID := fmt.Sprintf("00000000-0000-4000-8000-%012d", 10*commandID+2)
				record := func(value, id, parent string, meta bool) map[string]any {
					return map[string]any{
						"type": "user", "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID,
						"cwd": binding.Directory, "promptId": name, "isMeta": meta,
						"message": map[string]string{"content": value},
					}
				}
				return []map[string]any{
					record(ClaudeLocalCommandCaveat, caveatID, "", true),
					record(command(name), requestID, caveatID, false),
					record(output, outputID, requestID, false),
				}
			}
			switch name {
			case "unchanged model and exit", "model without exit":
				first, second := "00000000-0000-4000-8000-000000000090", "00000000-0000-4000-8000-000000000091"
				records = append(records,
					map[string]any{"type": "system", "subtype": "local_command", "uuid": first, "sessionId": binding.ProviderID, "cwd": binding.Directory, "content": command("model")},
					map[string]any{"type": "system", "subtype": "local_command", "uuid": second, "parentUuid": first, "sessionId": binding.ProviderID, "cwd": binding.Directory, "content": "<local-command-stdout>Kept model as `free`</local-command-stdout>", "commandRun": map[string]string{"command": "model", "args": ""}},
				)
			case "saved same model and exit":
				records = append(records, local("model", "<local-command-stdout>Set model to `free` and saved as your default for new sessions\x1b[2m\x1b[22m\n\x1b[2m     ANTHROPIC_MODEL is set to \x1b[22m`existing-main`\x1b[2m — new sessions use that while it is set\x1b[22m</local-command-stdout>")...)
			case "wrong model":
				records = append(records, local("model", "<local-command-stdout>Set model to `different` and saved as your default for new sessions</local-command-stdout>")...)
			case "verified model change and exit", "unverified model change", "changed verified receipt", "foreign selection receipt":
				prefix, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				records = append(records, map[string]any{"type": "file-history-snapshot"})
				records = append(records, local("model", "<local-command-stdout>Set model to `Scoped Model` for this session only</local-command-stdout>")...)
				fixture.WriteReportRecords(t, path, records)
				updated, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				digest := sha256.Sum256(updated[len(prefix):])
				if name != "unverified model change" {
					state.SelectedModel = &execrecord.ClaudeModelSelection{SessionID: binding.ID, ProviderID: binding.ProviderID, Proof: execrecord.ClaudeModelProof{PromptID: "model", Digest: hex.EncodeToString(digest[:])}}
				}
				if name == "changed verified receipt" {
					records[len(records)-1]["message"] = map[string]string{"content": "<local-command-stdout>Set model to `Other` for this session only</local-command-stdout>"}
				}
				if name == "foreign selection receipt" {
					state.SelectedModel.SessionID = "another"
				}
			case "wrong receipt":
				result.ErrorCode = "MODEL_ROUTE_NO_AVAILABLE_MEMBER"
			case "wrong finish":
				result.FinishedMS++
			case "wrong source digest":
				result.StopEvidence = strings.Repeat("a", 64)
			}
			switch name {
			case "exact", "model without exit":
			case "rejection cursor", "foreign rejection cursor", "later rejection cursor", "foreign cost directory", "long history with rejection cursor":
				state.EndedIdle = false
				leaf, provider := rejectionID, binding.ProviderID
				if name == "foreign rejection cursor" {
					provider = "foreign"
				}
				if name == "later rejection cursor" {
					leaf = "00000000-0000-4000-8000-000000000202"
				}
				records = append(records, map[string]any{"type": "last-prompt", "leafUuid": leaf, "sessionId": provider},
					map[string]any{"type": "cost-state", "sessionId": provider})
				if name == "foreign cost directory" {
					records[len(records)-1]["cwd"] = t.TempDir()
				}
			case "passive records without exit", "passive records without idle", "foreign passive record":
				state.EndedIdle = name != "passive records without idle"
				records = append(records,
					map[string]any{"type": "cost-state"},
					map[string]any{"type": "last-prompt"},
					map[string]any{"type": "file-history-snapshot"},
				)
				if name == "foreign passive record" {
					records[len(records)-1]["sessionId"] = "other"
				}
			default:
				exit := "<local-command-stdout>Bye!</local-command-stdout>"
				if name == "saved same model and exit" {
					exit = "<local-command-stdout>Goodbye!</local-command-stdout>"
				}
				records = append(records, local("exit", exit)...)
			}
			switch name {
			case "partial exit":
				records = records[:len(records)-1]
			case "foreign directory":
				records[len(records)-1]["cwd"] = t.TempDir()
			case "foreign provider":
				records[len(records)-1]["sessionId"] = "other"
			case "new work":
				records = append(records, map[string]any{"type": "user", "message": map[string]string{"content": "start next task"}})
			case "no idle proof":
				state.EndedIdle = false
			}
			fixture.WriteReportRecords(t, path, records)
			if longHistory {
				prependClaudeHistory(t, path)
			}
			want := name == "exact" || name == "exit" || name == "unchanged model and exit" || name == "saved same model and exit" || name == "passive records without exit" || name == "verified model change and exit" || name == "rejection cursor" || longHistory
			if got := claudeAdmissionRecoveryProven(state, launch, result); got != want {
				t.Fatalf("recovery accepted=%v, expected=%v", got, want)
			}
		})
	}
}

func prependClaudeHistory(t *testing.T, path string) {
	t.Helper()
	suffix, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	history := `{"type":"api-request-blob","data":"` + strings.Repeat("x", 1<<20) + "\"}\n"
	for range 64 {
		if _, err := io.WriteString(file, history); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := file.Write(suffix); err != nil {
		t.Fatal(err)
	}
}
