package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestCodexCompletionRequiresBoundCompleteTranscript(t *testing.T) {
	for _, mode := range []string{"valid", "valid-group-write", "wrong-provider", "wrong-directory", "wrong-turn", "wrong-root", "wrong-prompt", "unfinished-call", "extra-input", "new-turn", "wrong-summary", "missing-summary", "unknown-call", "duplicate-call", "ambiguous-file", "symlink", "writable", "partial", "later-record", "aborted", "commentary"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("CODEX_HOME", root)
			binding := execrecord.SessionBinding{ProviderID: fixture.CompletionThread, Directory: t.TempDir()}
			records := fixture.CompletionRecords(binding, "turn-1", "task prompt")
			payload := func(i int) map[string]any { return records[i]["payload"].(map[string]any) }
			switch mode {
			case "wrong-provider":
				payload(0)["id"] = "other-thread"
			case "wrong-directory":
				payload(0)["cwd"] = t.TempDir()
			case "wrong-turn":
				payload(6)["turn_id"] = "other-turn"
			case "wrong-root":
				payload(6)["root_turn_id"] = "other-turn"
			case "wrong-prompt":
				records[2]["payload"].(map[string]any)["content"] = []any{map[string]any{"type": "input_text", "text": "other input"}}
			case "unfinished-call":
				records = append(records[:4], records[5:]...)
			case "extra-input":
				records = append(records[:5], append([]map[string]any{records[2]}, records[5:]...)...)
			case "new-turn":
				records = append(records, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started", "turn_id": "new-turn"}})
			case "aborted":
				records = append(records[:6], append([]map[string]any{{"type": "event_msg", "payload": map[string]any{"type": "turn_aborted"}}}, records[6:]...)...)
			case "commentary":
				payload(5)["phase"] = "commentary"
			case "wrong-summary":
				payload(6)["last_agent_message"] = "Unverified claim"
			case "missing-summary":
				payload(6)["last_agent_message"] = ""
			case "unknown-call":
				payload(3)["type"] = "unknown_call"
			case "duplicate-call":
				records = append(records[:4], append([]map[string]any{records[3]}, records[4:]...)...)
			case "later-record":
				records = append(records, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "token_count"}})
			}
			path := fixture.SaveCompletionRecords(t, root, records)
			switch mode {
			case "ambiguous-file":
				raw, _ := os.ReadFile(path)
				other := strings.Replace(path, "/26/", "/25/", 1)
				if err := os.MkdirAll(filepath.Dir(other), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(other, raw, 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				other := path + ".original"
				if err := os.Rename(path, other); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, path); err != nil {
					t.Fatal(err)
				}
			case "valid-group-write":
				if err := os.Chmod(path, 0664); err != nil {
					t.Fatal(err)
				}
			case "writable":
				if err := os.Chmod(path, 0666); err != nil {
					t.Fatal(err)
				}
			case "partial":
				file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = file.WriteString("{\"type\":")
				_ = file.Close()
			}
			result, hash := codexCompletion(binding, "turn-1", execrecord.Hash("task prompt"))
			if mode == "valid" || mode == "valid-group-write" {
				if result == nil || result.Summary != "Verified result" || result.FinishedMS != 1793013335727 || len(hash) != 64 {
					t.Fatalf("result=%+v hash=%q", result, hash)
				}
			} else if result != nil {
				t.Fatalf("unsafe %s completion: %+v", mode, result)
			}
		})
	}
}

func TestCodexCompletionIgnoresEarlierCompletedTurns(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	binding := execrecord.SessionBinding{ProviderID: fixture.CompletionThread, Directory: t.TempDir()}
	records := append(fixture.CompletionRecords(binding, "old-turn", "old input"), fixture.CompletionRecords(binding, "current-turn", "current input")...)
	fixture.SaveCompletionRecords(t, root, records)
	result, _ := codexCompletion(binding, "current-turn", execrecord.Hash("current input"))
	if result == nil {
		t.Fatal("earlier turn prevented current completion")
	}
}

func TestCodexCompletionLongLivedTranscript(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	binding := execrecord.SessionBinding{ProviderID: fixture.CompletionThread, Directory: t.TempDir()}
	records := fixture.CompletionRecords(binding, "turn-1", "task prompt")
	path := fixture.SaveCompletionRecords(t, root, records[:1])
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	// Historical token records grow persistent sessions without changing the bound turn.
	padding := []byte(`{"type":"event_msg","payload":{"type":"token_count","padding":"` + strings.Repeat("x", 64<<10) + `"}}` + "\n")
	for i := 0; i < 1025; i++ {
		if _, err := file.Write(padding); err != nil {
			t.Fatal(err)
		}
	}
	for _, record := range records[1:] {
		body, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(append(body, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	result, proof := codexCompletion(binding, "turn-1", execrecord.Hash("task prompt"))
	if result == nil || result.State != "succeeded" || result.Summary != "Verified result" || len(proof) != 64 {
		t.Fatalf("long-lived terminal transcript not reconciled: result=%+v proof=%q", result, proof)
	}
	if err := os.Truncate(path, maxCodexTranscriptBytes+1); err != nil {
		t.Fatal(err)
	}
	if result, proof := codexCompletion(binding, "turn-1", execrecord.Hash("task prompt")); result != nil || proof != "" {
		t.Fatal("oversized transcript was accepted")
	}
}
