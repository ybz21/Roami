package agent

import (
	"slices"
	"testing"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
)

func TestAgentRuntimeDevelopmentChannel(t *testing.T) {
	for _, channel := range []string{"release", "development", "dev", "", "v1.2.3"} {
		for _, initialize := range []bool{true, false} {
			args := agentRuntimeArgs(agentruntime.Paths{}, initialize, channel)
			if slices.Contains(args, "--development-rsi") {
				t.Errorf("channel=%q initialize=%v: offline RSI flag must not be passed to live runtime", channel, initialize)
			}
		}
	}
}
