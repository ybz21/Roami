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
	adapter, ok := residentTUIAdapter(executor)
	if !ok {
		return ""
	}
	key, fallback := adapter.HomeProfile()
	var home string
	if key != "" {
		home = os.Getenv(key)
	}
	if home == "" {
		if fallback == "" {
			return ""
		}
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
