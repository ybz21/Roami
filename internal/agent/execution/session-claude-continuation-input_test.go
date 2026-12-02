package agentexecution

import "testing"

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
		{"typed identical phrase", mark + suggest, false},
		{"typed prefix and suggested suffix", mark + "\"push it " + dim + `to main branch"` + normal, false},
		{"suggestion and editable suffix", mark + dim + suggest + normal + " now", false},
		{"only part of phrase dim", mark + dim + "\"push it " + normal + `to main branch"`, false},
		{"retry hint without refusal", mark + dim + claudePickerRetryHint + normal, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			screen := divider + "\n" + tc.line + "\n" + divider + "\n  bypass permissions on"
			if got := claudeContinuationInputReady(screen); got != tc.want {
				t.Fatalf("ready = %v, want %v", got, tc.want)
			}
		})
	}
	if claudeContinuationInputReady("dialog\n" + mark + dim + suggest + normal + "\nconfirm") {
		t.Fatal("suggestion outside a bordered composer admitted input")
	}
}
