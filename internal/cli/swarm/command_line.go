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
	if shouldRouteV2(runtime.NewReadOnly(), args) && !isV2MigrateCommand(args) {
		if err := Run(runtime.New(), args, os.Stdout); err != nil {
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
	if err := Run(runtime.New(), args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
