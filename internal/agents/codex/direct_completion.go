package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// A direct message has no launch result; its original provider turn can still prove idle.
func (s Session) ReconcileDirectCompletion(binding record.SessionBinding, state *record.Lifecycle, path string) error {
	if state.Executor != "codex" || state.Structured || state.State != "busy" || state.LaunchKey != "" || state.InitialLaunch || state.UnknownReason != "" || len(state.Tools) != 0 || state.TurnID == "" || state.PromptHash == "" || state.Binding.ProviderID == "" || state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID || state.Binding.Directory != binding.Directory {
		return nil
	}
	result, evidence := codexCompletion(state.Binding, state.TurnID, state.PromptHash)
	if result == nil || result.State != "succeeded" || !process.Stopped(state.Binding) {
		return nil
	}
	proof := record.CompletionSource{ProviderID: state.Binding.ProviderID, TurnID: state.TurnID, TranscriptSHA256: evidence, FinishedMS: result.FinishedMS}
	directory := filepath.Join(filepath.Dir(path), "message-completions", record.Hash(state.TurnID))
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	proofPath := filepath.Join(directory, "completion-source.json")
	var prior record.CompletionSource
	if err := journal.Read(proofPath, &prior); errors.Is(err, os.ErrNotExist) {
		if err := journal.Write(proofPath, proof); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if prior != proof {
		return fmt.Errorf("SESSION_COMPLETION_EVIDENCE_CHANGED")
	}
	state.State, state.EndedIdle, state.UpdatedMS = "idle", false, time.Now().UnixMilli()
	return journal.Write(path, state)
}
