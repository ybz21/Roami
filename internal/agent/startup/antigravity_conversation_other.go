//go:build !linux

package agentstartup

import (
	"context"
	"os"
)

type antigravityConversationLog struct{}

func openAntigravityConversationLog(context.Context, string, string, []string) *antigravityConversationLog {
	return nil
}
func (*antigravityConversationLog) args(args []string) []string { return args }
func (*antigravityConversationLog) monitor(int)                 {}
func (*antigravityConversationLog) close(bool)                  {}

func FindAntigravityConversation(string, int) (AntigravityConversation, bool) {
	return AntigravityConversation{}, false
}

func ResolveAntigravityConversation(string, int, AntigravityResolveOptions) (AntigravityConversation, bool) {
	return AntigravityConversation{}, false
}

func OpenAntigravityTranscript(AntigravityConversation) (*AntigravityTranscriptFile, error) {
	return nil, os.ErrNotExist
}

func OpenAntigravityTranscriptInProviderHome(string, string) (*AntigravityTranscriptFile, error) {
	return nil, os.ErrNotExist
}
