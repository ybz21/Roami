package sessionbackend

import (
	"strings"
	"time"
	"unicode/utf8"
)

// PasteSettleDelay chooses how long to let a terminal ingest a pasted payload before pressing Enter.
// Plain short shell commands stay fast, while bracketed/multi-line TUI pastes wait for React/Ink
// render and paste-burst debounce timers to finish so Enter is not swallowed.
func PasteSettleDelay(payload string, bracketedPaste bool) time.Duration {
	if payload == "" {
		return 0
	}
	lines := strings.Count(payload, "\n") + 1
	if !bracketedPaste && lines == 1 && len(payload) < 120 {
		return 15 * time.Millisecond
	}
	if lines >= 3 || len(payload) >= 200 {
		return 250 * time.Millisecond
	}
	return 150 * time.Millisecond
}

// SubmitDraftStillPending reports whether a TUI terminal screen still shows an unsubmitted draft
// after Enter was written. It returns false as soon as the screen or active prompt changes away
// from the pasted draft so follow-up Enters are never sent blindly into menus or permission prompts.
func SubmitDraftStillPending(screenBefore, screenAfter, payload string) bool {
	if strings.TrimSpace(payload) == "" {
		return false
	}
	beforeBottom := bottomNonEmptyLines(screenBefore, 16)
	afterBottom := bottomNonEmptyLines(screenAfter, 16)
	if len(afterBottom) == 0 {
		return false
	}
	if hasActiveBusyLineBelowPrompt(afterBottom) {
		return false
	}
	frags := payloadFragments(payload)
	afterPrompt := activePromptLines(afterBottom)
	beforePrompt := activePromptLines(beforeBottom)

	longDraftBanner := hasLongDraftBanner(afterBottom)
	promptHasDraft := len(afterPrompt) > 0 && (hasPastePlaceholder(afterPrompt) || containsAnyFragment(afterPrompt, frags))
	bottomHasDraft := longDraftBanner || promptHasDraft || hasPastePlaceholder(afterBottom) || containsAnyFragment(afterBottom, frags)
	if !bottomHasDraft {
		return false
	}

	// Case 1: Nothing changed in the visible tail at all after Enter.
	if equalStringSlices(beforeBottom, afterBottom) {
		return true
	}
	// Case 2: Output above the composer scrolled/updated, while the active prompt box itself
	// remained completely unchanged with the unsubmitted draft still inside it.
	if len(afterPrompt) > 0 && equalStringSlices(beforePrompt, afterPrompt) && (promptHasDraft || longDraftBanner) {
		return true
	}
	// Case 3: Explicit unsubmitted long-draft banner (e.g., mcode "Long draft · Enter send")
	// is still shown alongside an active prompt containing the paste placeholder.
	if longDraftBanner && promptHasDraft {
		return true
	}
	return false
}

// LegacySubmitDraftPending is the stricter post-hoc check used by the IPC client when talking
// to an older roami-term daemon that does not report SubmitVerified. Without a pre-Enter
// snapshot, it only triggers when explicit unsubmitted paste UI or a framed active input box
// holding our payload is still visibly present at the bottom of the screen.
func LegacySubmitDraftPending(screenAfter, payload string) bool {
	if strings.TrimSpace(payload) == "" {
		return false
	}
	afterBottom := bottomNonEmptyLines(screenAfter, 20)
	if len(afterBottom) == 0 || hasActiveBusyLineBelowPrompt(afterBottom) {
		return false
	}
	if hasLongDraftBanner(afterBottom) {
		return true
	}
	afterPrompt := activePromptLines(afterBottom)
	if len(afterPrompt) == 0 {
		return false
	}
	if hasPastePlaceholder(afterPrompt) {
		return true
	}
	// Require a bordered TUI composer frame around the prompt when matching plain text
	// so a submitted transcript turn like "> hello" is not mistaken for an unsubmitted draft.
	if hasComposerBorder(afterBottom) && containsAnyFragment(afterPrompt, payloadFragments(payload)) {
		return true
	}
	return false
}

func bottomNonEmptyLines(text string, limit int) []string {
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lines = append(lines, trimmed)
	}
	if limit > 0 && len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

func isHorizontalRule(line string) bool {
	if line == "" {
		return false
	}
	count := 0
	for _, r := range line {
		switch r {
		case '─', '━', '═', '-', '_', '⎯', '―', '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘', '│', '┃', ' ':
			count++
		default:
			return false
		}
	}
	return count >= 6
}

func hasComposerBorder(lines []string) bool {
	for _, line := range lines {
		if isHorizontalRule(line) {
			return true
		}
	}
	return false
}

func isPromptLine(line string) bool {
	trimmed := strings.TrimLeft(line, "│┃ ")
	for _, prefix := range []string{">", "❯", "›", "»"} {
		if strings.HasPrefix(trimmed, prefix) {
			rest := strings.TrimPrefix(trimmed, prefix)
			if rest == "" || strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\t") || strings.HasPrefix(rest, "[") {
				return true
			}
		}
	}
	return false
}

func activePromptLines(lines []string) []string {
	lastIdx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if isPromptLine(lines[i]) {
			lastIdx = i
			break
		}
	}
	if lastIdx < 0 {
		return nil
	}
	out := make([]string, 0, len(lines)-lastIdx)
	for i := lastIdx; i < len(lines); i++ {
		if isHorizontalRule(lines[i]) {
			continue
		}
		out = append(out, lines[i])
	}
	return out
}

func hasPastePlaceholder(lines []string) bool {
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "[paste #") || strings.Contains(lower, "[pasted text #") {
			return true
		}
	}
	return false
}

func hasLongDraftBanner(lines []string) bool {
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "long draft") && strings.Contains(lower, "enter send") {
			return true
		}
		if strings.Contains(lower, "ctrl+g") && strings.Contains(lower, "enter send") {
			return true
		}
	}
	return false
}

func hasActiveBusyLineBelowPrompt(lines []string) bool {
	lastPrompt := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if isPromptLine(lines[i]) {
			lastPrompt = i
			break
		}
	}
	start := lastPrompt + 1
	if start < 0 {
		start = 0
	}
	for i := start; i < len(lines); i++ {
		lower := strings.ToLower(lines[i])
		if strings.Contains(lower, "esc to interrupt") || strings.Contains(lower, "thinking") || strings.Contains(lower, "working") {
			return true
		}
	}
	return false
}

func payloadFragments(payload string) []string {
	raw := strings.Split(strings.ReplaceAll(payload, "\r\n", "\n"), "\n")
	nonEmpty := make([]string, 0, len(raw))
	for _, line := range raw {
		t := strings.TrimSpace(line)
		if t != "" {
			nonEmpty = append(nonEmpty, t)
		}
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	candidates := []string{nonEmpty[0]}
	if len(nonEmpty) > 1 {
		candidates = append(candidates, nonEmpty[len(nonEmpty)-1])
	}
	var frags []string
	for _, c := range candidates {
		c = truncateRunes(c, 36)
		if utf8.RuneCountInString(c) >= 4 || (len(nonEmpty) == 1 && utf8.RuneCountInString(c) >= 2) {
			frags = append(frags, c)
		}
	}
	return frags
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	i := 0
	for idx := range s {
		if i == max {
			return s[:idx]
		}
		i++
	}
	return s
}

func containsAnyFragment(lines, frags []string) bool {
	if len(frags) == 0 {
		return false
	}
	joined := strings.Join(lines, "\n")
	for _, frag := range frags {
		if strings.Contains(joined, frag) {
			return true
		}
	}
	return false
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
