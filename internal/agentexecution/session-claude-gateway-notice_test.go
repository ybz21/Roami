package agentexecution

import (
	"strings"
	"testing"
)

func TestClaudeGatewayNoticeRequiresTheCurrentConfirmation(t *testing.T) {
	notice := `We're changing auto mode to no longer charge for classifier requests in Claude Code.

  However, this session isn't eligible because your requests go through localhost.

  Auto mode works for now, and its classifier requests are billed as before.
  To fix it and access the new version of auto mode, ask your gateway to implement:
  https://code.claude.com/docs/en/auto-mode-classifier-billing

  Enter to continue · Esc to cancel
  `
	for name, sample := range map[string]struct{ screen, want string }{
		"visible":        {notice, claudeGatewayCompatibilityWait},
		"wrapped":        {strings.Replace(notice, "requests are billed", "requests\n  are billed", 1), claudeGatewayCompatibilityWait},
		"dismissed":      {notice + "\nWhirring… (esc to interrupt)", ""},
		"other-dialog":   {"Allow Bash to run?\nEnter to continue · Esc to cancel\n", ""},
		"footer-missing": {strings.Replace(notice, "Enter to continue · Esc to cancel", "", 1), ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := claudeGatewayNotice(sample.screen); got != sample.want {
				t.Fatalf("notice %q, want %q", got, sample.want)
			}
		})
	}
}
