package mcode

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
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

func TestMCodeDraftRejectsChangesDuringRead(t *testing.T) {
	for _, change := range []string{"replacement", "same-size edit"} {
		t.Run(change, func(t *testing.T) {
			home, workspace, _ := mcodeStore(t, "")
			hash := func(value string) string {
				sum := sha256.Sum256([]byte(value))
				return hex.EncodeToString(sum[:12])
			}
			path := filepath.Join(home, "v2", "mcode", "drafts", hash(workspace), hash(sampleSessionID)+".json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			const empty = `{"schemaVersion":2,"editor":{"schemaVersion":1,"text":""},"attachments":[]}`
			const edited = `{"schemaVersion":2,"editor":{"schemaVersion":1,"text":"x"},"attachments":[]}`
			if err := os.WriteFile(path, []byte(empty+" "), 0600); err != nil {
				t.Fatal(err)
			}
			then := time.Unix(1000, 0)
			if err := os.Chtimes(path, then, then); err != nil {
				t.Fatal(err)
			}
			got, err := hasDraft(home, workspace, sampleSessionID, func(reader io.Reader) ([]byte, error) {
				raw, err := io.ReadAll(reader)
				if err != nil {
					t.Fatal(err)
				}
				if change == "replacement" {
					if err := os.Rename(path, path+".old"); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(path, []byte(edited), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, then, then); err != nil {
					t.Fatal(err)
				}
				return raw, nil
			})
			if err == nil || got {
				t.Fatalf("trusted stale draft observation: %t %v", got, err)
			}
			if got, err := HasDraft(home, workspace, sampleSessionID); err != nil || !got {
				t.Fatalf("user draft lost: %t %v", got, err)
			}
		})
	}
}
