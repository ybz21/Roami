package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ybz21/Roami/internal/cli/completion"
	dbcmd "github.com/ybz21/Roami/internal/cli/db"
	envelope "github.com/ybz21/Roami/internal/cli/env"
	"github.com/ybz21/Roami/internal/cli/group"
	"github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/interactive"
	plugincmd "github.com/ybz21/Roami/internal/cli/plugin"
	"github.com/ybz21/Roami/internal/cli/spawn"
	swarmcommand "github.com/ybz21/Roami/internal/cli/swarm"
	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/internal/session"
	"github.com/ybz21/Roami/internal/sessionstore"
	"github.com/ybz21/Roami/internal/terminalui"
	"github.com/ybz21/Roami/internal/tmuxruntime"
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
	a.migrateSessionsToID()
	if len(args) == 0 {
		return a.interactive()
	}
	cmd := args[0]
	rest := args[1:]
	out := a.out
	switch cmd {
	// ── hidden helpers ──
	case "__autoconfirm":
		switch len(rest) {
		case 1:
			spawn.RunAutoconfirm(a.rt, rest[0])
		case 3:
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

	// ── session management (native) ──
	case "ls":
		if has(rest, "--live") {
			if !has(rest, "--json") || has(rest, "--tree") {
				return fmt.Errorf("--live requires --json and cannot be combined with --tree")
			}
			return session.ListLiveJSON(a.rt, a.infrastructureSessions(), out)
		}
		if has(rest, "--tree") {
			if has(rest, "--json") {
				return session.TreeJSON(a.rt, a.meta(), a.infrastructureSessions(), out)
			}
			return session.Tree(a.rt, a.meta(), a.infrastructureSessions(), out)
		}
		if has(rest, "--json") {
			return session.ListJSON(a.rt, a.meta(), a.infrastructureSessions(), out)
		}
		return session.List(a.rt, a.meta(), a.infrastructureSessions(), out)
	case "new", "fork":
		return fmt.Errorf("new sessions require the native terminal host (roami-term)")
	case "children":
		return session.Children(a.rt, a.meta(), rest, out)
	case "parent":
		return session.ParentCmd(a.rt, a.meta(), rest, out)
	case "a", "attach":
		return session.Attach(a.rt, a.meta(), a.infrastructureSessions(), rest, out)
	case "d", "detach":
		return session.Detach(a.rt, rest, out)
	case "kill":
		return session.KillTree(a.rt, a.meta(), a.infrastructureSessions(), rest, out)
	case "rename":
		// 改名 = 改展示名，tmux 会话名(id)不动 → meta 外键/路径全都不用跟着搬。
		// 但名字本身要**同时**写 tmux 的 @roam_name 和台账的 label：
		// 前者随会话生死，后者是会话死后唯一还认得出它的东西。
		_, _, err := session.Rename(a.rt, a.meta(), a.infrastructureSessions(), rest, out)
		return err
	case "processes", "process-stop":
		return session.Processes(a.rt, rest, cmd == "process-stop", out)
	case "pause", "resume":
		return session.Pause(a.rt, rest, cmd == "pause", out)
	case "reclaim", "compact", "memory-status", "memory-setup-script":
		return session.MemoryRecovery(a.rt, rest, cmd, out)
	case "resolve": // 把展示名/id/老名字解析成 tmux 会话名（后端与脚本用）
		return session.Resolve(a.rt, rest, out)
	case "send":
		return session.Send(a.rt, a.infrastructureSessions(), rest, out)
	case "keys":
		return session.Keys(a.rt, rest, out)

	// ── windows / panes (native) ──
	case "window":
		return session.WindowCmd(a.rt, rest, out)
	case "pane":
		return session.PaneCmd(a.rt, rest, out)
	case "nw":
		return session.NewWindow(a.rt, rest, out)
	case "lw":
		return session.ListWindows(a.rt, rest, out)
	case "kw":
		return session.KillWindow(a.rt, rest, out)
	case "sp", "split":
		return session.Split(a.rt, rest, out)
	case "kp":
		return session.KillPane(a.rt, rest, out)

	// ── native helpers ──
	case "capture":
		return session.Capture(a.rt, rest, out)
	case "status":
		return a.runStatus(rest)

	// ── env (native) ──
	case "env":
		return envelope.Run(a.rt, rest, out)
	case "info":
		if has(rest, "--json") {
			return session.InfoJSON(a.rt, version, a.infrastructureSessions(), out)
		}
		return a.rt.Tmux("info")

	// ── swarm (status native, rest delegated) ──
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
		_ = session.List(a.rt, a.meta(), a.infrastructureSessions(), a.out)
		fmt.Fprintln(a.out)
		return group.List(a.rt, nil, a.out)
	}
	if len(args) >= 2 && args[1] == "--json" {
		return group.StatusJSON(a.rt, args[0], a.out)
	}
	return group.Status(a.rt, args[0], a.out)
}

// migrateSessionsToID 一次性把存量会话改名成会话 id（原名转存为展示名），
// 并把各处按会话名记的台账跟着改：任务组文件与 logs/meta 在 runtime 里搬，
// 蜂群（supervisor / members.session）与插件会话表在这里串起来——那两个包
// import 了 runtime，反过来不能，所以汇合点只能在 app 层。
//
// 幂等：做完落一个标记文件，之后每条命令只多一次 os.Stat。tmux 盲态不迁移。
func (a App) migrateSessionsToID() {
	if a.rt.SessionIDMigrationDone() {
		return
	}
	mapping := a.rt.MigrateSessionsToID()
	if len(mapping) == 0 {
		return
	}
	if st, err := plugin.Open(plugin.NewEnv(a.rt)); err == nil {
		st.MigrateSessionNames(mapping)
		st.Close()
	}
}

// Infrastructure sessions remain hidden from ordinary session listings.
func (a App) infrastructureSessions() map[string]bool {
	set := map[string]bool{}
	for _, session := range a.rt.Sessions() {
		if strings.HasPrefix(session, "_ttmux-") {
			set[session] = true
		}
	}
	return set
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
		"window", "pane", "nw", "lw", "kw", "sp", "split", "kp", "capture", "status", "env", "info", "swarm", "db", "plugin":
		return true
	}
	return false
}
