// Package paths assembles the context-bound commands exposed by the Roami CLI.
package paths

import (
	agentcommands "github.com/ybz21/Roami/agent-runtime"
	okrcommands "github.com/ybz21/Roami/agent-runtime/src/roami_okr"
)

func Managed() map[string][]string {
	paths := agentcommands.Paths()
	for name, path := range okrcommands.Paths() {
		paths[name] = path
	}
	return paths
}
