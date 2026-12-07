package agentexecution

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/codex"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func (s Service) StoppedTranscriptTail(key string, status Status) (record.TranscriptTail, error) {
	b, r := status.Binding, status.Result
	if b == nil || r == nil || r.InputStopped == nil || !*r.InputStopped || r.OutcomeKnown == nil || !*r.OutcomeKnown ||
		b.ProviderHome == "" || b.ProviderHomeProof == "" || sessionDirectoryProof(b.ProviderHome) != b.ProviderHomeProof {
		return record.TranscriptTail{}, fmt.Errorf("ROLLOVER_STOP_UNCONFIRMED")
	}
	dir, err := s.directory(key)
	if err != nil {
		return record.TranscriptTail{}, err
	}
	var spec Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Key != key {
		return record.TranscriptTail{}, fmt.Errorf("ROLLOVER_STOP_UNCONFIRMED")
	}
	switch spec.Executor {
	case "claude":
		return claude.TranscriptTail(*b)
	case "codex":
		return codex.TranscriptTail(*b)
	default:
		return record.TranscriptTail{}, fmt.Errorf("ROLLOVER_TRANSCRIPT_UNAVAILABLE")
	}
}

func (s Service) CheckPreparedWorkspace(ctx context.Context, prepared PreparedSession) error {
	root, release, err := s.lockWorkspaceWriter(ctx, prepared.Workspace.Directory)
	if err != nil {
		return err
	}
	defer release()
	return s.workspaceWriterReady(root)
}
