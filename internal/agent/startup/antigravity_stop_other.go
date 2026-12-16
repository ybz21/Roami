//go:build !linux

package agentstartup

// A process-group exit cannot attest to descendants that detached from it.
func armAntigravityStopProof() bool    { return false }
func antigravityChildrenStopped() bool { return false }

func disarmAntigravityStopProof() {}
