package agentstartup

import (
	"regexp"
	"strings"
)

var agyConfigWarning = regexp.MustCompile(`(?m)^(?:[we][0-9]{4}[^\n]*\] )?aicode request for fetch_config failed\b`)

type antigravityScreen struct {
	fetchFailed bool
}

func (s *antigravityScreen) classify(screen string) (failure Outcome, ready, authorizing bool) {
	lines := strings.Split(strings.ToLower(screen), "\n")
	for i, line := range lines {
		lines[i] = strings.Trim(line, " \t\r│┃")
	}
	visible := strings.Join(lines, "\n")
	s.fetchFailed = s.fetchFailed || agyConfigWarning.MatchString(visible)
	var dialog, banner, prompt bool
	for i, line := range lines {
		dialog = dialog || line == "press any key to go back" || line == "press any key to go back."
		ready = ready || strings.HasSuffix(line, "? for shortcuts") ||
			strings.HasPrefix(line, "? for shortcuts  ") ||
			strings.HasSuffix(line, "(shift+tab to cycle)")
		banner = banner || strings.Contains(line, "antigravity cli ")
		if line == ">" && i > 0 && i+1 < len(lines) {
			prompt = prompt || antigravityPromptRule(lines[i-1]) && antigravityPromptRule(lines[i+1])
		}
		authorizing = authorizing || strings.HasPrefix(line, "enter the authorization code:") ||
			strings.HasPrefix(line, "paste the authorization code below:") ||
			strings.HasPrefix(line, "paste the authorization code here and press enter:")
	}
	ready = ready || banner && prompt
	for i, line := range lines {
		switch {
		case dialog && (strings.HasPrefix(line, "got an error: token exchange failed") ||
			strings.HasPrefix(line, "got an error: oauth token exchange failed")):
			message := strings.Join(lines[i:], " ")
			if strings.Contains(message, "timeout") || strings.Contains(message, "timed out") ||
				strings.Contains(message, "deadline exceeded") || strings.Contains(message, "proxyconnect") ||
				strings.Contains(message, "network error") || strings.Contains(message, "dial tcp") {
				return OAuthNetwork, false, false
			}
			return OAuthFailed, false, false
		case strings.HasPrefix(line, "failed to construct executor:") ||
			strings.HasPrefix(line, "error: failed to construct executor:") ||
			(dialog && strings.HasPrefix(line, "got an error: failed to construct executor:")):
			if strings.Contains(strings.Join(lines[i:min(i+2, len(lines))], " "), "plan model not specified") {
				if ready && !dialog {
					continue
				}
				if s.fetchFailed {
					return ConfigFailed, false, false
				}
				return ModelMissing, false, false
			}
		case strings.HasPrefix(line, "error: failed to fetch config"),
			dialog && strings.HasPrefix(line, "got an error: failed to fetch config"):
			if !ready || dialog {
				return ConfigFailed, false, false
			}
		}
	}
	return Pending, ready && !authorizing, authorizing
}

func antigravityPromptRule(line string) bool {
	return len(line) >= 12 && strings.Trim(line, "─") == ""
}
