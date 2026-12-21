package sessions

import (
	"context"

	"github.com/ybz21/Roami/internal/modelgateway"
)

func runPreLaunchGatewayInject(ctx context.Context, homeDir, dataDir, kind string) {
	modelgateway.TriggerPreLaunchInject(ctx, homeDir, dataDir, kind)
}
