//go:build !linux

package terminallog

import (
	"fmt"
	"os"
)

const pruneSupported = false

func openForPrune(d *logDirectory, name string) (*os.File, error) {
	return d.Open(name)
}

func acquirePruneLease(*os.File) (bool, error) {
	return false, fmt.Errorf("terminal log occupancy cannot be verified on this platform")
}

func pruneLeaseIntact(*os.File) bool { return false }

func releasePruneLease(*os.File) {}

func pruneLinksMatch(os.FileInfo, int) bool { return false }

func discardRotatedLog(stage *stagedLogs, name string) error { return stage.Remove(name) }
