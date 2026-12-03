package agentexecution

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
)

// HoldNative prepares through Go and keeps the shared writer lease until explicit stop confirmation.
func (s Service) HoldNative(ctx context.Context, spec Spec, input *json.Decoder, output io.Writer) error {
	if spec.Executor != "native" || spec.SessionID != "" || !validExecutionTimeout(spec.TimeoutSeconds) || (spec.ProjectID == "" && !filepath.IsAbs(spec.Directory)) || (spec.ProjectID != "" && spec.Directory != "") || (spec.ProjectID == "" && (spec.WorkspaceID != "" || spec.Base != "" || spec.Remote != "")) || (spec.WorkspaceID != "" && (spec.Base != "" || spec.Remote != "")) {
		return fmt.Errorf("INVALID_NATIVE_WORKSPACE_SPEC")
	}
	dir, err := s.directory(spec.Key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	unlock, err := journal.Lock(filepath.Join(dir, "launch.lock"))
	if err != nil {
		return err
	}
	defer func() { unlock() }()
	if _, err = os.Stat(filepath.Join(dir, "spec.json")); !os.IsNotExist(err) {
		return fmt.Errorf("NATIVE_WORKSPACE_ALREADY_USED")
	}
	if err = journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		return err
	}
	deadline := executionDeadline(spec.TimeoutSeconds)
	ctx, cancel := process.Context(ctx, deadline)
	defer cancel()
	receipt := Receipt{State: "preparing", DeadlineMS: deadline}
	if err = s.writeExecutionReceipt(dir, receipt); err != nil {
		return err
	}
	workspace, err := s.prepareWorkspace(ctx, spec, filepath.Base(dir))
	if err != nil {
		_ = json.NewEncoder(output).Encode(map[string]string{"state": "failed", "errorCode": preparationCode(err)})
		return err
	}
	lease, err := s.claimWorkspace(ctx, workspace.Directory, spec.Key)
	if err != nil {
		result := workspaceClaimResult(err)
		if problem := journal.Write(filepath.Join(dir, "result.json"), result); problem != nil {
			return problem
		}
		if problem := json.NewEncoder(output).Encode(result); problem != nil {
			return problem
		}
		return err
	}
	defer lease()
	if err = os.WriteFile(filepath.Join(dir, "started"), nil, 0600); err != nil {
		return err
	}
	receipt.Workspace, receipt.State = &workspace, "native_running"
	if err = s.writeExecutionReceipt(dir, receipt); err != nil {
		return err
	}
	unlock()
	unlock = func() {}
	encoder := json.NewEncoder(output)
	if err = encoder.Encode(receipt); err != nil {
		return err
	}
	type confirmation struct {
		State   string `json:"state"`
		Stopped bool   `json:"stopped"`
	}
	type received struct {
		frame confirmation
		err   error
	}
	finished := make(chan received, 1)
	go func() { var frame confirmation; err := input.Decode(&frame); finished <- received{frame, err} }()
	select {
	case <-ctx.Done():
		return fmt.Errorf("NATIVE_WORKSPACE_OUTCOME_UNKNOWN")
	case value := <-finished:
		if value.err != nil || !value.frame.Stopped || (value.frame.State != "succeeded" && value.frame.State != "failed" && value.frame.State != "cancelled") {
			return fmt.Errorf("NATIVE_WORKSPACE_OUTCOME_UNKNOWN")
		}
		result := Result{State: value.frame.State, Summary: "NATIVE_TOOLS_STOPPED", FinishedMS: time.Now().UnixMilli()}
		if err = journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
			return err
		}
		return encoder.Encode(map[string]bool{"released": true})
	}
}
