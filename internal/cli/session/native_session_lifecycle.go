package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	roamirt "github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
	ui "github.com/ybz21/Roami/internal/terminal/ui"
)

func nativeCLIRename(cli nativeTerminalBackend, paths storage.Paths, args []string, _ io.Writer, errOut io.Writer) (bool, int) {
	if len(args) < 2 {
		fmt.Fprintln(errOut, "usage: roami session rename <session> <label>")
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sessionID, err := resolveNativeSessionID(ctx, cli, args[0])
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", args[0])
		return true, 1
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	label := strings.Join(args[1:], " ")
	if err := cli.Rename(ctx, sessionID, label); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	meta := sessmeta.New(paths.Home)
	meta.DataDir = paths.Data
	_ = meta.SetLabel(sessionID, label)
	return true, 0
}

func nativeCLIKill(cli nativeTerminalBackend, paths storage.Paths, args []string, _ io.Writer, errOut io.Writer) (bool, int) {
	if len(args) < 1 {
		fmt.Fprintln(errOut, "usage: roami session kill <session>")
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sessionID, err := resolveNativeSessionID(ctx, cli, args[0])
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", args[0])
		return true, 1
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	if err := cli.Close(ctx, sessionID); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	meta := sessmeta.New(paths.Home)
	meta.DataDir = paths.Data
	if err := meta.OnKill(sessionID); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	return true, 0
}

func parseSessionTargetAndJSON(args []string) (target string, asJSON bool) {
	for _, arg := range args {
		if arg == "--json" {
			asJSON = true
			continue
		}
		if !strings.HasPrefix(arg, "-") && target == "" {
			target = arg
		}
	}
	return target, asJSON
}

func nativeCLIPause(cli sessionbackend.SessionBackend, args []string, pause bool, out, errOut io.Writer) (bool, int) {
	target, asJSON := parseSessionTargetAndJSON(args)
	if target == "" {
		cmd := "resume"
		if pause {
			cmd = "pause"
		}
		fmt.Fprintf(errOut, "usage: roami session %s <session> [--json]\n", cmd)
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, err := resolveNativeSessionID(ctx, cli, target)
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintln(errOut, "SESSION_TARGET_NOT_FOUND")
		return true, 1
	}
	if err != nil {
		if strings.Contains(err.Error(), "多个原生会话匹配") {
			fmt.Fprintln(errOut, "SESSION_TARGET_AMBIGUOUS")
		} else {
			fmt.Fprintln(errOut, err)
		}
		return true, 1
	}
	state, err := cli.Observe(ctx, id)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	rt := roamirt.New()
	rt.Context = ctx
	if err := rt.SetPausedNative(ctx, state, pause, "manual"); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	if asJSON {
		_ = json.NewEncoder(out).Encode(map[string]bool{"paused": pause})
		return true, 0
	}
	if pause {
		ui.Ok(out, "已暂停会话 %s", ui.Bold(id))
	} else {
		ui.Ok(out, "已继续会话 %s", ui.Bold(id))
	}
	return true, 0
}

func nativeCLIReclaim(cli sessionbackend.SessionBackend, args []string, out, errOut io.Writer) (bool, int) {
	target, asJSON := parseSessionTargetAndJSON(args)
	if target == "" {
		fmt.Fprintln(errOut, "usage: roami session reclaim <session> [--json]")
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, err := resolveNativeSessionID(ctx, cli, target)
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", target)
		return true, 1
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	state, err := cli.Observe(ctx, id)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	rt := roamirt.New()
	rt.Context = ctx
	relief, err := rt.ReclaimNativeSession(state, false)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	if asJSON {
		_ = json.NewEncoder(out).Encode(relief)
		return true, 0
	}
	fmt.Fprintf(out, "%s: %s\n", id, relief.ReclaimStatus)
	return true, 0
}

func nativeCLICompact(cli sessionbackend.SessionBackend, args []string, out, errOut io.Writer) (bool, int) {
	target, asJSON := parseSessionTargetAndJSON(args)
	if target == "" {
		fmt.Fprintln(errOut, "usage: roami session compact <session> [--json]")
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, err := resolveNativeSessionID(ctx, cli, target)
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", target)
		return true, 1
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	state, err := cli.Observe(ctx, id)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	rt := roamirt.New()
	rt.Context = ctx
	relief, err := rt.CompactNativeSession(ctx, cli, state, false)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	if asJSON {
		_ = json.NewEncoder(out).Encode(relief)
		return true, 0
	}
	fmt.Fprintf(out, "%s: %s\n", id, relief.CompactStatus)
	return true, 0
}
