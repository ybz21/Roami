package swarm

import (
	"context"
	"time"
)

// LaunchRequest carries everything needed to boot a member session in the shared project directory.
type LaunchRequest struct {
	SwarmID       string
	SwarmName     string
	SwarmSlug     string
	ProjectID     string
	ProjectDir    string
	Member        Member
	Teammates     []string
	BootstrapText string
}

// RuntimeObservation reports lightweight live liveness without reading provider-private databases.
type RuntimeObservation struct {
	State          RuntimeState
	LastActivityAt time.Time
	ExitCode       *int
}

// GatewaySyncer prepares provider-local model gateway configuration before launch.
type GatewaySyncer interface {
	PrepareLaunch(ctx context.Context, executor, model string) error
}

// RuntimeDriver is the minimal 4-method abstraction between Swarm and underlying agent frameworks.
type RuntimeDriver interface {
	Launch(ctx context.Context, req LaunchRequest) (sessionID string, err error)
	SendText(ctx context.Context, sessionID, requestID, text string) error
	Observe(ctx context.Context, sessionID string) (RuntimeObservation, error)
	Stop(ctx context.Context, sessionID string) error
}
