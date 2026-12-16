// subSession 原语：children / parent / ls --tree。
// 会话在终端宿主中保持平坦，parent 只是 meta.db sessions 表上的字段（PPID），树是投影。
package session

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal/ui"
)

// CurrentSession 返回当前所处 Roami 会话 ID（不在会话中返回空）。
func CurrentSession() string {
	return strings.TrimSpace(os.Getenv("ROAMI_SESSION"))
}

// Children 输出直接子会话（--json 为数组）。
func Children(meta *sessmeta.Store, args []string, w io.Writer) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: roami session children <session> [--json]")
	}
	kids := meta.Children(args[0])
	if has(args, "--json") {
		if kids == nil {
			kids = []string{}
		}
		return json.NewEncoder(w).Encode(kids)
	}
	for _, k := range kids {
		fmt.Fprintln(w, k)
	}
	return nil
}

// ParentCmd 处理 `roami session parent set|clear|get <child> [<parent>]`。
func ParentCmd(meta *sessmeta.Store, args []string, w io.Writer) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: roami session parent set <child> <parent> | clear <child> | get <child>")
	}
	op, child := args[0], args[1]
	switch op {
	case "set":
		if len(args) < 3 {
			return fmt.Errorf("usage: roami session parent set <child> <parent>")
		}
		parent := args[2]
		if err := meta.SetParent(child, parent); err != nil {
			return err
		}
		ui.Ok(w, "parent(%s) = %s", ui.Bold(child), ui.Bold(parent))
	case "clear":
		if err := meta.SetParent(child, ""); err != nil {
			return err
		}
		ui.Ok(w, "parent(%s) 已清空", ui.Bold(child))
	case "get":
		fmt.Fprintln(w, meta.Parent(child))
	default:
		return fmt.Errorf("unknown parent op: %s", op)
	}
	return nil
}

type treeNode struct {
	Name           string      `json:"name"`
	Label          string      `json:"label,omitempty"`
	ID             string      `json:"id,omitempty"`
	Backend        string      `json:"backend,omitempty"`
	HostInstanceID string      `json:"hostInstanceId,omitempty"`
	Windows        int         `json:"windows"`
	Created        string      `json:"created"`
	Attached       int         `json:"attached"`
	LastActivity   string      `json:"last_activity"`
	Cwd            string      `json:"cwd,omitempty"`
	Parent         string      `json:"parent,omitempty"`
	CreatedBy      string      `json:"created_by,omitempty"`
	Children       []*treeNode `json:"children,omitempty"`
	State          string      `json:"state,omitempty"`
	Agent          string      `json:"agent,omitempty"`
	Resumable      bool        `json:"resumable,omitempty"`
	Repo           string      `json:"repo,omitempty"`
	Mem            *memInfo    `json:"mem,omitempty"`
}

// TreeJSON outputs the parent hierarchy as JSON.
func TreeJSON(meta *sessmeta.Store, exclude map[string]bool, w io.Writer) error {
	return WriteSessionTree(Collect(meta, exclude), true, w)
}

// Tree renders the parent hierarchy.
func Tree(meta *sessmeta.Store, exclude map[string]bool, w io.Writer) error {
	return WriteSessionTree(Collect(meta, exclude), false, w)
}

func WriteSessionTree(sessions []Session, asJSON bool, w io.Writer) error {
	roots := projectSessionTree(sessions)
	if asJSON {
		return json.NewEncoder(w).Encode(roots)
	}
	var walk func(n *treeNode, prefix string, last bool)
	walk = func(n *treeNode, prefix string, last bool) {
		branch := "├─ "
		next := prefix + "│  "
		if last {
			branch = "└─ "
			next = prefix + "   "
		}
		if prefix == "" {
			branch, next = "", "   "
		}
		label := ui.Bold(n.Label)
		if n.ID != "" && n.ID != n.Label {
			label += ui.Dim("(" + n.ID + ")")
		}
		fmt.Fprintf(w, "%s%s%s  %s\n", prefix, branch, label, ui.Dim(n.Cwd))
		for i, c := range n.Children {
			walk(c, next, i == len(n.Children)-1)
		}
	}
	for _, r := range roots {
		walk(r, "", true)
	}
	return nil
}

func projectSessionTree(sessions []Session) []*treeNode {
	nodes := make(map[string]*treeNode, len(sessions))
	for _, s := range sessions {
		nodes[s.Name] = &treeNode{
			Name: s.Name, Label: s.Label, ID: s.ID, Backend: s.Backend, HostInstanceID: s.HostInstanceID,
			Windows: s.Windows, Created: s.Created, Attached: s.Attached,
			LastActivity: s.LastActivity, State: s.State, Agent: s.Agent,
			Resumable: s.Resumable, Repo: s.Repo, Mem: s.Mem, Cwd: s.Dir,
			CreatedBy: s.CreatedBy,
		}
	}

	roots := make([]*treeNode, 0)
	for _, s := range sessions {
		node, parent := nodes[s.Name], nodes[s.Parent]
		if parent != nil && parent != node {
			node.Parent = s.Parent
			parent.Children = append(parent.Children, node)
		} else {
			roots = append(roots, node)
		}
	}
	for _, node := range nodes {
		sort.Slice(node.Children, func(i, j int) bool { return node.Children[i].Name < node.Children[j].Name })
	}
	return roots
}

func has(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}
