package pi

import (
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func Args(spec record.Spec, provider string) []string {
	args := []string{"--print", "--mode", "json", "--session-id", provider}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	return append(args, "--", spec.Prompt)
}
