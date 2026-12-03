package session

import ui "github.com/ybz21/Roami/internal/terminal/ui"

func Run(args []string, fallback func([]string) int) int {
	for len(args) > 0 && (args[0] == "-q" || args[0] == "--quiet" || args[0] == "--agent") {
		ui.SetAgentMode(true)
		args = args[1:]
	}
	if nativeSessionNewRequested(args) {
		return runNativeSessionNew(args[1:])
	}
	if handled, code := maybeRunNativeSessionCLI(args); handled {
		return code
	}
	return fallback(args)
}
