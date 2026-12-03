package claude

import (
	"os"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeTaskNotificationRequiresBoundProviderProvenance(t *testing.T) {
	for _, mode := range []string{"valid", "earlier conversation", "wrong provider", "wrong turn", "new user", "copied notice", "queued user", "different notice", "wrong prompt hash", "wrong directory", "missing origin", "human origin", "scheduled trigger", "wrong producer", "unmanaged", "unknown lifecycle", "provider conflict", "sidechain", "malformed", "writable", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, _, prompt := fixture.ReportFixture(t)
			notice := "<task-notification><task-id>background</task-id><status>completed</status></task-notification>"
			state := execrecord.Lifecycle{Binding: binding, Executor: "claude", State: "busy", LaunchKey: "task", TurnID: "prompt", PromptHash: execrecord.Hash(prompt)}
			event := execrecord.SessionEvent{Hook: "UserPromptSubmit", ProviderID: binding.ProviderID, TurnID: "prompt", Prompt: notice}
			records := fixture.ReportRecords(binding, prompt)[:1]
			records = append(records, fixture.ClaudeNotificationRecord(binding, notice))
			attachment := records[1]["attachment"].(map[string]any)
			origin := attachment["origin"].(map[string]any)
			switch mode {
			case "earlier conversation":
				records = append([]map[string]any{{"type": "user", "sessionId": binding.ProviderID, "promptId": "previous", "message": map[string]any{"content": "Earlier question"}}}, records...)
			case "wrong provider":
				event.ProviderID = "foreign"
			case "wrong turn":
				event.TurnID = "new-prompt"
			case "new user", "copied notice":
				text := "A new user instruction"
				if mode == "copied notice" {
					text = notice
				}
				records = append(records, map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "new-prompt", "message": map[string]any{"content": text}})
			case "queued user":
				record := fixture.ClaudeNotificationRecord(binding, "A new user instruction")
				record["attachment"].(map[string]any)["origin"] = map[string]any{"kind": "human"}
				records = append(records, record)
			case "different notice":
				event.Prompt = "Another notice"
			case "wrong prompt hash":
				state.PromptHash = execrecord.Hash("different task")
			case "wrong directory":
				records[1]["cwd"] = t.TempDir()
			case "missing origin":
				delete(attachment, "origin")
			case "human origin":
				origin["kind"] = "human"
			case "scheduled trigger":
				origin["subkind"] = "scheduled-trigger"
			case "wrong producer":
				origin["producer"] = "external"
			case "unmanaged":
				state.LaunchKey = ""
			case "unknown lifecycle":
				state.State = "unknown"
			case "provider conflict":
				state.ProviderConflict = &execrecord.ProviderConflict{ProviderID: "foreign"}
			case "sidechain":
				records[1]["isSidechain"] = true
			}
			fixture.WriteReportRecords(t, path, records)
			switch mode {
			case "malformed":
				if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			case "writable":
				if err := os.Chmod(path, 0666); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Rename(path, path+".real"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path+".real", path); err != nil {
					t.Fatal(err)
				}
			}
			want := mode == "valid" || mode == "earlier conversation"
			if got := ClaudeTaskNotification(state, event); got != want {
				t.Fatalf("notification authenticated = %v, want %v", got, want)
			}
		})
	}
}
