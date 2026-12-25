package plugincmd

import (
	"fmt"
	"sort"
	"strings"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/plugin"
	runtime "github.com/ybz21/Roami/internal/runtime"
)

// Shortcut describes a registered plugin command group.
type Shortcut struct {
	ID          string // roam.im-bridge
	Name        string // im-bridge
	Enabled     bool
	Commands    []string          // im-bridge.send …
	CommandDesc map[string]string // shortCmd -> description
	Summary     string
}

// ResolveShortcut matches an exact ID or name, then a unique name prefix.
func ResolveShortcut(plugins []Shortcut, word string) (*Shortcut, error) {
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

// RunArgs qualifies the command with the plugin ID.
func (p Shortcut) RunArgs(cmd string, rest []string) []string {
	return append([]string{"plugin", "run", p.ID + ":" + cmd}, rest...)
}

// shortCmd 把 contributes 里的 "cron.list" 剥成 "list"。
func shortCmd(id string) string {
	if _, after, ok := strings.Cut(id, "."); ok {
		return after
	}
	return id
}

func DiscoverShortcuts() ([]Shortcut, error) {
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
	list := make([]Shortcut, 0, len(entries))
	for _, r := range entries {
		p := Shortcut{
			ID:          r.Manifest.ID,
			Name:        r.Manifest.Name,
			Enabled:     r.Enabled,
			CommandDesc: map[string]string{},
			Summary:     r.Manifest.Description.Get("zh-CN"),
		}
		for _, c := range r.Manifest.Contributes.Commands {
			sc := shortCmd(c.ID)
			p.Commands = append(p.Commands, sc)
			desc := c.Description.Get("zh-CN")
			if desc == "" {
				desc = c.Title.Get("zh-CN")
			}
			p.CommandDesc[sc] = desc
		}
		list = append(list, p)
	}
	return list, nil
}

func (p Shortcut) HelpPage() clihelp.Page {
	var rows []clihelp.Entry
	for _, command := range p.Commands {
		rows = append(rows, clihelp.Entry{Name: command, Description: p.CommandDesc[command]})
	}
	return clihelp.Page{Command: "roami " + p.Name, Summary: firstLine(p.Summary), Usage: []string{"roami " + p.Name + " <命令> [参数]"}, Sections: []clihelp.Section{{Title: "命令", Entries: rows}}, More: "roami plugin info " + p.ID}
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\n;"); i > 0 {
		return s[:i]
	}
	return s
}
