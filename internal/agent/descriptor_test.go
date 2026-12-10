package agent

import "testing"

type deferredPromptHarness struct{ testHarness }

func (deferredPromptHarness) InitialPromptMode() string { return InitialPromptDeferred }
func (deferredPromptHarness) PromptFlag() string        { return "--prompt" }

func TestDescriptorInitialPromptMode(t *testing.T) {
	for kind, want := range map[string]string{
		"antigravity": InitialPromptFlag,
		"opencode":    InitialPromptFlag,
		"claude":      InitialPromptPositional,
		"codex":       InitialPromptPositional,
		"pi":          InitialPromptPositional,
		"mcode":       InitialPromptPositional,
	} {
		t.Run(kind, func(t *testing.T) {
			descriptor := Describe(Get(kind))
			if descriptor.InitialPromptMode != want {
				t.Fatalf("initial prompt mode = %q, want %q", descriptor.InitialPromptMode, want)
			}
		})
	}
	if got := Describe(deferredPromptHarness{}).InitialPromptMode; got != InitialPromptDeferred {
		t.Fatalf("explicit initial prompt mode = %q, want %q", got, InitialPromptDeferred)
	}
}
