package agentexecution

import (
	"context"

	sessiondriver "github.com/ybz21/Roami/internal/session/driver"
)

type (
	NativeStopConfirmation = sessiondriver.NativeStopConfirmation
	NativeReconciliation   = sessiondriver.NativeReconciliation
)

// ReconcileNative delegates stop-evidence reconciliation to Layer 1's built-in API session driver.
func (s Service) ReconcileNative(ctx context.Context, key string, proof NativeStopConfirmation) (NativeReconciliation, error) {
	return s.apiDriver().Reconcile(ctx, key, proof)
}
