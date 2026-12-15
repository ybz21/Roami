package agentstartup

import (
	"strings"
	"testing"
)

const antigravityKickoffBox = "────────────\n│ > │\n────────────\n"

func TestAntigravityScreenRetainsScrolledBanner(t *testing.T) {
	t.Parallel()
	var screen antigravityScreen
	if failure, ready, interaction := screen.classify("Antigravity CLI 1.5.27\n"); failure != Pending || ready || interaction != Pending {
		t.Fatalf("banner alone: failure=%v ready=%v interaction=%v", failure, ready, interaction)
	}
	kickoff := strings.Repeat("Kickoff prompt line\n", 55) + antigravityKickoffBox
	for _, frame := range []string{
		kickoff + "esc to cancel   Gemini 3.1 Pro · low\n",
		kickoff,
	} {
		if failure, ready, interaction := screen.classify(frame); failure != Pending || !ready || interaction != Pending {
			t.Fatalf("scrolled banner: failure=%v ready=%v interaction=%v", failure, ready, interaction)
		}
	}
}

func TestAntigravityScreenStartupClassification(t *testing.T) {
	t.Parallel()
	running := antigravityKickoffBox + "esc to cancel   Gemini 3.1 Pro · low\n"
	for _, tc := range []struct {
		name        string
		frame       string
		failure     Outcome
		ready       bool
		interaction Outcome
	}{
		{name: "active turn", frame: running, ready: true},
		{name: "footer alone", frame: "esc to cancel\n"},
		{name: "trust", frame: running + "Do you trust the contents of this project?\n> Yes, I trust this folder\n", interaction: AwaitingTrust},
		{name: "authorization", frame: running + "Enter the authorization code:\n", interaction: Authorizing},
		{name: "OAuth dialog", frame: running + "Got an error: OAuth token exchange failed: invalid_grant\nPress any key to go back.\n", failure: OAuthFailed},
		{name: "OAuth network dialog", frame: running + "Got an error: token exchange failed: dial tcp: i/o timeout\nPress any key to go back.\n", failure: OAuthNetwork},
		{name: "missing plan model", frame: "failed to construct executor: plan model not specified\n", failure: ModelMissing},
		{name: "missing plan model dialog", frame: running + "Got an error: failed to construct executor:\nplan model not specified\nPress any key to go back.\n", failure: ModelMissing},
		{name: "recovered plan model warning", frame: running + "failed to construct executor: plan model not specified\n", ready: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var screen antigravityScreen
			failure, ready, interaction := screen.classify(tc.frame)
			if failure != tc.failure || ready != tc.ready || interaction != tc.interaction {
				t.Fatalf("got failure=%v ready=%v interaction=%v, want failure=%v ready=%v interaction=%v",
					failure, ready, interaction, tc.failure, tc.ready, tc.interaction)
			}
		})
	}
}
