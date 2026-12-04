package agentexecution

import "github.com/ybz21/Roami/internal/memguard"

const legacyReconciliationSupported = true

func openLegacyScope(path string, verify func([]int) bool) (legacyScope, error) {
	return memguard.OpenLegacyPaneScope(path, verify)
}
