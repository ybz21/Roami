package agentexecution

import (
	"context"

	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
)

func (s Service) nativeModelID(ctx context.Context, kind, model string) string {
	if kind != "claude" || model == "" {
		return model
	}
	view, err := agentproviders.NewStore(s.Runtime.DataDir).View(ctx, kind)
	if err != nil {
		return model
	}
	return agentproviders.NativeModelID(kind, model, view)
}
