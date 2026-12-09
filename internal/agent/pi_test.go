package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPiConversationDirResolvesUniqueHeaderAndRejectsUnsafeIDs(t *testing.T) {
	piHome := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piHome)

	projectDir := filepath.Join(piHome, "sessions", "--tmp-proj--")
	if err := os.MkdirAll(projectDir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(dir, name, id, cwd string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": id, "cwd": cwd})
		if err := os.WriteFile(filepath.Join(dir, name), append(header, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}

	write(projectDir, "2026-12-09T10-00-00-000Z_pi-conv-1.jsonl", "pi-conv-1", "/tmp/proj")
	if got := ConversationDirFor("pi", "pi-conv-1"); got != "/tmp/proj" {
		t.Fatalf("ConversationDirFor(pi) = %q, want /tmp/proj", got)
	}

	// Ambiguous duplicate session ID fails closed.
	write(filepath.Join(piHome, "sessions", "--tmp-other--"), "2026-12-09T10-01-00-000Z_pi-conv-1.jsonl", "pi-conv-1", "/tmp/other")
	if got := ConversationDirFor("pi", "pi-conv-1"); got != "" {
		t.Fatalf("ambiguous ConversationDirFor(pi) = %q, want empty", got)
	}

	// Unsafe IDs fail closed.
	for _, unsafe := range []string{"", "../escape", "a/b", "a..b"} {
		if got := ConversationDirFor("pi", unsafe); got != "" {
			t.Fatalf("unsafe ConversationDirFor(pi, %q) = %q", unsafe, got)
		}
	}

	// Oversized first-line header (> 64 KiB) is rejected without unbounded allocation.
	oversizedID := "pi-oversized-1"
	huge := `{"type":"session","id":"` + oversizedID + `","cwd":"/tmp/proj","pad":"` + string(make([]byte, maxPiHeaderBytes+1024)) + "\"}\n"
	if err := os.WriteFile(filepath.Join(projectDir, "2026-12-09T10-02-00-000Z_"+oversizedID+".jsonl"), []byte(huge), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ConversationDirFor("pi", oversizedID); got != "" {
		t.Fatalf("oversized header ConversationDirFor(pi) = %q, want empty", got)
	}
}
