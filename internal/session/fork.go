// subSession 原语：fork / children / parent / ls --tree。
// 设计见 docs/design/web/07-worktree.md §2.1/§2.2 —— tmux 会话保持平坦，
// parent 只是 meta.db sessions 表上的字段（PPID），树是投影。
// ttmux 不理解 worktree：--dir 永远只是普通工作目录。
package session

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/sessionstore"
	"github.com/ybz21/Roami/internal/terminalui"
	"github.com/ybz21/Roami/internal/tmuxruntime"
)

// CurrentSession 返回当前所处 tmux 会话名（不在 tmux 里返回空）。
func CurrentSession(rt runtime.Runtime) string {
	if os.Getenv("TMUX") == "" {
		return ""
	}
	out, err := rt.TmuxOutput("display-message", "-p", "#S")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// PaneCwd 返回会话活动 pane 的 cwd。
// 注意 display-message 对 "=name" 精确目标会静默输出空串，须走 list-panes。
func PaneCwd(rt runtime.Runtime, sess string) string {
	out, err := rt.TmuxOutput("list-panes", "-t", "="+sess, "-F", "#{pane_active}\t#{pane_current_path}")
	if err != nil {
		return ""
	}
	first := ""
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		active, cwd, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if first == "" {
			first = cwd
		}
		if active == "1" {
			return cwd
		}
	}
	return first
}

// Children 输出直接子会话（--json 为数组）。
func Children(rt runtime.Runtime, meta *sessmeta.Store, args []string, w io.Writer) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: roami session children <session> [--json]")
	}
	meta.Reconcile(aliveSet(rt))
	kids := meta.Children(rt.Resolve(args[0]))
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
func ParentCmd(rt runtime.Runtime, meta *sessmeta.Store, args []string, w io.Writer) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: roami session parent set <child> <parent> | clear <child> | get <child>")
	}
	op, child := args[0], rt.Resolve(args[1])
	switch op {
	case "set":
		if len(args) < 3 {
			return fmt.Errorf("usage: roami session parent set <child> <parent>")
		}
		parent := rt.Resolve(args[2])
		if !rt.HasSession(parent) {
			return fmt.Errorf("parent session not found: %s", parent)
		}
		if !rt.HasSession(child) {
			return fmt.Errorf("session not found: %s", child)
		}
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
	Name string `json:"name"`
	// Label 展示名（@roam_name）；ID 会话 id（会话名本身，老会话现算派生）；
	// TmuxID 是原始 $142（内部键：meta.db 主键、session-homes 的键）。
	Label          string      `json:"label,omitempty"`
	ID             string      `json:"id,omitempty"`
	TmuxID         string      `json:"tmux_id,omitempty"`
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
	// 与 sessionInfo 同义：live | dormant，以及休眠会话点开后能不能接回对话。
	State     string `json:"state,omitempty"`
	Agent     string `json:"agent,omitempty"`
	Resumable bool   `json:"resumable,omitempty"`
	Repo      string `json:"repo,omitempty"`
	// Mem 会话此刻吃了多少。**会话列表走的就是这条树接口**，漏了这一列，
	// 内存条在最该出现的地方永远画不出来。
	Mem *memInfo `json:"mem,omitempty"`
}

// TreeJSON outputs the parent hierarchy with pane working directories.
func TreeJSON(rt runtime.Runtime, meta *sessmeta.Store, exclude map[string]bool, w io.Writer) error {
	return WriteSessionTree(collectTreeSessions(rt, meta, exclude), true, w)
}

// Tree renders the parent hierarchy.
func Tree(rt runtime.Runtime, meta *sessmeta.Store, exclude map[string]bool, w io.Writer) error {
	return WriteSessionTree(collectTreeSessions(rt, meta, exclude), false, w)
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

func collectTreeSessions(rt runtime.Runtime, meta *sessmeta.Store, exclude map[string]bool) []Session {
	sessions := Collect(rt, meta, exclude)
	panes, err := rt.TmuxOutput("list-panes", "-a", "-F", "#{session_name}\t#{pane_active}\t#{pane_current_path}")
	if err != nil {
		return sessions
	}
	cwds := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(panes), "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) == 3 && (cwds[parts[0]] == "" || parts[1] == "1") {
			cwds[parts[0]] = parts[2]
		}
	}
	for i := range sessions {
		if cwd := cwds[sessions[i].Name]; cwd != "" && sessions[i].State != "dormant" {
			sessions[i].Dir = cwd
		}
	}
	return sessions
}

func projectSessionTree(sessions []Session) []*treeNode {
	nodes := make(map[string]*treeNode, len(sessions))
	for _, s := range sessions {
		nodes[s.Name] = &treeNode{
			Name: s.Name, Label: s.Label, ID: s.ID, TmuxID: s.TmuxID, Backend: s.Backend, HostInstanceID: s.HostInstanceID,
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

// KillTree 处理 `roami session kill <名> [--cascade] [--yes]`：默认孤儿收养，--cascade 级联。
// 只动 session 与 meta，不删任何目录（设计 §2.1）。
func KillTree(rt runtime.Runtime, meta *sessmeta.Store, exclude map[string]bool, args []string, w io.Writer) error {
	cascade, yes := false, false
	var pos []string
	for _, a := range args {
		switch a {
		case "--cascade":
			cascade = true
		case "--yes", "-y":
			yes = true
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: roami session kill <session> [--cascade] [--yes]")
	}
	row, err := rt.ResolveStrict(pos[0])
	if err != nil {
		return err
	}
	target := row.Name
	if !rt.HasSession(target) {
		ui.Err(w, "会话 %s 不存在", ui.Bold(target))
		return fmt.Errorf("session not found: %s", target)
	}
	victims := []string{target}
	if cascade {
		meta.Reconcile(aliveSet(rt))
		victims = append(victims, descendants(meta, target)...)
	}
	shown := Display(rt, target)
	if !yes {
		label := ui.Bold(shown)
		if len(victims) > 1 {
			label = fmt.Sprintf("%s 及其 %d 个子会话", ui.Bold(shown), len(victims)-1)
		}
		if !ui.Confirm("确定关闭会话 " + label + "?") {
			ui.Info(w, "已取消")
			return nil
		}
	}
	// 自底向上杀，避免中途失败留下半棵树没了 parent 记录
	for i := len(victims) - 1; i >= 0; i-- {
		v := victims[i]
		if rt.HasSession(v) {
			for _, pid := range rt.PanePIDs(v) {
				if frozen, err := memguard.FreezeState(pid); err == nil && frozen {
					if err := rt.SetPaused(v, false, ""); err != nil {
						return err
					}
					break
				}
			}
			if err := rt.Tmux("kill-session", "-t", "="+v); err != nil {
				return err
			}
		}
		_ = meta.OnKill(v) // 非级联时：OnKill 内部把直接孩子 parent 置 NULL = 孤儿收养
	}
	if len(victims) > 1 {
		ui.Ok(w, "会话 %s 及 %d 个子会话已关闭", ui.Bold(shown), len(victims)-1)
	} else {
		ui.Ok(w, "会话 %s 已关闭", ui.Bold(shown))
	}
	return nil
}

func descendants(meta *sessmeta.Store, root string) []string {
	var out []string
	queue := meta.Children(root)
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		out = append(out, n)
		queue = append(queue, meta.Children(n)...)
	}
	return out
}

func aliveSet(rt runtime.Runtime) map[string]bool {
	set := map[string]bool{}
	for _, s := range rt.Sessions() {
		set[s] = true
	}
	return set
}

func has(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}
