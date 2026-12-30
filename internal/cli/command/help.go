package command

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/ybz21/Roami/internal/cli/command/paths"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
	skillcli "github.com/ybz21/Roami/internal/cli/skill"
	"github.com/ybz21/Roami/internal/cli/speech"
	"github.com/ybz21/Roami/internal/cli/webapi"
)

func (d Dispatcher) groupHelp(name string) clihelp.Page {
	page := clihelp.GroupPage(name)
	if name == "" {
		page.Command += " " + d.displayVersion()
	}
	return page
}

// Help paths contain only command words, never positional values or flag payloads.
func (d Dispatcher) ShowHelp(args []string) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	path := slices.Clone(args)
	requested := false
	if path[0] == "help" || path[0] == "commands" {
		path = path[1:]
		requested = true
	} else if clihelp.IsHelp(path[len(path)-1]) {
		path = path[:len(path)-1]
		requested = true
	}
	if len(path) > 1 && path[len(path)-2] == "help" {
		path = append(path[:len(path)-2], path[len(path)-1])
		requested = true
	}
	name := strings.Join(path, " ")
	if name == "cron list" || name == "cron remove" {
		aliases := map[string]string{"list": "ls", "remove": "rm"}
		path[1] = aliases[path[1]]
		name = strings.Join(path, " ")
	}
	if name == "chrome shot" {
		name = "chrome screenshot"
		path = []string{"chrome", "screenshot"}
	}
	if name == "plugin list" {
		name = "plugin ls"
		path = []string{"plugin", "ls"}
	}
	if name == "skill list" {
		name = "skill ls"
		path = []string{"skill", "ls"}
	}
	if name == "session" || strings.HasPrefix(name, "session ") || name == "swarm" || strings.HasPrefix(name, "swarm ") || name == "okr" || strings.HasPrefix(name, "okr ") || name == "world" || strings.HasPrefix(name, "world ") || name == "adb" || strings.HasPrefix(name, "adb ") {
		return false, 0
	}
	if clihelp.IsGroup(name) && (requested || len(args) > 0 && name != "") {
		_ = d.groupHelp(name).Render(os.Stdout)
		return true, 0
	}
	if !requested {
		return false, 0
	}
	if name == "server" {
		clihelp.PrintServerHelp()
		return true, 0
	}
	if !clihelp.HasGuide(name) {
		for _, registered := range paths.Managed() {
			if len(path) <= len(registered) && slices.Equal(path, registered[:len(path)]) {
				return false, 0
			}
		}
		if len(path) > 0 && clihelp.IsGroup(path[0]) {
			fmt.Fprintf(os.Stderr, "未知命令 %q；使用 roami %s --help 查看命令\n", name, path[0])
			return true, 2
		}
		return false, 0
	}
	code := 0
	switch path[0] {
	case "project", "auth":
		code = webapi.Run(path[0], append(path[1:], "--help"))
	case "agent":
		if slices.Contains([]string{"agent installed-status", "agent prepare-upgrade", "agent resume-upgrade"}, name) {
			_ = clihelp.GuidePage(name).Render(os.Stdout)
		} else {
			code = d.Build.Run(append(path[1:], "--help"))
		}
	case "db":
		code = d.runDatabase(append(path[1:], "--help"))
	case "speech":
		code = speech.Run(append(path[1:], "--help"))
	case "skill":
		code = skillcli.Run(append(path[1:], "--help"))
	default:
		_ = clihelp.TerminalCommandPage(name).Render(os.Stdout)
	}
	return true, code
}
