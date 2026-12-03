package agentexecution

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/structured"
)

func (s Service) runStructuredOnce(ctx context.Context, dir string, spec Spec, stdout, stderr io.Writer) error {
	var receipt Receipt
	if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
		return err
	}
	if receipt.Workspace == nil {
		receipt.Workspace = &Workspace{Directory: spec.Directory}
	}
	lease, err := s.claimWorkspace(ctx, receipt.Workspace.Directory, spec.Key)
	if err != nil {
		return s.failWorkspaceClaim(dir, err)
	}
	defer lease()
	result, _ := structured.Run(ctx, dir, spec, receipt, "", stdout, stderr)
	return journal.Write(filepath.Join(dir, "result.json"), result)
}

func markStructuredStarted(dir string) error {
	f, err := os.OpenFile(filepath.Join(dir, "started"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("EXECUTION_ALREADY_STARTED: %w", err)
	}
	defer f.Close()
	return f.Sync()
}
