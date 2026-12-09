package opencode

import (
	"encoding/json"

	"github.com/ybz21/Roami/internal/agent/execution/output"
)

func NewStream(provider string) *output.Stream {
	return output.NewStream(provider, consume)
}

func consume(p *output.Stream, line []byte) {
	var e output.NativeEvent
	if json.Unmarshal(line, &e) != nil {
		p.Invalid = true
		return
	}
	p.Bind(e.SessionID)
	switch e.Type {
	case "text":
		p.Text.Write([]byte(e.Part.Text + "\n"))
	case "step_start", "tool_use":
		p.Complete = false
	case "step_finish":
		p.Complete = e.Part.Reason == "stop" || e.Part.Reason == "end_turn"
	case "error":
		p.Failed = true
		p.Complete = false
	}
}
