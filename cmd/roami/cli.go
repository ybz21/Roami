package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/cli/command"
	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/server/config"
	tmuxrt "github.com/ybz21/Roami/internal/terminal/tmux"
)

var commandLine = command.Dispatcher{Build: agentBuild}

// runCLI leaves the server arguments in os.Args for flag.Parse.
func runCLI() (handled bool, code int) {
	if command.RetiredSessionEntry(filepath.Base(os.Args[0])) {
		return commandLine.Run(nil)
	}
	bin, _ := os.Executable()
	tmuxrt.SetTerminalLogExecutable(bin)
	// Route commands before the server flag parser sees their arguments.
	config.BridgeEnvAliases() // ROAMI_* 与 ROAM_* 互为别名（改名前写好的脚本继续有效）
	args, parseErr := instance.ParsePaths(os.Args[1:])
	if parseErr != nil {
		log.Print(parseErr)
		return true, 2
	}
	os.Args = append([]string{os.Args[0]}, args...)

	if len(os.Args) > 1 && os.Args[1] == "server" {
		if handled, code := commandLine.ShowHelp(os.Args[1:]); handled {
			return true, code
		}
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
		return false, 0
	}
	return commandLine.Run(os.Args[1:])
}
