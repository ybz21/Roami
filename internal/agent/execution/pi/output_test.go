package pi

import (
	"testing"
)

func TestPiNativeSystemMessagesAndRecoveredRetry(t *testing.T) {
	p := NewStream("p1")
	p.Write([]byte(`{"type":"session","id":"p1"}
{"type":"message_end","message":{"role":"system","content":"Native system context"}}
{"type":"message_end","message":{"role":"user","content":"Original prompt"}}
{"type":"message_end","message":{"role":"assistant","stopReason":"error","content":[]}}
{"type":"agent_start"}
{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"Recovered"}]}}
{"type":"agent_settled","aborted":false}
`))
	p.Finish()
	if p.Validate() != nil {
		t.Fatal(p.Validate())
	}
}
