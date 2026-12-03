package agentexecution

import (
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
)

func sessionHostProof() string { return agentlifecycle.HostProof() }

func sessionDirectoryProof(directory string) string { return agentlifecycle.DirectoryProof(directory) }

func providerHome(executor string) string {
	key, fallback := "CODEX_HOME", ".codex"
	if executor == "claude" {
		key, fallback = "CLAUDE_CONFIG_DIR", ".claude"
	}
	home := os.Getenv(key)
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = filepath.Join(user, fallback)
	}
	canonical, err := record.CanonicalDirectory(home)
	if err != nil {
		return ""
	}
	return canonical
}
