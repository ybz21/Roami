package claude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func directClaudeCompletion(binding record.SessionBinding, state record.Lifecycle) (record.CompletionSource, bool) {
	if state.Executor != "claude" || state.Structured || state.InitialLaunch ||
		state.UnknownReason != "" || state.ProviderConflict != nil || state.EndedIdle ||
		state.LaunchKey != "" || state.CompletedKey != "" ||
		state.Binding.ProviderID == "" || state.ClaudeTranscriptModel() == "" ||
		binding.ResourceID() != state.Binding.ResourceID() || binding.PID != state.Binding.PID ||
		binding.Directory != state.Binding.Directory {
		return record.CompletionSource{}, false
	}
	// The direct input has no launch timestamp. Its exact hook prompt ID and hash select the root.
	result, digest, tools := claudeCompletedEvidenceForModel(state.Binding, state.TurnID, state.PromptHash, 1, state.ClaudeTranscriptModel())
	if result == nil || !process.Stopped(state.Binding) {
		return record.CompletionSource{}, false
	}
	for tool := range state.Tools {
		if tools[tool] == 0 {
			return record.CompletionSource{}, false
		}
	}
	return record.CompletionSource{ProviderID: state.Binding.ProviderID, TurnID: state.TurnID, TranscriptSHA256: digest, FinishedMS: result.FinishedMS}, true
}

func DirectClaudeCompletionPath(path, turn string) string {
	return filepath.Join(filepath.Dir(path), "message-completions", record.Hash(turn), "completion-source.json")
}

func ConfirmedDirectClaudeIdle(binding record.SessionBinding, state record.Lifecycle, path string) bool {
	if state.State != "idle" || len(state.Tools) != 0 || state.TurnID == "" {
		return false
	}
	var saved record.CompletionSource
	if journal.Read(DirectClaudeCompletionPath(path, state.TurnID), &saved) != nil {
		return false
	}
	actual, ok := directClaudeCompletion(binding, state)
	return ok && actual == saved
}

func ReconcileDirectClaudeCompletion(ctx context.Context, binding record.SessionBinding, state *record.Lifecycle, path string) (bool, error) {
	if state.State != "unknown" || len(state.Tools) == 0 {
		return false, nil
	}
	proof, ok := directClaudeCompletion(binding, *state)
	if !ok {
		return false, nil
	}
	checked, ok := directClaudeCompletion(binding, *state)
	if !ok || checked != proof {
		return false, fmt.Errorf("SESSION_COMPLETION_EVIDENCE_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	proofPath := DirectClaudeCompletionPath(path, state.TurnID)
	if err := os.MkdirAll(filepath.Dir(proofPath), 0700); err != nil {
		return false, err
	}
	var previous record.CompletionSource
	if err := journal.Read(proofPath, &previous); errors.Is(err, os.ErrNotExist) {
		if err = journal.Write(proofPath, proof); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	} else if previous != proof {
		return false, fmt.Errorf("SESSION_COMPLETION_EVIDENCE_CHANGED")
	}
	state.State, state.Tools, state.ClaudeStop = "idle", map[string]bool{}, nil
	state.UpdatedMS = time.Now().UnixMilli()
	return true, journal.Write(path, state)
}
