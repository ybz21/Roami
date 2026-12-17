package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/cli/nativeattach"
	"github.com/ybz21/Roami/internal/id"
	roamirt "github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/session"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

func parseTermSize(raw string) (cols, rows uint16, err error) {
	wStr, hStr, ok := strings.Cut(strings.ToLower(strings.TrimSpace(raw)), "x")
	if !ok {
		return 0, 0, fmt.Errorf("invalid --size %q (expected WIDTHxHEIGHT)", raw)
	}
	w, err1 := strconv.Atoi(wStr)
	h, err2 := strconv.Atoi(hStr)
	if err1 != nil || err2 != nil || w < 20 || w > 1000 || h < 6 || h > 500 {
		return 0, 0, fmt.Errorf("invalid --size %q (expected 20..1000 x 6..500)", raw)
	}
	return uint16(w), uint16(h), nil
}

func nativeCLICreate(cli nativeTerminalBackend, args []string, in io.Reader, out, errOut io.Writer) int {
	spec := sessionbackend.CreateSpec{LoginShell: true}
	detach := false
	asJSON := false
	reuse := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--":
			if i+1 < len(args) {
				spec.Exe = args[i+1]
				spec.Args = args[i+2:]
				spec.LoginShell = false
			}
			i = len(args)
		case "-d", "--detach":
			detach = true
		case "--json":
			asJSON, detach = true, true
		case "-c", "--dir":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "missing value for --dir")
				return 2
			}
			i++
			spec.Dir = args[i]
		case "--size":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "missing value for --size")
				return 2
			}
			i++
			cols, rows, err := parseTermSize(args[i])
			if err != nil {
				fmt.Fprintln(errOut, err)
				return 2
			}
			spec.Cols, spec.Rows = cols, rows
		case "--label":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "missing value for --label")
				return 2
			}
			i++
			spec.Label = args[i]
		case "--no-reuse":
			reuse = false
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintf(errOut, "unknown flag %q\n", arg)
				return 2
			}
			if spec.SessionID == "" {
				spec.SessionID = arg
			} else if spec.Dir == "" {
				spec.Dir = arg
			}
		}
	}
	if spec.Dir == "" {
		if cwd, err := os.Getwd(); err == nil {
			spec.Dir = cwd
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// Match `roami session new`: reuse an alive session with the same name/label unless --no-reuse.
	var ref sessionbackend.SessionRef
	reused := false
	if reuse && spec.SessionID != "" {
		if existingID, rerr := resolveNativeSessionID(ctx, cli, spec.SessionID); rerr == nil {
			if st, oerr := cli.Observe(ctx, existingID); oerr == nil && st.Status == sessionbackend.StatusAlive {
				ref = sessionbackend.SessionRef{
					SessionID:      st.SessionID,
					Label:          st.Label,
					Backend:        sessionbackend.BackendNative,
					HostInstanceID: st.HostInstanceID,
					WindowID:       st.ActiveWindowID,
					PaneID:         st.ActivePaneID,
					Reused:         true,
				}
				reused = true
			}
		}
	}
	if !reused {
		if !reuse && spec.SessionID != "" {
			if spec.Label == "" {
				spec.Label = spec.SessionID
			}
			spec.SessionID = id.New()
		}
		var err error
		rt := roamirt.New()
		ref, err = rt.CreateNativeSession(ctx, cli, spec)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		if err := meta.Put(sessmeta.Row{
			Session: ref.SessionID, Label: ref.Label, InitialCwd: spec.Dir, CreatedBy: "new",
			Backend: string(ref.Backend), HostInstanceID: ref.HostInstanceID,
		}); err != nil {
			fmt.Fprintf(errOut, "record session %s: %v\n", ref.SessionID, err)
			if !ref.Reused {
				cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer stop()
				if closeErr := cli.Close(cleanup, ref.SessionID); closeErr != nil {
					fmt.Fprintf(errOut, "close unrecorded session %s: %v\n", ref.SessionID, closeErr)
				}
			}
			return 1
		}
	}

	if asJSON {
		payload := map[string]any{
			"session": ref.SessionID,
			"label":   ref.Label,
			"backend": ref.Backend,
			"window":  ref.WindowID,
			"pane":    ref.PaneID,
		}
		if reused {
			payload["reused"] = ref.SessionID
		}
		_ = json.NewEncoder(out).Encode(payload)
		return 0
	}
	// Attach immediately on an interactive TTY unless -d/--detach.
	if !detach && isReaderTTY(in) {
		if err := nativeattach.Attach(context.Background(), cli, cli, nativeattach.AttachOptions{
			SessionID: ref.SessionID,
			PaneID:    ref.PaneID,
			In:        in,
			Out:       out,
			RawTTY:    true,
			Cols:      spec.Cols,
			Rows:      spec.Rows,
		}); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		return 0
	}
	fmt.Fprintln(out, ref.SessionID)
	return 0
}

func nativeCLIFork(cli nativeTerminalBackend, args []string, in io.Reader, out, errOut io.Writer) (bool, int) {
	var pos []string
	dir, detach, asJSON := "", false, false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--dir", "-c":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "missing value for --dir")
				return true, 2
			}
			i++
			dir = args[i]
		case "--detach", "-d":
			detach = true
		case "--json":
			asJSON, detach = true, true
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(errOut, "unknown flag %q\n", args[i])
				return true, 2
			}
			pos = append(pos, args[i])
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	rt := roamirt.New()
	rt.Context = ctx
	var parentQuery, childLabel string
	switch len(pos) {
	case 1:
		parentQuery = strings.TrimSpace(os.Getenv("ROAMI_SESSION"))
		if parentQuery == "" {
			parentQuery = session.CurrentSession()
		}
		childLabel = pos[0]
	case 2:
		parentQuery, childLabel = pos[0], pos[1]
	default:
		fmt.Fprintln(errOut, "usage: roami session fork [parent] child [--dir path] [--detach] [--json]")
		return true, 2
	}
	if parentQuery == "" {
		fmt.Fprintln(errOut, "specify a parent session")
		return true, 2
	}
	parentID, err := resolveNativeSessionID(ctx, cli, parentQuery)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	state, err := cli.Observe(ctx, parentID)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	parentCwd := state.Cwd
	var releaseParent func()
	if state.Backend == sessionbackend.BackendNative {
		releaseParent, err = rt.InputLease("=" + parentID)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
	}
	defer func() {
		if releaseParent != nil {
			releaseParent()
		}
	}()
	if dir == "" {
		dir = strings.TrimSpace(parentCwd)
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	ref, err := rt.CreateNativeSession(ctx, cli, sessionbackend.CreateSpec{
		Label:      strings.TrimSpace(childLabel),
		Dir:        dir,
		LoginShell: true,
	})
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	_ = meta.Put(sessmeta.Row{
		Session:        ref.SessionID,
		Label:          strings.TrimSpace(childLabel),
		Parent:         parentID,
		CreatedBy:      "fork",
		InitialCwd:     dir,
		Backend:        string(sessionbackend.BackendNative),
		HostInstanceID: ref.HostInstanceID,
	})
	if dir != "" {
		_ = meta.SetHome(ref.SessionID, dir, "")
	}
	if releaseParent != nil {
		releaseParent()
		releaseParent = nil
	}
	if asJSON {
		_ = json.NewEncoder(out).Encode(map[string]any{
			"session": ref.SessionID,
			"label":   ref.Label,
			"parent":  parentID,
			"cwd":     dir,
			"backend": ref.Backend,
		})
		return true, 0
	}
	if !detach && isReaderTTY(in) {
		if err := nativeattach.Attach(context.Background(), cli, cli, nativeattach.AttachOptions{
			SessionID: ref.SessionID,
			PaneID:    ref.PaneID,
			In:        in,
			Out:       out,
			RawTTY:    true,
		}); err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		return true, 0
	}
	fmt.Fprintln(out, ref.SessionID)
	return true, 0
}
