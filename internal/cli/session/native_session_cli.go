package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/embedded"
	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/server/config"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/backend/agentapi"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/terminal/ttyraw"
)

// maybeRunNativeSessionCLI integrates native roami-term sessions into `roami session`:
//   - `new` and `fork`: create on roami-term on all platforms.
//   - `ls`: reads the native session roster.
//   - target commands (`a/attach/sp/kp/nw/lw/kw/capture/send/rename/kill/pause/resume/reclaim/compact`):
//     route by ID or unique friendly label to the running native host.
func maybeRunNativeSessionCLI(args []string) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "new", "fork", "resolve", "ls", "a", "attach", "window", "pane", "host", "sp", "split", "kp", "nw", "lw", "kw", "capture", "send", "keys", "rename", "kill", "processes", "process-stop", "pause", "resume", "reclaim", "compact":
	default:
		return false, 0
	}
	if isHelpInvocation(cmd, rest) {
		return false, 0
	}
	return dispatchNativeSessionCLI(cmd, rest, os.Stdin, os.Stdout, os.Stderr)
}

func isHelpInvocation(cmd string, rest []string) bool {
	if len(rest) == 0 {
		return cmd == "window" || cmd == "pane" || cmd == "host"
	}
	// Preserve literal payloads for `send <session> --help` and legacy `sp -h` (horizontal split).
	if cmd == "send" && len(rest) >= 2 {
		return false
	}
	if (cmd == "sp" || cmd == "split") && len(rest) == 1 && rest[0] == "-h" {
		return false
	}
	if rest[0] == "--help" || rest[0] == "-h" || rest[0] == "help" {
		return true
	}
	last := rest[len(rest)-1]
	if last == "--help" || (last == "-h" && cmd != "sp" && cmd != "split") {
		return true
	}
	return false
}

func extractBackendFlag(args []string) (backend string, filtered []string, err error) {
	filtered = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			filtered = append(filtered, args[i:]...)
			break
		}
		if arg == "--backend" {
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("missing value for --backend (use native)")
			}
			i++
			backend = strings.ToLower(strings.TrimSpace(args[i]))
			continue
		}
		if v, ok := strings.CutPrefix(arg, "--backend="); ok {
			backend = strings.ToLower(strings.TrimSpace(v))
			continue
		}
		filtered = append(filtered, arg)
	}
	if backend != "" && backend != "native" {
		return "", nil, fmt.Errorf("unknown --backend %q (use native)", backend)
	}
	return backend, filtered, nil
}

type nativeTerminalBackend interface {
	sessionbackend.SessionBackend
	sessionbackend.LayoutBackend
}

func dispatchNativeSessionCLI(cmd string, args []string, in io.Reader, out, errOut io.Writer) (bool, int) {
	backendFlag, rest, err := extractBackendFlag(args)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 2
	}
	creates := cmd == "new" || cmd == "fork"
	explicitNative := backendFlag == "native" || runtime.GOOS == "windows"

	if creates {
		release, err := instance.Lease()
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		defer release()
	}

	paths, err := storage.ResolvePaths("", "")
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	var dormant bool
	if (cmd == "a" || cmd == "attach") && len(rest) > 0 {
		meta := sessmeta.New(paths.Home)
		meta.DataDir = paths.Data
		_, err := meta.ResolveDormant(strings.SplitN(rest[0], ":", 2)[0])
		dormant = !errors.Is(err, sql.ErrNoRows)
	}
	selfBin, _ := os.Executable()
	if selfBin != "" {
		if resolved, rerr := filepath.EvalSymlinks(selfBin); rerr == nil {
			selfBin = resolved
		}
	}
	termBin := sessionipc.ResolveTerminalBinary(selfBin)
	if termBin == "" {
		termBin = embedded.EnsureTermBinary(paths.Data)
	}
	mgr := sessionipc.NewManager(paths.Data, termBin, config.ResolvePath(), memguard.EnvMax, memguard.EnvHigh, memguard.EnvSwap)
	defer mgr.Close()

	if cmd == "host" {
		return nativeCLIHost(mgr, rest, out, errOut)
	}

	connCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	var cli *sessionbackend.Router
	if cmd != "ls" && (creates || explicitNative || dormant) {
		cli, err = mgr.Router(connCtx)
	} else {
		// Never spawn roami-term just to list or probe whether an existing target lives in native.
		cli, err = mgr.ExistingRouter(connCtx)
	}
	cancel()
	apiBackend := agentapi.New(paths.Home, paths.Data)
	if cli != nil {
		cli.Register(string(sessionbackend.BackendAgentAPI), apiBackend)
	} else if errors.Is(err, sessionipc.ErrNoActiveHost) && !creates && !explicitNative && !dormant {
		cli = sessionbackend.NewRouter("", map[string]sessionbackend.SessionBackend{
			string(sessionbackend.BackendAgentAPI): apiBackend,
		})
		err = nil
	}
	if cmd == "ls" {
		if err != nil && !errors.Is(err, sessionipc.ErrNoActiveHost) {
			fmt.Fprintf(errOut, "native terminal host unavailable: %v\n", err)
			return true, 1
		}
		return true, nativeCLIList(mgr, cli, paths, rest, backendFlag == "native", out, errOut)
	}
	if err != nil {
		fmt.Fprintf(errOut, "native terminal host unavailable: %v\n", err)
		return true, 1
	}

	switch cmd {
	case "new":
		return true, nativeCLICreate(cli, rest, in, out, errOut)
	case "fork":
		return nativeCLIFork(cli, rest, in, out, errOut)
	case "resolve":
		return nativeCLIResolve(cli, rest, out, errOut)
	case "a", "attach":
		return nativeCLIAttach(cli, rest, in, out, errOut)
	case "window":
		return nativeCLIWindow(cli, rest, in, out, errOut)
	case "pane":
		return nativeCLIPane(cli, rest, out, errOut)
	case "sp", "split":
		return nativeCLISplit(cli, rest, out, errOut)
	case "kp":
		return nativeCLIClosePane(cli, rest, out, errOut)
	case "nw":
		return nativeCLINewWindow(cli, rest, out, errOut)
	case "lw":
		return nativeCLIListWindows(cli, rest, out, errOut)
	case "kw":
		return nativeCLICloseWindow(cli, rest, out, errOut)
	case "processes", "process-stop":
		return nativeCLIProcesses(cli, rest, cmd == "process-stop", out, errOut)
	case "pause", "resume":
		return nativeCLIPause(cli, rest, cmd == "pause", out, errOut)
	case "reclaim":
		return nativeCLIReclaim(cli, rest, out, errOut)
	case "compact":
		return nativeCLICompact(cli, rest, out, errOut)
	case "capture":
		return nativeCLICapture(cli, rest, out, errOut)
	case "send":
		return nativeCLISend(cli, rest, out, errOut)
	case "keys":
		return nativeCLIKeys(cli, rest, errOut)
	case "rename":
		return nativeCLIRename(cli, paths, rest, out, errOut)
	case "kill":
		return nativeCLIKill(cli, paths, rest, out, errOut)
	default:
		return false, 0
	}
}

func isReaderTTY(r io.Reader) bool {
	if f, ok := r.(*os.File); ok {
		return ttyraw.IsTerminal(f.Fd())
	}
	return false
}

// resolveNativeSessionID resolves a session query by exact ID first, then unique friendly label.
func resolveNativeSessionID(ctx context.Context, cli sessionbackend.SessionBackend, query string) (string, error) {
	if query == "" {
		return "", sessionbackend.ErrSessionNotFound
	}
	if _, err := cli.Observe(ctx, query); err == nil {
		return query, nil
	} else if !errors.Is(err, sessionbackend.ErrSessionNotFound) {
		return "", err
	}
	list, err := cli.List(ctx)
	if err != nil {
		return "", err
	}
	var matches []string
	for _, s := range list {
		if s.ID == query {
			return s.ID, nil
		}
		if s.Label == query {
			matches = append(matches, s.ID)
		}
	}
	switch len(matches) {
	case 0:
		return "", sessionbackend.ErrSessionNotFound
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("多个原生会话匹配 %q（%s），请改用会话 ID", query, strings.Join(matches, ", "))
	}
}

// resolveNativeWindow resolves a window query by exact ID, exact Name, or 1-based index.
func resolveNativeWindow(wins []sessionbackend.Window, query string) (sessionbackend.Window, error) {
	if query == "" {
		return sessionbackend.Window{}, sessionbackend.ErrWindowNotFound
	}
	for _, w := range wins {
		if w.ID == query {
			return w, nil
		}
	}
	var nameMatches []sessionbackend.Window
	for _, w := range wins {
		if w.Name == query {
			nameMatches = append(nameMatches, w)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		ids := make([]string, len(nameMatches))
		for i, w := range nameMatches {
			ids[i] = w.ID
		}
		return sessionbackend.Window{}, fmt.Errorf("多个窗口同名 %q（%s），请改用窗口 ID 或序号", query, strings.Join(ids, ", "))
	}
	if idx, err := strconv.Atoi(query); err == nil && idx >= 1 && idx <= len(wins) {
		return wins[idx-1], nil
	}
	return sessionbackend.Window{}, fmt.Errorf("找不到窗口 %q（共 %d 个窗口，可用 roami session window ls 查看）", query, len(wins))
}
