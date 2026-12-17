package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/cli/completion"
	dbcmd "github.com/ybz21/Roami/internal/cli/db"
	envelope "github.com/ybz21/Roami/internal/cli/env"
	"github.com/ybz21/Roami/internal/cli/group"
	"github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/interactive"
	plugincmd "github.com/ybz21/Roami/internal/cli/plugin"
	"github.com/ybz21/Roami/internal/cli/spawn"
	swarmcommand "github.com/ybz21/Roami/internal/cli/swarm"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/session"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal/ui"
)

const version = runtime.Version

type App struct {
	rt         runtime.Runtime
	out        io.Writer
	runSession interactive.Runner
}

func New() App {
	return App{rt: runtime.New(), out: os.Stdout}
}

func (a App) WithOutput(out io.Writer) App {
	a.out = out
	a.rt.Output = out
	return a
}

func (a App) WithSessionRunner(run interactive.Runner) App {
	a.runSession = run
	return a
}

func (a App) interactive() error {
	run := a.runSession
	if run == nil {
		run = a.Run
	}
	return interactive.Run(a.rt, version, run)
}

func (a App) Run(args []string) error {
	args = stripQuiet(args)
	if ShowHelp(args, a.out) {
		return nil
	}
	if len(args) > 0 && !sessionCommand(args[0]) {
		return fmt.Errorf("unknown session command %q; use roami session help", args[0])
	}
	if len(args) == 0 {
		return a.interactive()
	}
	cmd := args[0]
	rest := args[1:]
	out := a.out
	switch cmd {
	// ── hidden helpers ──
	case "__autoconfirm":
		if len(rest) == 3 {
			spawn.RunNativeAutoconfirm(a.rt, rest[0], rest[1], rest[2])
		}
		return nil
	case "_plugin-host": // 插件子进程入口(stdio JSON-RPC,勿直接调用)
		return plugincmd.HostMain(rest)

	case "-h", "--help", "help":
		help.Show(version, out)
		return nil

	case "-i", "--interactive":
		return a.interactive()
	case "completion":
		return completion.Install(out)

	case "-v", "--version":
		fmt.Fprintf(out, "roami session v%s\n", version)
		return nil

	// ── session management (roami-term) ──
	case "ls":
		if has(rest, "--tree") {
			if has(rest, "--json") {
				return session.TreeJSON(a.meta(), nil, out)
			}
			return session.Tree(a.meta(), nil, out)
		}
		if has(rest, "--json") {
			return session.ListJSON(a.meta(), nil, out)
		}
		return session.List(a.meta(), nil, out)
	case "new", "fork", "a", "attach", "d", "detach", "kill", "rename", "processes", "process-stop", "pause", "resume", "reclaim", "compact", "resolve", "send", "keys",
		"window", "pane", "host", "nw", "lw", "kw", "sp", "split", "kp", "capture":
		return fmt.Errorf("session %s requires the native terminal host (roami-term)", cmd)
	case "children":
		return session.Children(a.meta(), rest, out)
	case "parent":
		return session.ParentCmd(a.meta(), rest, out)
	case "memory-status", "memory-setup-script":
		return session.MemoryRecovery(cmd, out)

	case "status":
		return a.runStatus(rest)

	// ── env ──
	case "env":
		return envelope.Run(a.rt, rest, out)
	case "info":
		sessions := a.liveNativeSessionCount()
		if has(rest, "--json") {
			return session.InfoJSON(a.rt, version, sessions, out)
		}
		fmt.Fprintf(out, "roami session v%s (host: roami-term, sessions: %d, data: %s)\n", version, sessions, a.rt.DataDir)
		return nil

	// ── swarm ──
	case "swarm":
		return swarmcommand.Run(a.rt, rest, out)

	// ── plugins ──
	case "db":
		return dbcmd.Run(a.rt, rest, out)
	case "plugin":
		return plugincmd.Run(a.rt, rest, out)

	default:
		return fmt.Errorf("unknown session command %q; use roami session help", cmd)
	}
}

func (a App) liveNativeSessionCount() int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	mgr := sessionipc.NewManager(a.rt.DataDir, "", "")
	defer mgr.Close()
	router, err := mgr.ExistingRouter(ctx)
	if err != nil {
		return 0
	}
	rows, err := router.List(ctx)
	if err != nil {
		return 0
	}
	count := 0
	for _, r := range rows {
		if r.Status == sessionbackend.StatusAlive && !strings.HasPrefix(r.ID, "_ttmux-") {
			count++
		}
	}
	return count
}

// ShowHelp runs before storage migration or acquiring an instance lease.
func ShowHelp(args []string, out io.Writer) bool {
	args = stripQuiet(args)
	if len(args) == 2 && help.IsHelp(args[0]) && (args[1] == "--all" || args[1] == "-a") {
		help.ShowAll(version, out)
		return true
	}
	if len(args) == 2 && (args[0] == "--all" || args[0] == "-a") && help.IsHelp(args[1]) {
		help.ShowAll(version, out)
		return true
	}
	topic, requested := help.Request(args)
	if !requested || len(args) == 0 {
		return false
	}
	// sp -h has always meant horizontal splitting.
	if len(args) == 2 && (args[0] == "sp" || args[0] == "split") && args[1] == "-h" {
		return false
	}
	if topic == "" {
		help.Show(version, out)
		return true
	}
	if help.Command(topic, out) {
		return true
	}
	if sessionCommand(topic) {
		help.Show(version, out)
		return true
	}
	return false
}

func (a App) runStatus(args []string) error {
	if len(args) < 1 {
		_ = session.List(a.meta(), nil, a.out)
		fmt.Fprintln(a.out)
		return group.List(a.rt, nil, a.out)
	}
	if len(args) >= 2 && args[1] == "--json" {
		return group.StatusJSON(a.rt, args[0], a.out)
	}
	return group.Status(a.rt, args[0], a.out)
}

func (a App) meta() *sessmeta.Store { return sessmeta.New(a.rt.HomeDir) }

// stripQuiet consumes leading global -q/--quiet/--agent flags (before the
// command), enabling machine-friendly output (also settable via TTMUX_AGENT=1).
func stripQuiet(args []string) []string {
	for len(args) > 0 {
		switch args[0] {
		case "-q", "--quiet", "--agent":
			ui.SetAgentMode(true)
			args = args[1:]
		default:
			return args
		}
	}
	return args
}

func has(args []string, want string) bool {
	for _, arg := range args {
		if strings.EqualFold(arg, want) {
			return true
		}
	}
	return false
}

func (a App) WithContext(ctx context.Context) App { a.rt.Context = ctx; return a }

func sessionCommand(command string) bool {
	switch command {
	case "__autoconfirm", "_plugin-host", "help", "-h", "--help", "-i", "--interactive", "completion", "-v", "--version",
		"ls", "new", "fork", "children", "parent", "a", "attach", "d", "detach", "kill", "rename", "processes", "process-stop", "pause", "resume", "reclaim", "compact", "memory-status", "memory-setup-script", "resolve", "send", "keys",
		"window", "pane", "host", "nw", "lw", "kw", "sp", "split", "kp", "capture", "status", "env", "info", "swarm", "db", "plugin":
		return true
	}
	return false
}
