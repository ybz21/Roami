package structured

import (
	"strings"
	"testing"
)

func TestStructuredCompletionRequiresNativeProof(t *testing.T) {
	cases := []struct {
		name, kind, stream string
		success            bool
	}{
		{"open final", "opencode", `{"type":"text","sessionID":"ses_1","part":{"text":"done"}}
{"type":"step_finish","sessionID":"ses_1","part":{"reason":"stop"}}`, true},
		{"open tools still running", "opencode", `{"type":"text","sessionID":"ses_1","part":{"text":"done"}}
{"type":"step_finish","sessionID":"ses_1","part":{"reason":"tool-calls"}}`, false},
		{"open error then stop", "opencode", `{"type":"error","sessionID":"ses_1"}
{"type":"text","sessionID":"ses_1","part":{"text":"done"}}
{"type":"step_finish","sessionID":"ses_1","part":{"reason":"stop"}}`, false},
		{"mixed session", "opencode", `{"type":"text","sessionID":"ses_2","part":{"text":"done"}}
{"type":"step_finish","sessionID":"ses_1","part":{"reason":"stop"}}`, false},
		{"screen claim", "opencode", "Completed successfully", false},
		{"pi settled", "pi", `{"type":"session","id":"p1"}
{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"done"}]}}
{"type":"agent_settled","aborted":false}`, true},
		{"pi agent end insufficient", "pi", `{"type":"session","id":"p1"}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}
{"type":"agent_end"}`, false},
		{"pi live tool", "pi", `{"type":"session","id":"p1"}
{"type":"tool_execution_start","toolCallId":"t1"}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}
{"type":"agent_settled","aborted":false}`, false},
		{"pi abort", "pi", `{"type":"session","id":"p1"}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}
{"type":"agent_settled","aborted":true}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := newOutput(c.kind, "")
			for _, b := range []byte(c.stream) {
				p.Write([]byte{b})
			}
			p.Finish()
			if (p.Validate() == nil) != c.success {
				t.Fatalf("unexpected validation: %v", p.Validate())
			}
		})
	}
}

func TestStructuredContinuationBindsProviderAndPreservesUnicode(t *testing.T) {
	p := newOutput("pi", "expected")
	p.Write([]byte("{\"type\":\"session\",\"id\":\"expected\"}\n{\"type\":\"message_end\",\"message\":{\"role\":\"assistant\",\"stopReason\":\"stop\",\"content\":[{\"type\":\"text\",\"text\":\"before\u2028after\"}]}}\n{\"type\":\"agent_settled\",\"aborted\":false}\n"))
	p.Finish()
	if p.Validate() != nil || !strings.Contains(p.Text.String(), "before\u2028after") {
		t.Fatal(p.Validate(), p.Text.String())
	}
	p.Write([]byte("{\"type\":\"session\",\"id\":\"other\"}\n"))
	if p.Validate() == nil {
		t.Fatal("accepted wrong native conversation")
	}
}
