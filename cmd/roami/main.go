package main

import (
	"os"

	"github.com/ybz21/Roami/internal/cli/agent"
)

// version 是 roam 版本号，发布时由 -ldflags "-X main.version=<tag>" 注入（默认 dev）。
var version = "dev"

// Release builds keep RSI unavailable, including when old local preferences enabled it.
var buildChannel = "release"

var agentBuild = agent.Build{Version: version, Channel: buildChannel}

func main() {
	if handled, code := runCLI(); handled {
		os.Exit(code)
	}
	runServer()
}
