package spawn

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/procctl"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/terminal/tmux"
)

// LaunchNativeAutoconfirm keeps first-run startup handling alive after the plugin invocation exits.
func LaunchNativeAutoconfirm(ref sessionbackend.SessionRef) {
	self, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(self, "__autoconfirm", ref.SessionID, ref.HostInstanceID, ref.PaneID)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Env = os.Environ()
	procctl.SetDetached(cmd)
	_ = cmd.Start()
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
}

// RunNativeAutoconfirm applies the same startup responses within the recorded native pane.
func RunNativeAutoconfirm(rt runtime.Runtime, sessionID, hostID, paneID string) {
	manager := sessionipc.NewManager(rt.DataDir, "", filepath.Join(rt.HomeDir, "config.yaml"))
	defer manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	host, err := manager.ExistingRouter(ctx)
	if err != nil {
		return
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	confirmStartup(ctx, host, sessionbackend.Target{SessionID: sessionID, PaneID: paneID}, hostID, tick.C)
}

func confirmStartup(ctx context.Context, host sessionbackend.SessionBackend, target sessionbackend.Target, hostID string, tick <-chan time.Time) {
	trusted, bypassed := false, false
	for !trusted || !bypassed {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		state, err := host.Observe(ctx, target.SessionID)
		if err != nil {
			continue
		}
		if state.Status != sessionbackend.StatusAlive || state.HostInstanceID != hostID || !state.HasPane(target.PaneID) {
			return
		}
		screen, err := host.Capture(ctx, target, sessionbackend.CaptureOpts{})
		if err != nil {
			continue
		}
		req := sessionbackend.SubmitReq{SubmitEnter: true}
		switch {
		case !trusted && strings.Contains(screen.Text, "trust this folder"):
			trusted = true
		case !bypassed && strings.Contains(screen.Text, "Bypass Permissions mode"):
			req.Payload = "\x1b[B"
			bypassed = true
		default:
			continue
		}
		if _, err := host.Submit(ctx, target, req); err != nil {
			return
		}
	}
}
