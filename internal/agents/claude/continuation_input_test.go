package claude

import (
	"testing"
)

func TestClaudeContinuationDoesNotMistakeDimSuggestionForDraft(t *testing.T) {
	const divider = "────────────────────────────────"
	const suggest = `"push it to main branch"`
	const dim = "\x1b[2m"
	const normal = "\x1b[22m"
	const mark = "❯ "

	cases := []struct {
		name string
		line string
		want bool
	}{
		{"empty", mark, true},
		{"provider suggestion", mark + dim + suggest + normal, true},
		{"vt styled dim suggestion with fg", "❯\u00a0\x1b[0;2;38;2;136;136;136m继续干活，别停\x1b[0m", true},
		{"vt styled dim suggestion", "❯\u00a0\x1b[0;2m继续干活，别停\x1b[0m", true},
		{"shorthand reset clears dim", "❯ \x1b[2;m继续干活\x1b[0m", false},
		{"truecolor non-dim text containing 2", "❯ \x1b[38;2;200;200;200m继续干活\x1b[0m", false},
		{"typed identical phrase", mark + suggest, false},
		{"typed prefix and suggested suffix", mark + "\"push it " + dim + `to main branch"` + normal, false},
		{"suggestion and editable suffix", mark + dim + suggest + normal + " now", false},
		{"only part of phrase dim", mark + dim + "\"push it " + normal + `to main branch"`, false},
		{"retry hint without refusal", mark + dim + claudePickerRetryHint + normal, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			screen := divider + "\n" + tc.line + "\n" + divider + "\n  bypass permissions on"
			if got := ClaudeContinuationInputReady(screen); got != tc.want {
				t.Fatalf("ready = %v, want %v", got, tc.want)
			}
		})
	}
	if ClaudeContinuationInputReady("dialog\n" + mark + dim + suggest + normal + "\nconfirm") {
		t.Fatal("suggestion outside a bordered composer admitted input")
	}
}

func TestClaudeLegacyUnstyledPromptReady(t *testing.T) {
	const divider = "────────────────────────────────"
	if !ClaudeLegacyUnstyledPromptReady(divider + "\n❯\u00a0继续干活，别停\n" + divider + "\n  ⏵⏵ auto mode on") {
		t.Fatal("expected bordered unstyled prompt to be ready for legacy detached host")
	}
	if ClaudeLegacyUnstyledPromptReady(divider + "\n❯ " + claudePickerRetryHint + "\n" + divider) {
		t.Fatal("retry hint should not be ready")
	}
	if ClaudeLegacyUnstyledPromptReady("modal dialog\n❯ continue\nconfirm") {
		t.Fatal("unbordered prompt should not be ready")
	}
}
