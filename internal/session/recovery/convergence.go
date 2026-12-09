package recovery

// ConvergenceLevel classifies the graded recovery state of a managed session
// execution from live execution through explicit closure sealing.
type ConvergenceLevel string

const (
	LevelLive                  ConvergenceLevel = "live"
	LevelUncertain             ConvergenceLevel = "uncertain"
	LevelStoppedOutcomeUnknown ConvergenceLevel = "stopped_outcome_unknown"
	LevelSettled               ConvergenceLevel = "settled"
	LevelClosed                ConvergenceLevel = "closed"
)

// ClassifyOutcome maps a session execution result and closure flag onto its
// graded convergence level without promoting unverified stops to settled.
func ClassifyOutcome(state string, inputStopped, outcomeKnown *bool, closed bool) ConvergenceLevel {
	if closed || state == ClosureState {
		return LevelClosed
	}
	if IsSettledOutcome(state, inputStopped, outcomeKnown) {
		return LevelSettled
	}
	if inputStopped != nil && *inputStopped {
		return LevelStoppedOutcomeUnknown
	}
	if state == "running" || state == "starting" || state == "preparing" || state == "cancelling" || state == "native_running" {
		return LevelLive
	}
	return LevelUncertain
}

// MarkUnknown transitions a lifecycle state to "unknown" while preserving the
// first recorded unknown reason so root-cause diagnostics are never masked.
func MarkUnknown(currentState, currentReason, nextReason string) (state, reason string) {
	if currentState != "unknown" || currentReason == "" {
		return "unknown", nextReason
	}
	return "unknown", currentReason
}
