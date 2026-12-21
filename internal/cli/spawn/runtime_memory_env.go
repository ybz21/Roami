package spawn

import (
	"strings"

	"github.com/ybz21/Roami/internal/agent"
)

// RuntimeMemoryEnvShellPrefix returns the overridable inline shell environment
// prefix for the given agent kind (Node.js or Go runtime heap tuning).
func RuntimeMemoryEnvShellPrefix(kind string) string {
	return agent.RuntimeMemoryEnvShellPrefix(kind)
}

// RuntimeMemoryEnvExport returns an `export ... && ` prefix for compound shell
// commands launching the given agent kind.
func RuntimeMemoryEnvExport(kind string) string {
	return agent.RuntimeMemoryEnvExport(kind)
}

// PrependRuntimeMemoryEnv prefixes a shell command with overridable runtime
// memory-tuning env vars when the command does not already carry them.
func PrependRuntimeMemoryEnv(kind, command string) string {
	prefix := agent.RuntimeMemoryEnvShellPrefix(kind)
	if prefix == "" || strings.TrimSpace(command) == "" {
		return command
	}
	if strings.Contains(command, prefix) {
		return command
	}
	return prefix + command
}
