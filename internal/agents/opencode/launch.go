package opencode

import (
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func Args(spec record.Spec, provider string) []string {
	args := []string{"run"}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if spec.Permission == "auto" || spec.Permission == "dangerously-skip-permissions" {
		args = append(args, "--auto")
	}
	args = append(args, "--standalone", "--format", "json")
	if provider != "" {
		args = append(args, "--session", provider)
	}
	return args
}
