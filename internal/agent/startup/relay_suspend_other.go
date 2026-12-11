//go:build !linux && !darwin

package agentstartup

import (
	"context"
	"io"
	"os"

	"github.com/ybz21/Roami/internal/terminal"
	"github.com/ybz21/Roami/internal/terminal/ttyraw"
)

func suspendRelay(context.Context, *ttyraw.RawGuard, uintptr, terminal.Terminal, func(cols, rows uint16)) relaySuspendResult {
	return relaySuspendUnhandled
}

func writeTerminalOutput(seq string) {
	_, _ = io.WriteString(os.Stdout, seq)
}
