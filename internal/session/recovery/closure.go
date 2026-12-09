package recovery

import (
	"errors"
	"path/filepath"
)

// ClosureState is the canonical state written to session closure seals.
const ClosureState = "closed"

// ErrClosureUnavailable indicates a missing or non-canonical closure record.
var ErrClosureUnavailable = errors.New("SESSION_LIFECYCLE_UNAVAILABLE")

// ValidateClosureState enforces that a decoded closure seal records the
// canonical closed state.
func ValidateClosureState(state string) error {
	if state != ClosureState {
		return ErrClosureUnavailable
	}
	return nil
}

// ClosureMarkerPath returns the per-resource closure seal path under dataDir.
func ClosureMarkerPath(dataDir, resourceID string) string {
	return filepath.Join(dataDir, "agents", "closed-sessions", resourceID+".json")
}

// IsSettledOutcome reports whether a terminal execution result has verified
// both stopped input and known outcome before permitting closure or reuse.
func IsSettledOutcome(state string, inputStopped, outcomeKnown *bool) bool {
	if state != "succeeded" && state != "failed" && state != "cancelled" {
		return false
	}
	return inputStopped != nil && *inputStopped && outcomeKnown != nil && *outcomeKnown
}

// CanSealIdleSession checks whether a bound lifecycle state is safe to seal as
// explicitly closed without stranding active turns, tools, conflicts, or model
// selection dialogues.
func CanSealIdleSession(state, unknownReason string, endedIdle, missing bool, launchKey string, activeTools int, hasConflict, hasModelSelection bool) bool {
	idle := state == "idle" && unknownReason == "" && (missing || !endedIdle)
	if missing && state == "unknown" && endedIdle && unknownReason == "SESSION_INTERRUPTED" {
		idle = true
	}
	return idle && launchKey == "" && activeTools == 0 && !hasConflict && !hasModelSelection
}
