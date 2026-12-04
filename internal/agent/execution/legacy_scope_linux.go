package agentexecution

import "github.com/ybz21/Roami/internal/memguard"

const legacyReconciliationSupported = true

func openLegacyScope(path string, verify func([]int) bool) (legacyScope, error) {
	scope, err := memguard.OpenLegacyPaneScope(path, verify)
	if err != nil {
		return nil, err
	}
	return scope, nil
}

func thawRecordedLegacyScope(path, identity string) error {
	return memguard.ThawRecordedLegacyScope(path, identity)
}
