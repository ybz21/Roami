package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/cli/agent"
	"github.com/ybz21/Roami/internal/cli/command"
	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/server/config"
	tmuxrt "github.com/ybz21/Roami/internal/terminal/tmux"
)

// version 是 roam 版本号，发布时由 -ldflags "-X main.version=<tag>" 注入（默认 dev）。
var version = "dev"

// Release builds keep RSI unavailable, including when old local preferences enabled it.
var buildChannel = "release"

var agentBuild = agent.Build{Version: version, Channel: buildChannel}
var commandLine = command.Dispatcher{Build: agentBuild}

func main() {
	if command.RetiredSessionEntry(filepath.Base(os.Args[0])) {
		_, code := commandLine.Run(nil)
		os.Exit(code)
	}
	bin, _ := os.Executable()
	tmuxrt.SetTerminalLogExecutable(bin)
	// Route commands before the server flag parser sees their arguments.
	config.BridgeEnvAliases() // ROAMI_* 与 ROAM_* 互为别名（改名前写好的脚本继续有效）
	args, parseErr := instance.ParsePaths(os.Args[1:])
	if parseErr != nil {
		log.Print(parseErr)
		os.Exit(2)
	}
	os.Args = append([]string{os.Args[0]}, args...)

	serverMode := len(os.Args) > 1 && os.Args[1] == "server"
	if serverMode {
		if handled, code := commandLine.ShowHelp(os.Args[1:]); handled {
			os.Exit(code)
		}
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
	}
	if !serverMode {
		if handled, code := commandLine.Run(os.Args[1:]); handled {
			os.Exit(code)
		}
	}

	runServer()
}
