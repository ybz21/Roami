package terminal

import (
	"context"
	"os"
	"os/exec"

	creackpty "github.com/creack/pty"
)

func newBackend(_ func(string) string) TerminalBackend { return UnixBackend{} }

type paneMemoryGuard struct{}

func (*paneMemoryGuard) available() bool { return false }

func (UnixBackend) startPTY(_ context.Context, _ []string, newCommand func() *exec.Cmd, size *creackpty.Winsize) (*exec.Cmd, *os.File, paneScope, error) {
	cmd := newCommand()
	ptmx, err := creackpty.StartWithSize(cmd, size)
	return cmd, ptmx, nil, err
}
