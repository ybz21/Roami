package main

import (
	"fmt"
	"github.com/ybz21/Roami/internal/agent/startup"
	"github.com/ybz21/Roami/internal/cli"
	"github.com/ybz21/Roami/internal/cli/completion"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
	swarmcommand "github.com/ybz21/Roami/internal/cli/swarm"
	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/internal/remote/browser/automation"
	"github.com/ybz21/Roami/internal/terminal/tmux"
	ui "github.com/ybz21/Roami/internal/terminal/ui"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// pluginInfo 是 `ttmux plugin ls --json` 里我们用得上的那几项。
type pluginInfo struct {
	ID       string // roam.im-bridge
	Name     string // im-bridge
	Enabled  bool
	Commands []string // im-bridge.send …
	Summary  string
}

// resolveGroup 把用户敲的词认成插件：全名 > 短名 > 唯一前缀。
// 认不出返回空（调用方据此转发给 ttmux）；前缀撞了要报错——
// 猜一个跑出去比说不认识危险得多。
func resolveGroup(plugins []pluginInfo, word string) (*pluginInfo, error) {
	var hits []int
	for i, p := range plugins {
		if p.ID == word || p.Name == word {
			return &plugins[i], nil
		}
		if strings.HasPrefix(p.Name, word) {
			hits = append(hits, i)
		}
	}
	switch len(hits) {
	case 0:
		return nil, nil
	case 1:
		return &plugins[hits[0]], nil
	default:
		names := make([]string, 0, len(hits))
		for _, i := range hits {
			names = append(names, plugins[i].Name)
		}
		sort.Strings(names)
		return nil, fmt.Errorf("%q 对得上好几个插件：%s——写全一点", word, strings.Join(names, " / "))
	}
}

// pluginRunArgs 拼出转发给 ttmux 的参数。命令用 id 限定形式（roam.cron:list），
// 归属由注册表按全 id 精确判定，不会落到短名撞名的另一个插件上。
func pluginRunArgs(p pluginInfo, cmd string, rest []string) []string {
	return append([]string{"plugin", "run", p.ID + ":" + cmd}, rest...)
}

// shortCmd 把 contributes 里的 "cron.list" 剥成 "list"。
func shortCmd(id string) string {
	if _, after, ok := strings.Cut(id, "."); ok {
		return after
	}
	return id
}

func loadPlugins(_ string) []pluginInfo {
	list, _ := discoverPlugins()
	return list
}

func discoverPlugins() ([]pluginInfo, error) {
	store, err := plugin.Open(plugin.NewEnv(runtime.New()))
	if err != nil {
		return nil, err
	}
	defer store.Close()
	if err := plugin.SyncBuiltins(store); err != nil {
		return nil, err
	}
	entries, err := store.List()
	if err != nil {
		return nil, err
	}
	list := make([]pluginInfo, 0, len(entries))
	for _, r := range entries {
		p := pluginInfo{ID: r.Manifest.ID, Name: r.Manifest.Name, Enabled: r.Enabled, Summary: r.Manifest.Description.Get("zh-CN")}
		for _, c := range r.Manifest.Contributes.Commands {
			p.Commands = append(p.Commands, shortCmd(c.ID))
		}
		list = append(list, p)
	}
	return list, nil
}

func runSession(args []string) int {
	for len(args) > 0 && (args[0] == "-q" || args[0] == "--quiet" || args[0] == "--agent") {
		ui.SetAgentMode(true)
		args = args[1:]
	}
	if nativeSessionNewRequested(args) {
		return runNativeSessionNew(args[1:])
	}
	if handled, code := maybeRunNativeSessionCLI(args); handled {
		return code
	}
	return runSessionEngine(args)
}

func runSwarm(args []string) int {
	if swarmcommand.HelpRequested(args) {
		if err := swarmcommand.Run(runtime.Runtime{}, args, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	release, err := instanceLease()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer release()
	if err := swarmcommand.Run(runtime.New(), args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func runSessionEngine(args []string) int {
	if len(args) > 0 && args[0] == "plugin" {
		if handled, code := showCLIHelp(args); handled {
			return code
		}
	}
	if len(args) > 0 && args[0] == "swarm" {
		if commandFamilyHelp(args) {
			return 0
		}
		return runSwarm(args[1:])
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
		return runDatabase(args[1:])
	}
	needsStorage := len(args) == 0 || (args[0] != "help" && args[0] != "--help" && args[0] != "-h" && args[0] != "--version" && args[0] != "-v")
	if needsStorage {
		release, err := instanceLease()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer release()
	}

	engine := app.New().WithSessionRunner(func(args []string) error {
		if code := runSession(args); code != 0 {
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

// runCLI 处理子命令。返回 false 表示「这不是子命令」，main 照旧启动服务。
func runCLI(args []string, _ string) (handled bool, code int) {
	base := filepath.Base(os.Args[0])
	if retiredSessionEntry(base) {
		fmt.Fprintln(os.Stderr, "ttmux entry retired; use roami session <command>")
		return true, 2
	}
	if base == "chrome" {
		return true, runChrome(args)
	}
	if len(args) == 0 {
		return false, 0
	}
	if handled, code := showCLIHelp(args); handled {
		return true, code
	}
	if commandFamilyHelp(args) {
		return true, 0
	}
	if handled, code := runBoundCommand(args); handled {
		return true, code
	}
	word, rest := args[0], args[1:]
	switch word {
	case "help", "commands", "-h", "--help":
		if len(rest) > 0 {
			switch rest[0] {
			case "session":
				return true, runSession(append([]string{"help"}, rest[1:]...))
			case "swarm":
				return true, runSwarm(append([]string{"help"}, rest[1:]...))
			case "chrome":
				return true, runChrome([]string{"help"})
			case "adb":
				return true, runADB([]string{"help"})
			case "speech":
				return true, runSpeech([]string{"help"})
			case "agent":
				return true, runAgent([]string{"help"})
			case "project", "auth":
				return true, runAPICommand(rest[0], []string{"help"})
			case "db":
				return true, runDatabase([]string{"help"})
			case "server":
				fmt.Println("roami server [-config PATH] [-addr HOST:PORT] [-tls] [-tls-cert PATH] [-tls-key PATH] [-web DIR]")
				return true, 0
			}
		}
		printHelp(nil)
		return true, 0
	case "version", "--version", "-v":
		fmt.Println("roami " + displayVersion())
		return true, 0
	case "session":
		return true, runSession(rest)
	case "swarm":
		return true, runSwarm(rest)
	case "ttmux":
		fmt.Fprintln(os.Stderr, "ttmux entry retired; use roami session <command>")
		return true, 2
	case "model":
		return true, runModel(rest)
	case "agent":
		return true, runAgent(rest)
	case agentstartup.CommandName:
		return true, agentstartup.RunAntigravity(rest)
	case "db":
		return true, runDatabase(rest)
	case "__terminal-log":
		return true, runTerminalLog(rest)
	case "plugin", "__autoconfirm", "_plugin-host":
		return true, runSession(args)
	case "chrome":
		return true, runChrome(rest)
	case "adb":
		return true, runADB(rest)
	case "speech":
		return true, runSpeech(rest)
	case "completion":
		fmt.Print(completionScript)
		return true, 0
	case "project", "auth":
		return true, runAPICommand(word, rest)
	}
	if strings.HasPrefix(word, "-") {
		return false, 0
	}
	if legacySessionCommand(word) {
		return true, runSession(args)
	}
	plugins, err := discoverPlugins()
	if err != nil {
		fmt.Fprintln(os.Stderr, "插件发现失败:", err)
		return true, 1
	}
	p, err := resolveGroup(plugins, word)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, 2
	}
	if p == nil {
		fmt.Fprintf(os.Stderr, "未知命令 %q；使用 roami help 查看命令\n", word)
		return true, 2
	}
	if len(rest) == 0 || clihelp.IsHelp(rest[0]) {
		printGroup(*p)
		return true, 0
	}
	if !p.Enabled {
		fmt.Fprintf(os.Stderr, "插件 %s 已停用；使用 roami plugin enable %s\n", p.Name, p.ID)
		return true, 2
	}
	return true, runSession(pluginRunArgs(*p, rest[0], rest[1:]))
}

func legacySessionCommand(word string) bool {
	switch word {
	case "ls", "new", "fork", "children", "parent", "a", "attach", "d", "detach", "kill", "rename", "pause", "resume", "reclaim", "compact", "memory-status", "memory-setup-script", "resolve", "send", "keys", "nw", "lw", "kw", "sp", "split", "kp", "capture", "status", "env", "info":
		return true
	}
	return false
}

func runChrome(args []string) int {
	if handled, code := showCLIHelp(append([]string{"chrome"}, args...)); handled {
		return code
	}
	if len(args) == 2 && args[1] == "--help" {
		args = []string{"--help"}
	}
	if len(args) == 3 && args[0] == "record" && args[2] == "--help" && (args[1] == "start" || args[1] == "stop") {
		args = []string{"--help"}
	}
	if handled, code := managedChrome(args); handled {
		return code
	}
	if err := automation.Run(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if e, ok := err.(*exec.ExitError); ok {
			return e.ExitCode()
		}
		return 1
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println("\n  Managed task forms (require the active Agent tool context):\n    roami chrome observe|screenshot --resource ID\n    roami chrome goto URL --observation ID\n    roami chrome click SELECTOR --observation ID\n    roami chrome fill|type SELECTOR TEXT --observation ID\n    roami chrome press KEY --observation ID\n    roami chrome upload SELECTOR ABSOLUTE_PATH --observation ID")
	}
	return 0
}

const completionScript = completion.Script

func forward(bin string, args []string) int {
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if ok := asExitError(err, &ee); ok {
			return ee.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "调用 %s 失败: %v\n", bin, err)
		return 1
	}
	return 0
}

func printHelp(_ []pluginInfo) { _ = groupHelpPage("").Render(os.Stdout) }

func printGroup(p pluginInfo) {
	var rows []clihelp.Entry
	for _, command := range p.Commands {
		rows = append(rows, clihelp.Entry{Name: command})
	}
	_ = (clihelp.Page{Command: "roami " + p.Name, Summary: firstLine(p.Summary), Usage: []string{"roami " + p.Name + " <命令> [参数]"}, Sections: []clihelp.Section{{Title: "命令", Entries: rows}}, More: "roami plugin info " + p.ID}).Render(os.Stdout)
}

// displayVersion 保证只有一个 v：注入的 tag 本身就带（v0.1.0-rc.2-…），
// 开发构建是裸的 "dev"。
func displayVersion() string {
	if strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\n;"); i > 0 {
		return s[:i]
	}
	return s
}

func retiredSessionEntry(base string) bool {
	return base == "ttmux" || strings.HasPrefix(base, "ttmux-") && base != "ttmux-web"
}
