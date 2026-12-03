package structured

import (
	"github.com/ybz21/Roami/internal/agent/execution/antigravity"
	"github.com/ybz21/Roami/internal/agent/execution/opencode"
	"github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/pi"
)

func Supports(kind string) bool {
	return kind == "opencode" || kind == "pi" || kind == "antigravity"
}

func newOutput(kind, provider string) *output.Stream {
	switch kind {
	case "antigravity":
		return antigravity.NewStream(provider)
	case "opencode":
		return opencode.NewStream(provider)
	default:
		return pi.NewStream(provider)
	}
}
