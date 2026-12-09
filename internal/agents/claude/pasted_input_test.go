package claude

import (
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudePastedInputPreservesExactHostPrompt(t *testing.T) {
	raw := "Owned task\nRead only the project files."
	expected := record.Hash(raw)
	wrapped := "\n\n<pasted_content id=\"84f2\">\n" + raw + "\n</pasted_content id=\"84f2\">\n"
	if ClaudeInputHash(raw, expected) != expected || ClaudeInputHash(wrapped, expected) != expected {
		t.Fatal("owned input lost its identity")
	}
	for _, input := range []string{"extra" + wrapped, wrapped + "extra", "\n\n<pasted_content id=\"other\">\n" + raw + "\n</pasted_content id=\"84f2\">\n", "\n\n<pasted_content id=\"84f2\">\n" + raw + "\nextra\n</pasted_content id=\"84f2\">\n"} {
		if ClaudeInputHash(input, expected) == expected {
			t.Fatal("changed input accepted")
		}
	}
}

func TestClaudePastedInputRetainsOneTransportConsumedFinalNewline(t *testing.T) {
	raw := "original complete task\n"
	wrapped := "\n\n<pasted_content id=\"transport\">\noriginal complete task\n</pasted_content id=\"transport\">\n"
	if ClaudeInputHash(wrapped, record.Hash(raw)) != record.Hash(raw) {
		t.Fatal("owned pasted newline was not recognized")
	}
	for _, changed := range []string{"original complete task", wrapped + "extra", "\n\n<pasted_content id=\"transport\">\noriginal complete task \n</pasted_content id=\"transport\">\n"} {
		if ClaudeInputHash(changed, record.Hash(raw)) == record.Hash(raw) {
			t.Fatal("input change accepted outside exact paste transport")
		}
	}
}
