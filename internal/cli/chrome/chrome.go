package chrome

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/ybz21/Roami/internal/cli/agent"
	"github.com/ybz21/Roami/internal/remote/browser/automation"
)

func Run(args []string) int {
	if len(args) == 2 && args[1] == "--help" {
		args = []string{"--help"}
	}
	if len(args) == 3 && args[0] == "record" && args[2] == "--help" && (args[1] == "start" || args[1] == "stop") {
		args = []string{"--help"}
	}
	if handled, code := agent.ManagedChrome(args); handled {
		return code
	}
	if err := automation.Run(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if e, ok := err.(*exec.ExitError); ok {
			return e.ExitCode()
		}
		return 1
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println("\n  Managed task forms (require the active Agent tool context):\n    roami chrome observe|screenshot --resource ID\n    roami chrome goto URL --observation ID\n    roami chrome click SELECTOR --observation ID\n    roami chrome fill|type SELECTOR TEXT --observation ID\n    roami chrome press KEY --observation ID\n    roami chrome upload SELECTOR ABSOLUTE_PATH --observation ID")
	}
	return 0
}
