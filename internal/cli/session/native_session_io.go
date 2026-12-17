package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ybz21/Roami/internal/cli/nativeattach"
	"github.com/ybz21/Roami/internal/revive"
	roamirt "github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/session"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionreview "github.com/ybz21/Roami/internal/session/review"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	ui "github.com/ybz21/Roami/internal/terminal/ui"
)

func nativeCLIAttach(cli nativeTerminalBackend, args []string, in io.Reader, out, errOut io.Writer) (bool, int) {
	var sessionQuery, windowQuery, paneID string
	var showStatusBar bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--status-bar":
			showStatusBar = true
		case "--pane", "-p":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "missing value for --pane")
				return true, 2
			}
			i++
			paneID = args[i]
		case "--window", "-w":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "missing value for --window")
				return true, 2
			}
			i++
			windowQuery = args[i]
		default:
			if !strings.HasPrefix(args[i], "-") && sessionQuery == "" {
				sessionQuery = args[i]
			}
		}
	}
	// Support `SESSION:WINDOW` shorthand when `--window` is not explicitly given.
	if sessionQuery != "" && windowQuery == "" {
		if sPart, wPart, ok := strings.Cut(sessionQuery, ":"); ok && sPart != "" && wPart != "" {
			sessionQuery, windowQuery = sPart, wPart
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	var sessionID string
	if sessionQuery == "" {
		list, err := cli.List(ctx)
		cancel()
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		alive := make([]sessionbackend.SessionSummary, 0, len(list))
		for _, s := range list {
			if s.Status == sessionbackend.StatusAlive {
				alive = append(alive, s)
			}
		}
		if len(alive) == 0 {
			fmt.Fprintln(errOut, "没有活跃会话")
			return true, 1
		}
		if len(alive) == 1 {
			sessionID = alive[0].ID
		} else if isReaderTTY(in) {
			var b strings.Builder
			fmt.Fprintf(&b, "\n   %s:\n\n", ui.Bold("选择要进入的原生会话"))
			for i, s := range alive {
				disp := s.ID
				if s.Label != "" && s.Label != s.ID {
					disp = fmt.Sprintf("%s (%s)", s.Label, s.ID)
				}
				fmt.Fprintf(&b, "   %d) %s  [native]\n", i+1, disp)
			}
			choice, ok := ui.ReadLine(b.String() + "\n   输入编号或名称: ")
			if !ok {
				return true, 1
			}
			if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(alive) {
				sessionID = alive[n-1].ID
			} else {
				rCtx, rCancel := context.WithTimeout(context.Background(), 5*time.Second)
				id, rerr := resolveNativeSessionID(rCtx, cli, choice)
				rCancel()
				if rerr != nil {
					fmt.Fprintln(errOut, rerr)
					return true, 1
				}
				sessionID = id
			}
		} else {
			fmt.Fprintln(errOut, "多个原生会话活跃，请指定名称或 ID：")
			for _, s := range alive {
				fmt.Fprintf(errOut, "  %s\n", s.ID)
			}
			return true, 2
		}
	} else {
		id, err := resolveNativeSessionID(ctx, cli, sessionQuery)
		cancel()
		if errors.Is(err, sessionbackend.ErrSessionNotFound) {
			rt := roamirt.New()
			meta := sessmeta.New(rt.HomeDir)
			meta.DataDir = rt.DataDir
			row, lookupErr := meta.ResolveDormant(sessionQuery)
			if errors.Is(lookupErr, sql.ErrNoRows) {
				fmt.Fprintf(errOut, "session not found: %s\n", sessionQuery)
				return true, 1
			}
			if lookupErr != nil {
				fmt.Fprintln(errOut, lookupErr)
				return true, 1
			}
			restoreCtx, stopRestore := context.WithTimeout(context.Background(), 20*time.Second)
			rt.Context = restoreCtx
			res, restoreErr := revive.ReviveDormantWithBackend(rt, meta, row.Session, cli)
			stopRestore()
			if restoreErr != nil {
				fmt.Fprintln(errOut, restoreErr)
				return true, 1
			}
			id, err = res.Session, nil
			ui.Info(out, "已恢复 %s → %s", ui.Bold(res.From), ui.Bold(res.Session))
		}
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		sessionID = id
	}

	var windowID string
	if windowQuery != "" {
		wCtx, wCancel := context.WithTimeout(context.Background(), 5*time.Second)
		wins, err := cli.ListWindows(wCtx, sessionID)
		if err != nil {
			wCancel()
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		win, err := resolveNativeWindow(wins, windowQuery)
		if err != nil {
			wCancel()
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		if err := cli.SelectWindow(wCtx, sessionID, win.ID); err != nil {
			wCancel()
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		wCancel()
		windowID = win.ID
		if paneID == "" {
			paneID = win.ActivePaneID
		}
	}

	attachOpts := nativeattach.AttachOptions{
		SessionID: sessionID,
		WindowID:  windowID,
		PaneID:    paneID,
		In:        in,
		Out:       out,
		RawTTY:    true,
	}
	if showStatusBar {
		yes := true
		attachOpts.ShowStatusBar = &yes
	}
	if err := nativeattach.Attach(context.Background(), cli, cli, attachOpts); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	return true, 0
}

func nativeCLICapture(cli nativeTerminalBackend, args []string, out, errOut io.Writer) (bool, int) {
	var sessionQuery, windowQuery, paneID string
	includeHistory := false
	lines := 0
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--window", "-w":
			if i+1 < len(args) {
				i++
				windowQuery = args[i]
			}
		case "--pane", "-p":
			if i+1 < len(args) {
				i++
				paneID = args[i]
			}
		case "--lines", "-n":
			if i+1 < len(args) {
				i++
				if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
					lines = n
				}
			}
		case "--history", "-S":
			includeHistory = true
		default:
			if !strings.HasPrefix(args[i], "-") && sessionQuery == "" {
				sessionQuery = args[i]
			}
		}
	}
	if sessionQuery == "" {
		fmt.Fprintln(errOut, "usage: roami session capture <session> [--lines N] [--window W] [--pane P] [--history]")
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
	var windowID string
	if windowQuery != "" && paneID == "" {
		wins, err := cli.ListWindows(ctx, sessionID)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		win, err := resolveNativeWindow(wins, windowQuery)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		windowID = win.ID
		paneID = win.ActivePaneID
	}
	res, err := cli.Capture(ctx, sessionbackend.Target{SessionID: sessionID, WindowID: windowID, PaneID: paneID}, sessionbackend.CaptureOpts{
		Lines:          lines,
		IncludeHistory: includeHistory,
	})
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	fmt.Fprintln(out, res.Text)
	return true, 0
}

func nativeCLISend(cli nativeTerminalBackend, args []string, out io.Writer, errOut io.Writer) (bool, int) {
	if len(args) < 2 {
		fmt.Fprintln(errOut, "usage: roami session send <session> <message>")
		return true, 2
	}
	payload := strings.Join(args[1:], " ")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if strings.HasPrefix(payload, "[review.") {
		source := strings.TrimSpace(os.Getenv("ROAMI_SESSION"))
		sourcePane := strings.TrimSpace(os.Getenv("ROAMI_PANE"))
		if source == "" {
			fmt.Fprintln(errOut, "cannot verify the source review session")
			return true, 1
		}
		rt := roamirt.New()
		rt.Context = ctx
		store := sessionreview.Open(rt)
		state, err := cli.Observe(ctx, source)
		endpoint, bindErr := store.Endpoint(rt, source)
		root := endpoint.NativeRoot(state)
		if err != nil || bindErr != nil || (endpoint.RequiresPaneVerification() && (endpoint.Pane != sourcePane || root <= 1)) {
			fmt.Fprintln(errOut, "cannot verify the source review pane")
			return true, 1
		}
		target := strings.TrimSpace(args[0])
		if resolved, err := resolveNativeSessionID(ctx, cli, target); err == nil {
			target = resolved
		}
		identity := "native:" + state.HostInstanceID + ":" + state.SessionID
		if state.Backend == sessionbackend.BackendAgentAPI && state.ProcessID != "" {
			identity = state.ProcessID
		}
		_, err = store.QueueCLINative(ctx, rt, source, sourcePane, identity, root, target, payload)
		if err != nil {
			ui.Err(errOut, "%s", err)
			return true, 1
		}
		ui.Ok(out, "互审消息已排队发送到 %s", ui.Bold(target))
		return true, 0
	}
	sessionID, err := resolveNativeSessionID(ctx, cli, args[0])
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", args[0])
		return true, 1
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	if _, err := cli.Submit(ctx, sessionbackend.Target{SessionID: sessionID}, sessionbackend.SubmitReq{
		RequestID:      uuid.NewString(),
		Payload:        payload,
		SubmitEnter:    true,
		BracketedPaste: true,
	}); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	return true, 0
}

func nativeCLIKeys(backend sessionbackend.SessionBackend, args []string, errOut io.Writer) (bool, int) {
	if len(args) < 2 {
		fmt.Fprintln(errOut, "usage: roami session keys <session> <key...>")
		return true, 2
	}
	var input []byte
	for _, key := range args[1:] {
		if !session.ValidKey(key) {
			fmt.Fprintf(errOut, "unsupported session key %q\n", key)
			return true, 2
		}
		data, _ := sessionbackend.KeyBytes(key)
		input = append(input, data...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, err := resolveNativeSessionID(ctx, backend, args[0])
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", args[0])
		return true, 1
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	target := sessionbackend.Target{SessionID: id}
	lease, err := backend.ClaimControl(ctx, target, "cli-keys-"+uuid.NewString())
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	defer func() {
		_ = backend.ReleaseControl(ctx, target, lease.Controller, lease.ControlGen)
	}()
	if err := backend.WriteInput(ctx, target, lease.ControlGen, input); err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	return true, 0
}
