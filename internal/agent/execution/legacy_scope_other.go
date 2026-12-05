//go:build !linux

package agentexecution

import "fmt"

const legacyReconciliationSupported = false

func openLegacyScope(string, func([]int) bool) (legacyScope, error) {
	return nil, fmt.Errorf("SESSION_LEGACY_SCOPE_UNSUPPORTED")
}

func thawRecordedLegacyScope(string, string) error {
	return fmt.Errorf("SESSION_LEGACY_SCOPE_UNSUPPORTED")
}
