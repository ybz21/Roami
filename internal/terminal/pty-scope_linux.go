package terminal

import (
	"context"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	creackpty "github.com/creack/pty"

	"github.com/ybz21/Roami/internal/memguard"
)

type paneMemoryGuard struct {
	value    func(string) string
	verified atomic.Pointer[memguard.Limits]
	report   sync.Once
}

func (g *paneMemoryGuard) available() bool {
	if g == nil {
		return false
	}
	verified := g.verified.Load()
	return verified != nil && *verified == g.limits(nil)
}

func newBackend(value func(string) string) TerminalBackend {
	b := UnixBackend{}
	if value == nil {
		return b
	}
	b.memory = &paneMemoryGuard{value: value}
	if l := b.memory.limits(nil); !l.Off() {
		scope, err := memguard.WithNativePaneScope(context.Background(), l, func(fd int) error {
			cmd := exec.Command("/bin/true")
			cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: fd}
			return cmd.Run()
		})
		if scope != nil {
			scope.Close()
		}
		b.memory.record(l, err)
	}
	return b
}

func (g *paneMemoryGuard) record(limits memguard.Limits, err error) {
	if limits == g.limits(nil) {
		if err != nil {
			g.verified.Store(nil)
		} else {
			g.verified.Store(&limits)
		}
	}
	if err != nil {
		g.report.Do(func() { log.Printf("native pane memory guard unavailable: %v", err) })
	}
}

func (g *paneMemoryGuard) limits(env []string) memguard.Limits {
	value := func(key string) string {
		for i := len(env) - 1; i >= 0; i-- {
			if v, ok := strings.CutPrefix(env[i], key+"="); ok {
				if v = strings.TrimSpace(v); v != "" {
					return v
				}
				break
			}
		}
		return g.value(key)
	}
	return memguard.From(value(memguard.EnvMax), value(memguard.EnvHigh), value(memguard.EnvSwap))
}

func (b UnixBackend) startPTY(ctx context.Context, env []string, newCommand func() *exec.Cmd, size *creackpty.Winsize) (*exec.Cmd, *os.File, paneScope, error) {
	var limits memguard.Limits
	var guardErr error
	if b.memory != nil {
		limits = b.memory.limits(env)
		if !limits.Off() {
			var cmd *exec.Cmd
			var ptmx *os.File
			scope, err := memguard.WithNativePaneScope(ctx, limits, func(fd int) error {
				cmd = newCommand()
				cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: fd}
				var launchErr error
				ptmx, launchErr = creackpty.StartWithSize(cmd, size)
				return launchErr
			})
			if err == nil {
				b.memory.record(limits, nil)
				return cmd, ptmx, scope, nil
			}
			guardErr = err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	cmd := newCommand()
	ptmx, err := creackpty.StartWithSize(cmd, size)
	// Failure in both launch paths can be caused by the pane command itself.
	if err == nil && guardErr != nil {
		b.memory.record(limits, guardErr)
	}
	return cmd, ptmx, nil, err
}
