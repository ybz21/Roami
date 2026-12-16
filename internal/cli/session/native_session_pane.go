package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func nativeCLIPane(cli nativeTerminalBackend, args []string, out, errOut io.Writer) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ls", "list":
		var sessionQuery, windowQuery string
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "-w", "--window":
				if i+1 < len(rest) {
					i++
					windowQuery = rest[i]
				}
			default:
				if !strings.HasPrefix(rest[i], "-") && sessionQuery == "" {
					sessionQuery = rest[i]
				}
			}
		}
		if sessionQuery == "" {
			fmt.Fprintln(errOut, "usage: roami session pane ls <session> [-w window]")
			return true, 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sessionID, err := resolveNativeSessionID(ctx, cli, sessionQuery)
		if errors.Is(err, sessionbackend.ErrSessionNotFound) {
			fmt.Fprintf(errOut, "session not found: %s\n", sessionQuery)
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
		var filterWinID string
		if windowQuery != "" {
			win, err := resolveNativeWindow(st.Windows, windowQuery)
			if err != nil {
				fmt.Fprintln(errOut, err)
				return true, 1
			}
			filterWinID = win.ID
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "PANE\tWINDOW\tSTATE")
		for i, w := range st.Windows {
			if filterWinID != "" && w.ID != filterWinID {
				continue
			}
			if w.Layout == nil {
				continue
			}
			for _, pid := range w.Layout.PaneIDs() {
				state := ""
				if pid == st.ActivePaneID {
					state = "[当前]"
				} else if pid == w.ActivePaneID {
					state = "[窗口活跃]"
				}
				fmt.Fprintf(tw, "%s\t%d:%s (%s)\t%s\n", pid, i+1, w.Name, w.ID, state)
			}
		}
		_ = tw.Flush()
		return true, 0

	case "split":
		dir := sessionbackend.SplitHorizontal
		var sessionQuery, windowQuery, paneID, cwd string
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "--right", "--horizontal", "-H":
				dir = sessionbackend.SplitHorizontal
			case "--down", "--vertical", "-V", "-v":
				dir = sessionbackend.SplitVertical
			case "--window", "-w":
				if i+1 >= len(rest) {
					fmt.Fprintln(errOut, "missing value for --window")
					return true, 2
				}
				i++
				windowQuery = rest[i]
			case "--pane", "-p":
				if i+1 >= len(rest) {
					fmt.Fprintln(errOut, "missing value for --pane")
					return true, 2
				}
				i++
				paneID = rest[i]
			case "-c", "--dir":
				if i+1 >= len(rest) {
					fmt.Fprintln(errOut, "missing value for --dir")
					return true, 2
				}
				i++
				cwd = rest[i]
			default:
				if strings.HasPrefix(rest[i], "-") {
					fmt.Fprintf(errOut, "unknown flag %q\n", rest[i])
					return true, 2
				}
				if sessionQuery == "" {
					sessionQuery = rest[i]
				}
			}
		}
		if sessionQuery == "" {
			fmt.Fprintln(errOut, "usage: roami session pane split <session> [--right|--down] [-w window] [-p pane] [-c dir]")
			return true, 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sessionID, err := resolveNativeSessionID(ctx, cli, sessionQuery)
		if errors.Is(err, sessionbackend.ErrSessionNotFound) {
			fmt.Fprintf(errOut, "session not found: %s\n", sessionQuery)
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
		if paneID == "" && windowQuery != "" {
			win, err := resolveNativeWindow(st.Windows, windowQuery)
			if err != nil {
				fmt.Fprintln(errOut, err)
				return true, 1
			}
			paneID = win.ActivePaneID
		}
		if paneID == "" {
			paneID = st.ActivePaneID
		}
		_, newPaneID, err := cli.SplitPane(ctx, sessionID, paneID, sessionbackend.SplitSpec{
			Dir:        dir,
			Cwd:        cwd,
			LoginShell: true,
		})
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		fmt.Fprintln(out, newPaneID)
		return true, 0

	case "kill", "rm", "close":
		return nativeCLIClosePane(cli, rest, out, errOut)

	default:
		return false, 0
	}
}

func nativeCLISplit(cli nativeTerminalBackend, args []string, out, errOut io.Writer) (bool, int) {
	dir := sessionbackend.SplitHorizontal
	var sessionQuery, paneID, cwd string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-h":
			dir = sessionbackend.SplitHorizontal
		case "-v":
			dir = sessionbackend.SplitVertical
		case "--pane", "-p":
			if i+1 < len(args) {
				i++
				paneID = args[i]
			}
		case "-c", "-d", "--dir":
			if i+1 < len(args) {
				i++
				cwd = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") && sessionQuery == "" {
				sessionQuery = args[i]
			}
		}
	}
	if sessionQuery == "" {
		fmt.Fprintln(errOut, "usage: roami session split <session> [-h|-v] [-p pane] [-c dir]")
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sessionID, err := resolveNativeSessionID(ctx, cli, sessionQuery)
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", sessionQuery)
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
	if paneID == "" {
		paneID = st.ActivePaneID
	}
	_, newPaneID, err := cli.SplitPane(ctx, sessionID, paneID, sessionbackend.SplitSpec{
		Dir: dir,
		Cwd: cwd,
	})
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	fmt.Fprintln(out, newPaneID)
	return true, 0
}

func nativeCLIClosePane(cli nativeTerminalBackend, args []string, out, errOut io.Writer) (bool, int) {
	var sessionQuery, paneID string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--pane", "-p":
			if i+1 < len(args) {
				i++
				paneID = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") {
				if sessionQuery == "" {
					sessionQuery = args[i]
				} else if paneID == "" {
					paneID = args[i]
				}
			}
		}
	}
	if sessionQuery == "" {
		fmt.Fprintln(errOut, "usage: roami session kp <session> [pane]")
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sessionID, err := resolveNativeSessionID(ctx, cli, sessionQuery)
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", sessionQuery)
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
	if paneID == "" {
		paneID = st.ActivePaneID
	}
	if _, err := cli.ClosePane(ctx, sessionID, paneID); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	fmt.Fprintln(out, paneID)
	return true, 0
}
