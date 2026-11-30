package terminal

import (
	"context"
	"os"
	"os/exec"

	creackpty "github.com/creack/pty"

	"github.com/ybz21/Roami/internal/memguard"
)

func newBackend(_ func() memguard.Limits) TerminalBackend { return UnixBackend{} }

func (UnixBackend) startPTY(_ context.Context, newCommand func() *exec.Cmd, size *creackpty.Winsize) (*exec.Cmd, *os.File, error) {
	cmd := newCommand()
	ptmx, err := creackpty.StartWithSize(cmd, size)
	return cmd, ptmx, err
}
