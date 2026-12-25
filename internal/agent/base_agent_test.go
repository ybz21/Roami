package agent

import (
	"context"
	"errors"
	"testing"
)

type minimalBaseAgent struct{ BaseAgent }

func TestBaseAgentSafeDefaults(t *testing.T) {
	a := minimalBaseAgent{
		BaseAgent: NewBase("minimal", "Minimal CLI", "minimal", Capabilities{
			Interactive: true,
			Transcript:  true,
			AllowImages: true,
		}),
	}
	if a.Kind() != "minimal" || a.DisplayName() != "Minimal CLI" || a.Bin() != "minimal" {
		t.Fatalf("unexpected identity: %+v", a)
	}
	if a.PinsConversationID() {
		t.Fatal("default PinsConversationID should be false")
	}
	if args := a.InteractiveArgs(StartOpts{ConvID: "c1"}); len(args) != 0 {
		t.Fatalf("default InteractiveArgs = %v, want empty", args)
	}
	if args := a.OneShotArgs(StartOpts{Model: "m1"}); len(args) != 0 {
		t.Fatalf("default OneShotArgs = %v, want empty", args)
	}
	if got := a.ResumeCommand("c1"); got != "" {
		t.Fatalf("default ResumeCommand = %q, want empty", got)
	}
	if got := a.DetectConversationID("/tmp"); got != "" {
		t.Fatalf("default DetectConversationID = %q, want empty", got)
	}
	if got := a.ConversationDir("c1"); got != "" {
		t.Fatalf("default ConversationDir = %q, want empty", got)
	}
	if envKey, dir := a.HomeProfile(); envKey != "" || dir != "" {
		t.Fatalf("default HomeProfile = (%q, %q), want empty", envKey, dir)
	}
	if _, err := a.ReadTranscript(context.Background(), TranscriptReq{Session: "s1"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("default ReadTranscript err = %v, want ErrUnsupported", err)
	}
	desc := Describe(a)
	if desc.DriverMode != DriverModeTerm || desc.Capabilities.DriverMode != DriverModeTerm {
		t.Fatalf("default driver mode not normalized: %+v", desc)
	}
	if !desc.Managed || !desc.Capabilities.Managed || !desc.Capabilities.Interactive || !desc.Capabilities.Transcript || !desc.Capabilities.AllowImages {
		t.Fatalf("unexpected descriptor capabilities: %+v", desc.Capabilities)
	}
}

func TestBuiltinAgentsExposeCapabilities(t *testing.T) {
	cases := map[string]struct {
		driverMode      string
		pinsConvID      bool
		transcript      bool
		models          bool
		reasoningEffort bool
		promptPanel     bool
		allowImages     bool
		canInstall      bool
	}{
		"claude":      {DriverModeTerm, true, true, true, false, true, true, true},
		"codex":       {DriverModeTerm, false, true, true, true, false, true, true},
		"antigravity": {DriverModeTerm, false, true, false, false, false, false, true},
		"opencode":    {DriverModeTerm, false, true, true, false, false, true, true},
		"pi":          {DriverModeTerm, true, true, true, false, false, true, true},
		"mcode":       {DriverModeTerm, false, true, true, false, false, true, true},
		"native":      {DriverModeAPI, false, true, true, false, false, true, false},
	}
	for kind, want := range cases {
		t.Run(kind, func(t *testing.T) {
			a := Get(kind)
			if a == nil {
				t.Fatalf("agent %q not registered", kind)
			}
			d := Describe(a)
			c := d.Capabilities
			if c.DriverMode != want.driverMode ||
				c.PinsConvID != want.pinsConvID ||
				c.Transcript != want.transcript ||
				c.Models != want.models ||
				c.ReasoningEffort != want.reasoningEffort ||
				c.PromptPanel != want.promptPanel ||
				c.AllowImages != want.allowImages ||
				c.CanInstall != want.canInstall ||
				!c.Interactive || !c.Managed {
				t.Fatalf("%s capabilities = %+v, want %+v", kind, c, want)
			}
		})
	}
}
