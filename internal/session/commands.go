package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/session/review"
	"github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal/tmux"
	"github.com/ybz21/Roami/internal/terminal/ui"
)

// List renders the human-readable session table (mirrors _pretty_sessions),
// hiding swarm-owned sessions via exclude.
//
// 会话集合来自 Collect —— 与 `ls --json` / `ls --tree` 同一个出处，所以
// **休眠会话（机器重启带走的）在命令行这边也看得见**，attach 一下就回来。
func List(rt runtime.Runtime, meta *sessmeta.Store, exclude map[string]bool, w io.Writer) error {
	return WriteSessionList(Collect(meta, exclude), false, w)
}

func WriteSessionList(sessions []Session, asJSON bool, w io.Writer) error {
	if asJSON {
		return json.NewEncoder(w).Encode(sessions)
	}
	p := ui.P()
	fmt.Fprintln(w)
	live, dormant := 0, 0
	for _, s := range sessions {
		ts := s.Created
		created, _ := strconv.ParseInt(s.Created, 10, 64)
		if created > 0 {
			ts = time.Unix(created, 0).Format("01-02 15:04")
		}
		label := ui.Bold(s.Label)
		if s.ID != "" && s.ID != s.Label {
			label += p.Dim + "(" + s.ID + ")" + p.Reset
		}
		if s.State == "dormant" {
			hint := "休眠 · attach 即恢复"
			if s.Resumable {
				hint = "休眠 · 可接回对话"
			}
			fmt.Fprintf(w, "   %s %s  %s%s  [%s]%s\n", ui.IconSessionDormant, label, p.Dim, ts, hint, p.Reset)
			dormant++
			continue
		}
		att := ui.Dim("[空闲]")
		if s.State == "exited" {
			att = ui.Dim("[已退出]")
		} else if s.State == "unknown" {
			att = ui.Dim("[未知]")
		} else if s.Attached > 0 {
			att = p.Green + "[已连接]" + p.Reset
		}
		tag := ""
		if s.Backend == "native" {
			tag = "  " + ui.Dim("[native]")
		}
		fmt.Fprintf(w, "   %s %s  %s%d 个窗口  %s%s  %s%s\n",
			ui.IconSession, label, p.Dim, s.Windows, ts, p.Reset, att, tag)
		live++
	}
	if live == 0 && dormant == 0 {
		ui.Info(w, "没有活跃会话")
		return nil
	}
	fmt.Fprintln(w)
	if dormant > 0 {
		fmt.Fprintf(w, "   %s共 %d 个会话 · %d 个休眠（attach 即恢复）%s\n\n", p.Dim, live, dormant, p.Reset)
	} else {
		fmt.Fprintf(w, "   %s共 %d 个会话%s\n\n", p.Dim, live, p.Reset)
	}
	return nil
}
func PickSession(rt runtime.Runtime, exclude map[string]bool, prompt string, w io.Writer) (string, error) {
	var rows []runtime.SessionRow
	for _, s := range rt.SessionRows() {
		if !exclude[s.Name] {
			rows = append(rows, s)
		}
	}
	if len(rows) == 0 {
		ui.Err(w, "没有活跃会话")
		return "", fmt.Errorf("no sessions")
	}
	if len(rows) == 1 {
		return rows[0].Name, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n   %s:\n\n", ui.Bold(prompt))
	for i, s := range rows {
		fmt.Fprintf(&b, "   %d) %s\n", i+1, s.Display())
	}
	choice, ok := ui.ReadLine(b.String() + "\n   输入编号或名称: ")
	if !ok {
		return "", fmt.Errorf("no tty")
	}
	if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(rows) {
		return rows[n-1].Name, nil
	}
	return rt.Resolve(choice), nil
}

// Attach attaches to a session (mirrors the `a`/attach case).
func Attach(rt runtime.Runtime, meta *sessmeta.Store, exclude map[string]bool, args []string, w io.Writer) error {
	var target string
	if len(args) >= 1 {
		target = rt.Resolve(args[0])
	} else {
		t, err := PickSession(rt, exclude, "附加到会话", w)
		if err != nil {
			return err
		}
		target = t
	}
	if !rt.HasSession(target) {
		return fmt.Errorf("session not found: %s", target)
	}
	ui.Info(w, "附加到 %s", ui.Bold(Display(rt, target)))
	return rt.Tmux("attach-session", "-t", "="+target)
}

// Display 会话的展示口径「名字(id)」，供各命令回显用。
func Display(rt runtime.Runtime, name string) string {
	if row := rt.SessionRow(name); row.Name != "" {
		return row.Display()
	}
	return name
}

// Detach mirrors the `d`/detach case.
func Detach(rt runtime.Runtime, args []string, w io.Writer) error {
	if err := rt.Tmux(append([]string{"detach-client"}, args...)...); err != nil {
		return err
	}
	ui.Ok(w, "已分离")
	return nil
}

// Kill kills one session after confirmation (mirrors the `kill` case).
func Kill(rt runtime.Runtime, exclude map[string]bool, args []string, w io.Writer) error {
	var target string
	if len(args) >= 1 {
		target = rt.Resolve(args[0])
	} else {
		t, err := PickSession(rt, exclude, "关闭会话", w)
		if err != nil {
			return err
		}
		target = t
	}
	if !rt.HasSession(target) {
		ui.Err(w, "会话 %s 不存在", ui.Bold(target))
		return fmt.Errorf("session not found: %s", target)
	}
	shown := Display(rt, target)
	if !ui.Confirm("确定关闭会话 " + ui.Bold(shown) + "?") {
		ui.Info(w, "已取消")
		return nil
	}
	if err := rt.Tmux("kill-session", "-t", "="+target); err != nil {
		return err
	}
	ui.Ok(w, "会话 %s 已关闭", ui.Bold(shown))
	return nil
}

// Rename 改会话的**展示名**（@roam_name）——tmux 会话名是 id，永远不动。
// 于是改名不再牵动任何按名字定位的东西：meta 外键、logs/meta 路径、group 台账、
// 前端标签与 URL 全都不受影响，重名也随便。
func Rename(rt runtime.Runtime, meta *sessmeta.Store, exclude map[string]bool, args []string, w io.Writer) (string, string, error) {
	var target, neu string
	switch {
	case len(args) >= 2:
		target, neu = rt.Resolve(args[0]), strings.Join(args[1:], " ")
	default:
		if len(args) == 1 {
			target = rt.Resolve(args[0])
		} else {
			t, err := PickSession(rt, exclude, "重命名会话", w)
			if err != nil {
				return "", "", err
			}
			target = t
		}
		n, ok := ui.ReadLine("   新名称: ")
		if !ok || n == "" {
			ui.Err(w, "名称不能为空")
			return "", "", fmt.Errorf("empty name")
		}
		neu = n
	}
	if !rt.HasSession(target) {
		ui.Err(w, "会话 %s 不存在", ui.Bold(target))
		return "", "", fmt.Errorf("session not found: %s", target)
	}
	old := rt.SessionLabel(target)
	if err := rt.SetSessionLabel(target, neu); err != nil {
		return "", "", err
	}
	// **名字也要落台账**：@roam_name 是 tmux 会话级选项，会话一死就跟着没了。
	// 只改 tmux 的话，机器重启后这个会话在历史/休眠列表里就退回一串裸 id——
	// 用户明明起过名字，却在最需要认人的时候看不到。
	if meta != nil {
		_ = meta.SetLabel(target, runtime.SanitizeLabel(neu))
	}
	ui.Ok(w, "%s → %s%s", ui.Bold(old), ui.Bold(runtime.SanitizeLabel(neu)), ui.Dim("("+target+")"))
	return target, neu, nil
}

// Send sends a command line to a session (mirrors the top-level `send` case).
func Send(rt runtime.Runtime, exclude map[string]bool, args []string, w io.Writer) error {
	if len(args) < 1 {
		ui.Err(w, "用法: roami session send [会话名] <命令>")
		return fmt.Errorf("usage")
	}
	var target, cmdStr string
	if len(args) == 1 {
		t, err := PickSession(rt, exclude, "发送命令到", w)
		if err != nil {
			return err
		}
		target, cmdStr = t, args[0]
	} else {
		target = rt.Resolve(args[0])
		cmdStr = strings.Join(args[1:], " ")
	}
	ctx := rt.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if handled, err := sessionreview.Open(rt).QueueCLI(ctx, rt, target, cmdStr); handled {
		if err != nil {
			ui.Err(w, "%s", err)
			return err
		}
		ui.Ok(w, "互审消息已排队发送到 %s", ui.Bold(Display(rt, target)))
		return nil
	}
	if !rt.HasSession(target) {
		ui.Err(w, "会话 %s 不存在", ui.Bold(target))
		return fmt.Errorf("session not found: %s", target)
	}
	// 用粘贴缓冲 + 独立回车提交：TUI Agent(Claude/Codex)会把 send-keys 里
	// 尾随的 C-m 当成输入换行而非提交，导致「只打字不发送」。SendPromptSubmit
	// 走 paste-buffer 落文本再单独按回车，对多行 prompt 和 TUI 都可靠。
	// pane 目标的精确匹配要写成 "=名:"（tmux 3.4 对裸 "=名" 报 can't find pane）
	unlock, err := rt.LockSessionMemory(target)
	if err != nil {
		return err
	}
	defer unlock()
	if err := rt.SendPromptSubmit("="+target+":", cmdStr); err != nil {
		return err
	}
	ui.Ok(w, "已发送到 %s: %s", ui.Bold(Display(rt, target)), ui.Dim(cmdStr))
	return nil
}

// Source reloads ~/.tmux.conf (mirrors the `source` case).
func Source(rt runtime.Runtime, w io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path := filepath.Join(home, ".tmux.conf")
	if _, err := os.Stat(path); err != nil {
		ui.Err(w, "未找到 ~/.tmux.conf")
		return fmt.Errorf("no tmux.conf")
	}
	if err := rt.Tmux("source-file", path); err != nil {
		return err
	}
	ui.Ok(w, "配置已重载")
	return nil
}
