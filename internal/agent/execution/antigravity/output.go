package antigravity

import (
	"encoding/json"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/output"
)

func NewStream(provider string) *output.Stream {
	initialized := false
	return output.NewStream(provider, func(p *output.Stream, line []byte) {
		var e struct {
			Event          string `json:"event"`
			ConversationID string `json:"conversation_id"`
			StepUpdate     struct {
				ConversationID string `json:"conversation_id"`
			} `json:"step_update"`
			Result struct {
				ConversationID string `json:"conversation_id"`
				Status         string `json:"status"`
				Response       string `json:"response"`
				FinishedReason string `json:"finished_reason"`
			} `json:"result"`
		}
		if p.Complete || p.Failed || json.Unmarshal(line, &e) != nil {
			p.Invalid = true
			return
		}
		if !initialized {
			if e.Event != "init" || !agent.ValidAntigravityConversationID(e.ConversationID) {
				p.Invalid = true
				return
			}
			p.Bind(e.ConversationID)
			initialized = true
			return
		}
		switch e.Event {
		case "step_update":
			p.Bind(e.StepUpdate.ConversationID)
		case "result":
			p.Bind(e.Result.ConversationID)
			p.Failed = e.Result.Status != "SUCCESS" || e.Result.FinishedReason != ""
			p.Complete = !p.Failed
			if p.Complete {
				p.Text.Write([]byte(e.Result.Response))
			}
		default:
			p.Invalid = true
		}
	})
}
