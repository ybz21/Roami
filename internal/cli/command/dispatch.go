package command

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	agentexecution "github.com/ybz21/Roami/internal/agent/execution"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	app "github.com/ybz21/Roami/internal/cli"
	"github.com/ybz21/Roami/internal/cli/agent"
	"github.com/ybz21/Roami/internal/cli/chrome"
	"github.com/ybz21/Roami/internal/cli/completion"
	connectorcli "github.com/ybz21/Roami/internal/cli/connector"
	croncli "github.com/ybz21/Roami/internal/cli/cron"
	"github.com/ybz21/Roami/internal/cli/db"
	"github.com/ybz21/Roami/internal/cli/device"
	doctorcli "github.com/ybz21/Roami/internal/cli/doctor"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/cli/model"
	okrcli "github.com/ybz21/Roami/internal/cli/okr"
	plugincmd "github.com/ybz21/Roami/internal/cli/plugin"
	"github.com/ybz21/Roami/internal/cli/session"
	skillcli "github.com/ybz21/Roami/internal/cli/skill"
	"github.com/ybz21/Roami/internal/cli/speech"
	"github.com/ybz21/Roami/internal/cli/swarm"
	"github.com/ybz21/Roami/internal/cli/webapi"
	worldcli "github.com/ybz21/Roami/internal/cli/world"
	runtime "github.com/ybz21/Roami/internal/runtime"
)

type Dispatcher struct {
	Build agent.Build
}

func (d Dispatcher) runSession(args []string) int {
	return session.Run(args, d.runSessionEngine)
}

func (d Dispatcher) runDatabase(args []string) int {
	return db.RunCLI(args, d.displayVersion(), d.runSessionEngine, func(rt runtime.Runtime) db.DormantReceiptOwner {
		return agentexecution.Service{Runtime: rt}
	})
}

func (d Dispatcher) runChrome(args []string) int {
	if handled, code := d.ShowHelp(append([]string{"chrome"}, args...)); handled {
		return code
	}
	return chrome.Run(args)
}

func (d Dispatcher) runSessionEngine(args []string) int {
	if len(args) > 0 && args[0] == "plugin" {
		if handled, code := d.ShowHelp(args); handled {
			return code
		}
	}
	if len(args) > 0 && args[0] == "swarm" {
		if agent.CommandFamilyHelp(args) {
			return 0
		}
		return swarm.RunCLI(args[1:])
	}
	if app.ShowHelp(args, os.Stdout) {
		return 0
	}
	explicitHelp := len(args) > 1 && args[0] == "help"
	if len(args) > 1 && args[0] == "help" {
		args = append(args[1:], "--help")
	}
	if app.ShowHelp(args, os.Stdout) {
		return 0
	}
	if explicitHelp || len(args) == 2 && clihelp.IsHelp(args[1]) && args[0] != "sp" && args[0] != "split" {
		fmt.Fprintln(os.Stderr, "未知会话帮助主题；使用 roami session --help 查看命令")
		return 2
	}
	if len(args) >= 2 && args[0] == "db" && args[1] == "prune" {
		return d.runDatabase(args[1:])
	}
	needsStorage := len(args) == 0 || (args[0] != "help" && args[0] != "--help" && args[0] != "-h" && args[0] != "--version" && args[0] != "-v")
	if needsStorage {
		release, err := instance.Lease()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer release()
	}

	engine := app.New().WithSessionRunner(func(args []string) error {
		if code := d.runSession(args); code != 0 {
			return fmt.Errorf("session command exited with status %d", code)
		}
		return nil
	})
	if err := engine.Run(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// Run returns false when the arguments belong to server startup.
func (d Dispatcher) Run(args []string) (handled bool, code int) {
	base := filepath.Base(os.Args[0])
	if RetiredSessionEntry(base) {
		fmt.Fprintln(os.Stderr, "ttmux entry retired; use roami session <command>")
		return true, 2
	}
	if base == "chrome" {
		return true, d.runChrome(args)
	}
	if len(args) == 0 {
		return false, 0
	}
	if handled, code := d.ShowHelp(args); handled {
		return true, code
	}
	if agent.CommandFamilyHelp(args) {
		return true, 0
	}
	if handled, code := agent.RunBoundCommand(args); handled {
		return true, code
	}
	word, rest := args[0], args[1:]
	switch word {
	case "help", "commands", "-h", "--help":
		if len(rest) > 0 {
			switch rest[0] {
			case "session":
				return true, d.runSession(append([]string{"help"}, rest[1:]...))
			case "swarm":
				return true, swarm.RunCLI(append([]string{"help"}, rest[1:]...))
			case "okr":
				return true, okrcli.Run(append([]string{"help"}, rest[1:]...))
			case "world":
				return true, worldcli.Run(append([]string{"help"}, rest[1:]...))
			case "connector":
				return true, connectorcli.Run(append([]string{"help"}, rest[1:]...))
			case "doctor":
				return true, doctorcli.Run([]string{"help"})
			case "chrome":
				return true, d.runChrome([]string{"help"})
			case "adb":
				return true, device.Run([]string{"help"})
			case "speech":
				return true, speech.Run([]string{"help"})
			case "skill":
				return true, skillcli.Run([]string{"help"})
			case "agent":
				return true, d.Build.Run([]string{"help"})
			case "project", "auth":
				return true, webapi.Run(rest[0], []string{"help"})
			case "db":
				return true, d.runDatabase([]string{"help"})
			case "server":
				fmt.Println("roami server [-config PATH] [-addr HOST:PORT] [-tls] [-tls-cert PATH] [-tls-key PATH] [-web DIR] [-allow-no-web]")
				return true, 0
			}
		}
		_ = d.groupHelp("").Render(os.Stdout)
		return true, 0
	case "version", "--version", "-v":
		fmt.Println("roami " + d.displayVersion())
		return true, 0
	case "session":
		return true, d.runSession(rest)
	case "swarm":
		return true, swarm.RunCLI(rest)
	case "okr":
		return true, okrcli.Run(rest)
	case "world":
		return true, worldcli.Run(rest)
	case "connector":
		return true, connectorcli.Run(rest)
	case "doctor":
		return true, doctorcli.Run(rest)
	case "ttmux":
		fmt.Fprintln(os.Stderr, "ttmux entry retired; use roami session <command>")
		return true, 2
	case "model":
		return true, model.Run(rest)
	case "agent":
		return true, d.Build.Run(rest)
	case agentstartup.CommandName:
		return true, agentstartup.RunAntigravity(rest)
	case agentstartup.CLICommandName:
		return true, agentstartup.RunCLIStart(rest)
	case "db":
		return true, d.runDatabase(rest)
	case "__terminal-log":
		return true, session.RunTerminalLog(rest)
	case "plugin", "__autoconfirm", "_plugin-host":
		return true, d.runSession(args)
	case "cron":
		return true, croncli.Run(rest)
	case "chrome":
		return true, d.runChrome(rest)
	case "adb":
		return true, device.Run(rest)
	case "speech":
		return true, speech.Run(rest)
	case "skill":
		return true, skillcli.Run(rest)
	case "completion":
		fmt.Print(completion.Script)
		return true, 0
	case "project", "auth":
		return true, webapi.Run(word, rest)
	}
	if strings.HasPrefix(word, "-") {
		return false, 0
	}
	if legacySessionCommand(word) {
		return true, d.runSession(args)
	}
	plugins, err := plugincmd.DiscoverShortcuts()
	if err != nil {
		fmt.Fprintln(os.Stderr, "插件发现失败:", err)
		return true, 1
	}
	p, err := plugincmd.ResolveShortcut(plugins, word)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, 2
	}
	if p == nil {
		fmt.Fprintf(os.Stderr, "未知命令 %q；使用 roami help 查看命令\n", word)
		return true, 2
	}
	if len(rest) == 0 || clihelp.IsHelp(rest[0]) {
		_ = p.HelpPage().Render(os.Stdout)
		return true, 0
	}
	if !p.Enabled {
		fmt.Fprintf(os.Stderr, "插件 %s 已停用；使用 roami plugin enable %s\n", p.Name, p.ID)
		return true, 2
	}
	return true, d.runSession(p.RunArgs(rest[0], rest[1:]))
}

func legacySessionCommand(word string) bool {
	switch word {
	case "ls", "new", "fork", "children", "parent", "a", "attach", "d", "detach", "kill", "rename", "pause", "resume", "reclaim", "compact", "memory-status", "memory-setup-script", "resolve", "send", "keys", "nw", "lw", "kw", "sp", "split", "kp", "capture", "status", "env", "info":
		return true
	}
	return false
}

// displayVersion 保留发布标签，兼容无前缀的本地版本。
func (d Dispatcher) displayVersion() string {
	if strings.HasPrefix(d.Build.Version, "v") || strings.HasPrefix(d.Build.Version, "dev-") {
		return d.Build.Version
	}
	return "v" + d.Build.Version
}

func RetiredSessionEntry(base string) bool {
	return base == "ttmux" || strings.HasPrefix(base, "ttmux-") && base != "ttmux-web"
}
