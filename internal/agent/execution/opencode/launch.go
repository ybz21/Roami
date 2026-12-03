package opencode

import (
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func Args(spec record.Spec, provider string) []string {
	args := agent.Get("opencode").OneShotArgs(agent.StartOpts{Model: spec.Model, Permission: spec.Permission})
	args = append(args, "--standalone", "--format", "json")
	if provider != "" {
		args = append(args, "--session", provider)
	}
	return args
}
