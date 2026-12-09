package mcode

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestMCodeDraftProtectsRetainedPromptAndAttachments(t *testing.T) {
	home, workspace, _ := mcodeStore(t, "")
	hash := func(value string) string {
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:12])
	}
	path := filepath.Join(home, "v2", "mcode", "drafts", hash(workspace), hash(sampleSessionID)+".json")
	if got, err := HasDraft(home, workspace, sampleSessionID); err != nil || got {
		t.Fatalf("empty composer looks occupied: %t %v", got, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body           string
		draft, invalid bool
	}{
		{`{"schemaVersion":2,"editor":{"schemaVersion":1,"text":"failed prompt"}}`, true, false},
		{`{"schemaVersion":2,"editor":{"schemaVersion":1,"text":""},"attachments":[{}]}`, true, false},
		{`{"schemaVersion":2,"editor":{"schemaVersion":1,"text":""}}`, false, false},
		{`{"schemaVersion":2,"editor":{"schemaVersion":1}}`, false, true},
	} {
		if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := HasDraft(home, workspace, sampleSessionID); got != tc.draft || (err != nil) != tc.invalid {
			t.Fatalf("draft = %t, %v for %s", got, err, tc.body)
		}
	}
}
