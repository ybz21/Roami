package agentexecution

import (
	"context"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

type (
	Spec                     = record.Spec
	Receipt                  = record.Receipt
	Result                   = record.Result
	Status                   = record.Status
	Workspace                = record.Workspace
	WorkspaceClaimFailure    = record.WorkspaceClaimFailure
	SessionBinding           = record.SessionBinding
	SessionEvent             = record.SessionEvent
	ReportedProgress         = record.ReportedProgress
	ReportedToolError        = record.ReportedToolError
	NativeToolActivity       = record.NativeToolActivity
	NativeInteraction        = record.NativeInteraction
	ModelSelectionSpec       = record.ModelSelectionSpec
	ClaudeModelSelection     = record.ClaudeModelSelection
	ClaudeModelInputEvidence = claude.ClaudeModelInputEvidence
	ClaudeInputRead          = claude.ClaudeInputRead
	ClaudeInputImage         = claude.ClaudeInputImage
)

func (s Service) SelectClaudeModel(ctx context.Context, spec ModelSelectionSpec) (ClaudeModelSelection, error) {
	return s.claude().SelectClaudeModel(ctx, spec)
}

func (s Service) ObserveClaudeModel(ctx context.Context, spec ModelSelectionSpec) (ClaudeModelSelection, error) {
	return s.claude().ObserveClaudeModel(ctx, spec)
}

func (s Service) ClaudeCapabilityInput(key, capability, request string) (*ClaudeModelInputEvidence, error) {
	return s.claude().ClaudeCapabilityInput(key, capability, request)
}
