package swarm

import (
	"context"
	"fmt"
	"io"
	"os"
)

func recoverTeam(ctx context.Context, path string, w io.Writer, jsonOutput bool) error {
	if os.Getenv("ROAMI_AGENT_CALLER_ROLE") != "" || os.Getenv("ROAMI_AGENT_TURN_ID") != "" {
		return fmt.Errorf("SWARM_HOST_CREDENTIAL_REQUIRED")
	}
	raw, err := requestHumanWithTimeout(ctx, path+"/recovery/run", nil, 0)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(w, raw)
	}
	var receipt struct {
		Status string `json:"status"`
		Steps  []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
			Code   string `json:"code"`
		} `json:"steps"`
	}
	if err := responseData(raw, &receipt); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "团队恢复", receipt.Status); err != nil {
		return err
	}
	for _, step := range receipt.Steps {
		if _, err := fmt.Fprintln(w, step.Step, step.Status, step.Code); err != nil {
			return err
		}
	}
	return nil
}
