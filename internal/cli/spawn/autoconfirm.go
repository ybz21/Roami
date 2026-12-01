package spawn

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/procctl"
	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessionipc"
	"github.com/ybz21/Roami/internal/tmuxruntime"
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

// RunAutoconfirm is the worker invoked by the hidden `__autoconfirm` subcommand.
func RunAutoconfirm(rt runtime.Runtime, sess string) {
	target := "=" + strings.TrimPrefix(sess, "=")
	trusted, bypassed := false, false
	for i := 0; i < 30; i++ {
		time.Sleep(time.Second)
		scr, err := rt.TmuxOutput("capture-pane", "-t", target, "-p")
		if err != nil {
			continue
		}
		if !trusted && strings.Contains(scr, "trust this folder") {
			_ = rt.Tmux("send-keys", "-t", target, "Enter")
			trusted = true
			continue
		}
		if !bypassed && strings.Contains(scr, "Bypass Permissions mode") {
			_ = rt.Tmux("send-keys", "-t", target, "Down", "Enter")
			bypassed = true
		}
		if trusted && bypassed {
			break
		}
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
	target := sessionbackend.Target{SessionID: sessionID, PaneID: paneID}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	trusted, bypassed := false, false
	for !trusted || !bypassed {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		state, err := host.Observe(ctx, sessionID)
		if err != nil {
			continue
		}
		if state.Status != sessionbackend.StatusAlive || state.HostInstanceID != hostID || !state.HasPane(paneID) {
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
