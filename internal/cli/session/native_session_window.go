package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ybz21/Roami/internal/cli/nativeattach"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	ui "github.com/ybz21/Roami/internal/terminal/ui"
)

func nativeCLIWindow(cli nativeTerminalBackend, args []string, in io.Reader, out, errOut io.Writer) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "new":
		var sessionQuery, name, dir string
		attachAfter := false
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "-c", "--dir":
				if i+1 >= len(rest) {
					fmt.Fprintln(errOut, "missing value for --dir")
					return true, 2
				}
				i++
				dir = rest[i]
			case "-a", "--attach":
				attachAfter = true
			default:
				if strings.HasPrefix(rest[i], "-") {
					fmt.Fprintf(errOut, "unknown flag %q\n", rest[i])
					return true, 2
				}
				if sessionQuery == "" {
					sessionQuery = rest[i]
				} else if name == "" {
					name = rest[i]
				}
			}
		}
		if sessionQuery == "" {
			fmt.Fprintln(errOut, "usage: roami session window new <session> [name] [-c dir] [--attach]")
			return true, 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		sessionID, err := resolveNativeSessionID(ctx, cli, sessionQuery)
		if errors.Is(err, sessionbackend.ErrSessionNotFound) {
			cancel()
			fmt.Fprintf(errOut, "session not found: %s\n", sessionQuery)
			return true, 1
		}
		if err != nil {
			cancel()
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		win, err := cli.NewWindow(ctx, sessionID, sessionbackend.WindowSpec{Name: name, Dir: dir, LoginShell: true})
		cancel()
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		if attachAfter && isReaderTTY(in) {
			if err := nativeattach.Attach(context.Background(), cli, cli, nativeattach.AttachOptions{
				SessionID: sessionID,
				WindowID:  win.ID,
				PaneID:    win.ActivePaneID,
				In:        in,
				Out:       out,
				RawTTY:    true,
			}); err != nil {
				fmt.Fprintln(errOut, err)
				return true, 1
			}
			return true, 0
		}
		fmt.Fprintln(out, win.ID)
		return true, 0

	case "ls", "list":
		return nativeCLIListWindows(cli, rest, out, errOut)

	case "select", "switch":
		if len(rest) < 2 {
			fmt.Fprintln(errOut, "usage: roami session window select <session> <window>")
			return true, 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sessionID, err := resolveNativeSessionID(ctx, cli, rest[0])
		if errors.Is(err, sessionbackend.ErrSessionNotFound) {
			fmt.Fprintf(errOut, "session not found: %s\n", rest[0])
			return true, 1
		}
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		wins, err := cli.ListWindows(ctx, sessionID)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		win, err := resolveNativeWindow(wins, rest[1])
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		if err := cli.SelectWindow(ctx, sessionID, win.ID); err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		ui.Ok(out, "已切换窗口 %s (%s)", ui.Bold(win.Name), win.ID)
		return true, 0

	case "kill", "rm", "close":
		if len(rest) < 1 {
			fmt.Fprintln(errOut, "usage: roami session window kill <session> [window]")
			return true, 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sessionID, err := resolveNativeSessionID(ctx, cli, rest[0])
		if errors.Is(err, sessionbackend.ErrSessionNotFound) {
			fmt.Fprintf(errOut, "session not found: %s\n", rest[0])
			return true, 1
		}
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		var targetWinID string
		if len(rest) >= 2 {
			wins, err := cli.ListWindows(ctx, sessionID)
			if err != nil {
				fmt.Fprintln(errOut, err)
				return true, 1
			}
			win, err := resolveNativeWindow(wins, rest[1])
			if err != nil {
				fmt.Fprintln(errOut, err)
				return true, 1
			}
			targetWinID = win.ID
		} else {
			st, err := cli.Observe(ctx, sessionID)
			if err != nil {
				fmt.Fprintln(errOut, err)
				return true, 1
			}
			targetWinID = st.ActiveWindowID
		}
		if err := cli.CloseWindow(ctx, sessionID, targetWinID); err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		ui.Ok(out, "窗口 %s 已关闭", ui.Bold(targetWinID))
		return true, 0

	default:
		return false, 0
	}
}

func nativeCLINewWindow(cli nativeTerminalBackend, args []string, out, errOut io.Writer) (bool, int) {
	if len(args) < 1 {
		fmt.Fprintln(errOut, "usage: roami session nw <session> [name]")
		return true, 2
	}
	var name string
	if len(args) > 1 {
		name = args[1]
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
	win, err := cli.NewWindow(ctx, sessionID, sessionbackend.WindowSpec{Name: name, LoginShell: true})
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	fmt.Fprintln(out, win.ID)
	return true, 0
}

func nativeCLIListWindows(cli nativeTerminalBackend, args []string, out, errOut io.Writer) (bool, int) {
	if len(args) < 1 {
		fmt.Fprintln(errOut, "usage: roami session lw <session>")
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
	st, err := cli.Observe(ctx, sessionID)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "INDEX\tWINDOW\tNAME\tACTIVE_PANE\tPANES\tSTATE")
	for i, w := range st.Windows {
		var panes []string
		if w.Layout != nil {
			panes = w.Layout.PaneIDs()
		}
		state := ""
		if w.ID == st.ActiveWindowID {
			state = "[活跃]"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", i+1, w.ID, w.Name, w.ActivePaneID, strings.Join(panes, ","), state)
	}
	_ = tw.Flush()
	return true, 0
}

func nativeCLICloseWindow(cli nativeTerminalBackend, args []string, _ io.Writer, errOut io.Writer) (bool, int) {
	if len(args) < 2 {
		fmt.Fprintln(errOut, "usage: roami session kw <session> <window>")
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
	wins, err := cli.ListWindows(ctx, sessionID)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	win, err := resolveNativeWindow(wins, args[1])
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	if err := cli.CloseWindow(ctx, sessionID, win.ID); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	return true, 0
}
