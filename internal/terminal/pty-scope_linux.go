package terminal

import (
	"context"
	"log"
	"os"
	"os/exec"
	"syscall"

	creackpty "github.com/creack/pty"

	"github.com/ybz21/Roami/internal/memguard"
)

func newBackend(limits func() memguard.Limits) TerminalBackend {
	b := UnixBackend{}
	if limits == nil {
		return b
	}
	b.memory = &paneMemoryGuard{limits: limits}
	if l := limits(); !l.Off() {
		err := memguard.WithNativePaneScope(context.Background(), l, func(fd int) error {
			cmd := exec.Command("/bin/true")
			cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: fd}
			return cmd.Run()
		})
		b.memory.record(err)
	}
	return b
}

func (g *paneMemoryGuard) record(err error) {
	g.verified.Store(err == nil)
	if err != nil {
		g.report.Do(func() { log.Printf("native pane memory guard unavailable: %v", err) })
	}
}

func (b UnixBackend) startPTY(ctx context.Context, newCommand func() *exec.Cmd, size *creackpty.Winsize) (*exec.Cmd, *os.File, error) {
	var guardErr error
	if b.memory != nil {
		if limits := b.memory.limits(); !limits.Off() {
			var cmd *exec.Cmd
			var ptmx *os.File
			err := memguard.WithNativePaneScope(ctx, limits, func(fd int) error {
				cmd = newCommand()
				cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: fd}
				var err error
				ptmx, err = creackpty.StartWithSize(cmd, size)
				return err
			})
			if err == nil {
				b.memory.record(nil)
				return cmd, ptmx, nil
			}
			guardErr = err
		} else {
			b.memory.verified.Store(false)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	cmd := newCommand()
	ptmx, err := creackpty.StartWithSize(cmd, size)
	if err == nil && guardErr != nil {
		b.memory.record(guardErr)
	}
	return cmd, ptmx, err
}
