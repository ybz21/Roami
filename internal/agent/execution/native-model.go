package agentexecution

import "context"

func (s Service) nativeModelID(ctx context.Context, kind, model string) string {
	if model == "" {
		return model
	}
	adapter, ok := residentTUIAdapter(kind)
	if !ok {
		return model
	}
	if controllable, ok := adapter.(ModelControllableAdapter); ok {
		return controllable.NativeModelID(ctx, s, model)
	}
	return model
}
