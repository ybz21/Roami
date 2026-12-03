package codex

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestCodexUntrackedStopRequiresCurrentAuthenticatedTerminalHistory(t *testing.T) {
	for _, mode := range []string{"valid", "compacted", "later-turn", "wrong-prompt", "old-start", "wrong-provider", "wrong-directory", "wrong-root", "open-call", "later-record", "duplicate-assignment", "partial", "sidechain", "later-unterminated", "symlink", "writable", "ambiguous"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("CODEX_HOME", root)
			binding := record.SessionBinding{ProviderID: fixture.CompletionThread, Directory: t.TempDir()}
			records := fixture.CompletionRecords(binding, "new-turn", "current assignment")
			since, _ := time.Parse(time.RFC3339Nano, "2026-10-26T11:15:35Z")
			payload := func(i int) map[string]any { return records[i]["payload"].(map[string]any) }
			switch mode {
			case "compacted":
				records = append(records[:2], append([]map[string]any{{"type": "compacted", "payload": map[string]any{"message": "compressed previous history"}}}, records[2:]...)...)
			case "later-turn", "later-unterminated":
				more := fixture.CompletionRecords(binding, "followup-turn", "manual followup")[1:]
				if mode == "later-unterminated" {
					more = more[:2]
				}
				records = append(records, more...)
			case "wrong-prompt":
				payload(2)["content"] = []any{map[string]any{"type": "input_text", "text": "other assignment"}}
			case "old-start":
				since = since.Add(time.Second)
			case "wrong-provider":
				payload(0)["id"] = "foreign"
			case "wrong-directory":
				payload(0)["cwd"] = t.TempDir()
			case "wrong-root":
				payload(6)["root_turn_id"] = "foreign"
			case "open-call":
				records = append(records[:4], records[5:]...)
			case "later-record":
				records = append(records, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "token_count"}})
			case "duplicate-assignment":
				records = append(records[:3], append([]map[string]any{records[2]}, records[3:]...)...)
			case "partial":
				records = records[:len(records)-1]
			case "sidechain":
				payload(1)["root_turn_id"] = "other-root"
			}
			file := fixture.SaveCompletionRecords(t, root, records)
			switch mode {
			case "symlink":
				raw, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(t.TempDir(), "transcript")
				if err := os.WriteFile(target, raw, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, file); err != nil {
					t.Fatal(err)
				}
			case "writable":
				if err := os.Chmod(file, 0666); err != nil {
					t.Fatal(err)
				}
			case "ambiguous":
				raw, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				other := filepath.Join(root, "sessions", "2026", "10", "25", filepath.Base(file))
				if err := os.MkdirAll(filepath.Dir(other), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(other, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			result, proof, _ := codexUntrackedStop(binding, record.Hash("current assignment"), since.UnixMilli())
			valid := mode == "valid" || mode == "compacted" || mode == "later-turn"
			if valid {
				if result == nil || result.State != "failed" || result.Summary != "SESSION_SCOPE_CHANGED_STOPPED" || len(proof) != 64 {
					t.Fatalf("missing stop: %+v %s", result, proof)
				}
			} else if result != nil {
				t.Fatalf("unproven stop: %+v", result)
			}
		})
	}
}
