package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func wakeGoal(ctx context.Context, rt runtime.Runtime, path string, o commandOptions, w io.Writer, jsonOutput bool) error {
	if os.Getenv("ROAMI_AGENT_CALLER_ROLE") != "" || os.Getenv("ROAMI_AGENT_TURN_ID") != "" {
		return fmt.Errorf("EXTERNAL_TRIGGER_REQUIRED: scheduled wakeups reuse an existing user goal")
	}
	body := map[string]any{"dryRun": o.switches["dry-run"]}
	for flag, field := range map[string]string{"delegation": "delegationId", "key": "key"} {
		value, err := o.required(flag)
		if err != nil {
			return err
		}
		body[field] = value
	}
	if metadata := o.value("context"); metadata != "" {
		if len(metadata) > 4096 || !json.Valid([]byte(metadata)) {
			return fmt.Errorf("INVALID_SWARM_WAKE_CONTEXT")
		}
		body["context"] = json.RawMessage(metadata)
	}
	client, err := newRuntimeClient(rt)
	if err != nil {
		return err
	}
	defer client.close()
	raw, err := client.request(ctx, "POST", path+"/goal/wake", body)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(w, raw)
	}
	var result struct {
		State string `json:"state"`
		JobID string `json:"jobId"`
	}
	if err := responseData(raw, &result); err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, result.State, result.JobID)
	return err
}
