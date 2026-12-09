// Package term implements the Layer 1 roami-term resident TUI session driver
// that connects Layer 1 session control to Layer 2 terminal sessions and
// Layer 3 CLI agent adapters (claude, codex, antigravity, pi, opencode, mcode).
package term

import (
	"context"

	agentexecution "github.com/ybz21/Roami/internal/agent/execution"
	"github.com/ybz21/Roami/internal/session/driver"
)

// Driver implements driver.SessionDriver over managed roami-term resident TUI panes.
type Driver struct {
	service agentexecution.Service
}

var _ driver.SessionDriver = (*Driver)(nil)

// New creates a terminal-backed session driver over service.
func New(service agentexecution.Service) *Driver {
	return &Driver{service: service}
}

// Service returns the underlying execution service owned by this driver.
func (d *Driver) Service() agentexecution.Service {
	return d.service
}

func (*Driver) Mode() driver.Mode { return driver.ModeTerm }

func (*Driver) Descriptor() driver.DriverDescriptor {
	return agentexecution.TermDriverDescriptor()
}

// Adapters returns the sorted CLI executor kinds registered on the resident TUI substrate.
func (*Driver) Adapters() []string {
	return agentexecution.ResidentTUIAdapterKinds()
}

func (*Driver) SupportsExecutor(kind string) bool {
	return agentexecution.SupportsResidentTUI(kind)
}

func (*Driver) Executors() []driver.ExecutorDescriptor {
	return agentexecution.TermExecutorDescriptors()
}

func (d *Driver) Launch(ctx context.Context, spec agentexecution.Spec) (agentexecution.Status, error) {
	return d.service.Launch(ctx, spec)
}

func (d *Driver) Status(key string) (agentexecution.Status, error) {
	return d.service.Status(key)
}

func (d *Driver) Cancel(key string) (agentexecution.Status, error) {
	return d.service.Cancel(key)
}

func (d *Driver) Close(ctx context.Context, key string) (agentexecution.Status, error) {
	return d.service.CloseSession(ctx, key)
}

func (d *Driver) Reconcile(ctx context.Context, key string) (agentexecution.Status, error) {
	return d.service.ReconcileSession(ctx, key)
}

func (d *Driver) ObserveRecovery(ctx context.Context, key string) (agentexecution.RecoveryObservation, error) {
	return d.service.ObserveRecovery(ctx, key)
}

func (d *Driver) SendMessage(spec agentexecution.MessageSpec) (agentexecution.MessageReceipt, error) {
	return d.service.SendMessage(spec)
}
