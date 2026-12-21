package agentstartup

import (
	"os"
	"runtime"
	"runtime/debug"
)

const (
	relayIdleGCPercent   = 20
	relayIdleMemoryLimit = 8 << 20 // 8 MiB soft ceiling for idle PTY relay wrappers
)

// releaseRelayMemory shrinks a resident startup relay wrapper's Go heap after
// startup observation hands off to steady-state passthrough, returning freed
// pages to the OS without interrupting the child agent process.
func releaseRelayMemory() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(relayIdleGCPercent)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(relayIdleMemoryLimit)
	}
	runtime.GC()
	debug.FreeOSMemory()
}
