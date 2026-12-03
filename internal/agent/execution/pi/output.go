package pi

import (
	"encoding/json"

	"github.com/ybz21/Roami/internal/agent/execution/output"
)

func NewStream(provider string) *output.Stream {
	tools := map[string]bool{}
	finalStop := false
	return output.NewStream(provider, func(p *output.Stream, line []byte) {
		var e output.NativeEvent
		if json.Unmarshal(line, &e) != nil {
			p.Invalid = true
			return
		}

		switch e.Type {
		case "session":
			p.Bind(e.ID)
		case "agent_start":
			p.Complete = false
		case "tool_execution_start":
			tools[e.ToolID] = true
			p.ActiveTools = true
			p.Complete = false
		case "tool_execution_end":
			delete(tools, e.ToolID)
			p.ActiveTools = len(tools) != 0
		case "message_end":
			if e.Message.Role != "assistant" {
				return
			}
			p.Failed = e.Message.StopReason == "error" || e.Message.StopReason == "aborted"
			finalStop = e.Message.StopReason == "stop"
			// The last assistant message, rather than deltas or intermediate tool commentary, is the handoff.
			p.Text.Reset()
			var content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(e.Message.Content, &content) != nil {
				p.Invalid = true
				return
			}
			for _, c := range content {
				if c.Type == "text" {
					p.Text.Write([]byte(c.Text + "\n"))
				}
			}
		case "agent_settled":
			p.Complete = e.Aborted != nil && !*e.Aborted && finalStop
			p.Failed = p.Failed || (e.Aborted != nil && *e.Aborted)
		}
	})
}
