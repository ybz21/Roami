package agentexecution

import (
	"context"
	"encoding/json"
	"io"

	sessiondriver "github.com/ybz21/Roami/internal/session/driver"
	apidriver "github.com/ybz21/Roami/internal/session/driver/api"
)

// NativeWorkspacePort exposes the host workspace preparation, leasing, and
// receipt-lock adapter injected into Layer 1's built-in API session driver.
func (s Service) NativeWorkspacePort() apidriver.WorkspacePort {
	return nativeWorkspacePort{s}
}

func (s Service) apiDriver() *apidriver.Driver {
	return apidriver.New(apidriver.Options{
		HomeDir:   s.Runtime.HomeDir,
		DataDir:   s.Runtime.DataDir,
		Workspace: s.NativeWorkspacePort(),
	})
}

type nativeWorkspacePort struct{ Service }

func (p nativeWorkspacePort) PrepareWorkspace(ctx context.Context, spec sessiondriver.NativeHoldSpec, launchHash string) (apidriver.Workspace, error) {
	ws, err := p.prepareWorkspace(ctx, specFromNativeHold(spec), launchHash)
	if err != nil {
		return apidriver.Workspace{}, err
	}
	return apidriver.Workspace{
		ID:        ws.ID,
		ProjectID: ws.ProjectID,
		Directory: ws.Directory,
		Branch:    ws.Branch,
		Base:      ws.Base,
		StartOID:  ws.StartOID,
	}, nil
}

func (nativeWorkspacePort) PreparationCode(err error) string {
	return preparationCode(err)
}

func (p nativeWorkspacePort) ClaimWorkspace(ctx context.Context, directory, launchKey string) (func(), error) {
	return p.claimWorkspace(ctx, directory, launchKey)
}

func (nativeWorkspacePort) WorkspaceClaimResult(err error) any {
	return workspaceClaimResult(err)
}

func (p nativeWorkspacePort) LockWorkspaceWriter(ctx context.Context, directory string) (string, func(), error) {
	return p.lockWorkspaceWriter(ctx, directory)
}

func (p nativeWorkspacePort) WriteReceipt(dir string, receipt any) error {
	return p.writeExecutionReceipt(dir, receipt)
}

// ToNativeHoldSpec converts an execution Spec into the Layer 1 API driver hold spec.
func ToNativeHoldSpec(spec Spec) sessiondriver.NativeHoldSpec {
	return sessiondriver.NativeHoldSpec{
		Persistent:          spec.Persistent,
		Key:                 spec.Key,
		Executor:            spec.Executor,
		Directory:           spec.Directory,
		ProjectID:           spec.ProjectID,
		WorkspaceID:         spec.WorkspaceID,
		SessionID:           spec.SessionID,
		PreparedFrom:        spec.PreparedFrom,
		ResumeFrom:          spec.ResumeFrom,
		RestoreBinding:      spec.RestoreBinding,
		ResumeProvider:      spec.ResumeProvider,
		Base:                spec.Base,
		Remote:              spec.Remote,
		Prompt:              spec.Prompt,
		PromptFormat:        spec.PromptFormat,
		ShortExecutionLabel: spec.ShortExecutionLabel,
		Title:               spec.Title,
		Model:               spec.Model,
		ClassifierModel:     spec.ClassifierModel,
		AllowMetered:        spec.AllowMetered,
		Permission:          spec.Permission,
		TimeoutSeconds:      spec.TimeoutSeconds,
	}
}

func specFromNativeHold(spec sessiondriver.NativeHoldSpec) Spec {
	return Spec{
		Persistent:          spec.Persistent,
		Key:                 spec.Key,
		Executor:            spec.Executor,
		Directory:           spec.Directory,
		ProjectID:           spec.ProjectID,
		WorkspaceID:         spec.WorkspaceID,
		SessionID:           spec.SessionID,
		PreparedFrom:        spec.PreparedFrom,
		ResumeFrom:          spec.ResumeFrom,
		RestoreBinding:      spec.RestoreBinding,
		ResumeProvider:      spec.ResumeProvider,
		Base:                spec.Base,
		Remote:              spec.Remote,
		Prompt:              spec.Prompt,
		PromptFormat:        spec.PromptFormat,
		ShortExecutionLabel: spec.ShortExecutionLabel,
		Title:               spec.Title,
		Model:               spec.Model,
		ClassifierModel:     spec.ClassifierModel,
		AllowMetered:        spec.AllowMetered,
		Permission:          spec.Permission,
		TimeoutSeconds:      spec.TimeoutSeconds,
	}
}

// HoldNative prepares through Go and keeps the shared writer lease until explicit stop confirmation.
func (s Service) HoldNative(ctx context.Context, spec Spec, input *json.Decoder, output io.Writer) error {
	return s.apiDriver().Hold(ctx, ToNativeHoldSpec(spec), input, output)
}
