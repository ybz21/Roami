package swarm

import (
	"fmt"
	"os"

	"github.com/ybz21/Roami/internal/cli/instance"
	runtime "github.com/ybz21/Roami/internal/runtime"
)

func RunCLI(args []string) int {
	if HelpRequested(args) {
		if err := Run(runtime.Runtime{}, args, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	routeV2 := shouldRouteV2(runtime.NewReadOnly(), args)
	if routeV2 && !isV2MigrateCommand(args) {
		if err := runWithRoute(runtime.New(), args, os.Stdout, true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	release, err := instance.Lease()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer release()
	if err := runWithRoute(runtime.New(), args, os.Stdout, routeV2); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
