// Package revive 把「休眠」会话变回活会话。
//
// 机器重启带走 tmux server，但带不走台账：目录、展示名、agent 对话 id 一直都在。
// 所以会话的「在」和「活」是两件事——「在」由台账说了算，「活」由 tmux 说了算。
// 恢复不需要一个时机（开机自启、批量任务、一个要人点的按钮），只需要在
// **用户真的要用它的那一刻**把壳建出来：点开哪个，哪个才起来。
//
// 于是开机的内存成本是 0，而 17 个会话看起来一个都没少。
// 见 docs/design/reliability/session-restore.html。
package revive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/cli/spawn"
	"github.com/ybz21/Roami/internal/sessionstore"
	"github.com/ybz21/Roami/internal/tmuxruntime"
)

// Result 一次恢复的结果。Session 是**新**会话名（新 id），From 是它重开自哪一行。
type Result struct {
	Session string `json:"session"`
	Label   string `json:"label,omitempty"`
	Dir     string `json:"dir,omitempty"`
	From    string `json:"restored_from,omitempty"`
	// Resumed 是接回的 agent 对话 id（空 = 只开了壳）。
	Resumed string `json:"resumed_agent,omitempty"`
	// Reused 表示这一次没有新建：并发的另一个客户端已经把它恢复了，这里直接复用。
	Reused bool `json:"reused,omitempty"`
}

// ReviveDormant only automatically recovers sessions lost to a host restart.
func ReviveDormant(rt runtime.Runtime, meta *sessmeta.Store, name string) (Result, error) {
	return revive(rt, meta, name, true)
}

// Revive explicitly reopens a historical session, including sessions the user closed.
func Revive(rt runtime.Runtime, meta *sessmeta.Store, name string) (Result, error) {
	return revive(rt, meta, name, false)
}

func revive(rt runtime.Runtime, meta *sessmeta.Store, name string, automatic bool) (Result, error) {
	ctx := rt.Context
	if ctx == nil {
		ctx = context.Background()
	}
	releaseMaintenance, err := meta.LockRecovery(ctx)
	if err != nil {
		return Result{}, err
	}
	defer releaseMaintenance()
	releaseRevival, err := rt.RevivalLease(name)
	if err != nil {
		return Result{}, err
	}
	defer releaseRevival()

	row, err := meta.Lookup(name)
	if errors.Is(err, sql.ErrNoRows) {
		return Result{}, fmt.Errorf("台账里没有会话 %s", name)
	}
	if err != nil {
		return Result{}, err
	}
	if row.Status != "dead" {
		return Result{}, fmt.Errorf("会话 %s 还活着，不需要重开", name)
	}
	if automatic && row.DiedReason != "host-restart" {
		return Result{}, fmt.Errorf("会话 %s 不是可自动恢复的休眠会话", name)
	}
	successor, err := meta.RestoredAs(name)
	if err != nil {
		return Result{}, err
	}
	if successor != "" {
		rows, err := rt.ObserveSessionRows()
		if err != nil {
			return Result{}, err
		}
		for _, live := range rows {
			if live.Name == successor {
				r, err := meta.Lookup(successor)
				if err != nil {
					return Result{}, err
				}
				return Result{Session: successor, Label: r.DisplayLabel(), Dir: r.Dir(), From: name, Reused: true}, nil
			}
		}
		if automatic {
			return Result{}, fmt.Errorf("会话 %s 已恢复为 %s，请打开恢复后的会话", name, successor)
		}
	}
	dir := row.RecoveryDir()
	if dir == "" {
		return Result{}, fmt.Errorf("会话 %s 的目录不可用：%s", name, row.Dir())
	}

	// 名字**一定要带过去**，而且要落库。
	//
	// 从前这里是 `if row.Label != ""` 才设：没显式改过名的会话（本机 17 个里有 11 个）
	// 于是恢复出来是一串裸 id——而它在休眠列表里明明显示着目录名。同一个会话，
	// 恢复前后两个名字，因为那个名字是显示时现算的、从没进过库。
	// DisplayLabel 的兜底结果也写进新台账。
	label := row.DisplayLabel()
	started := rt.Now()
	sess, err := rt.CreateSession(runtime.CreateOpts{Label: label, Dir: dir, FreshName: true})
	if err != nil {
		return Result{}, err
	}
	if err := meta.RecordRevival(row, sess, dir, label, started); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		rt.Context = cleanup
		return Result{}, errors.Join(err, rt.Tmux("kill-session", "-t", "="+sess))
	}
	_ = rt.Tmux("pipe-pane", "-t", "="+sess+":", "-o", "cat >> '"+rt.LogFile(sess)+"'")

	res := Result{Session: sess, Label: label, Dir: dir, From: name}
	if cmd, uuid := resumeCommand(row); cmd != "" {
		// 对话文件自己记的目录和重开的目录对不上：这段对话不是这个目录里的，不接——
		// 接了就是拿别处的记忆冒充这里的。壳照开，人要接可以自己 claude --resume
		if cd := agent.ConversationDirFor(row.AgentKind, uuid); cd != "" && cd != dir {
			return res, nil
		}
		// 只把命令**填在命令行上**，不替人回车：接不接、什么时候接由人定——
		// 一次点开十几个会话同时 resume 会把机器卡住，而且有的只是想看看目录
		_ = meta.SetAgentSession(sess, uuid)
		if row.AgentKind == "codex" || row.AgentKind == "claude" {
			config := spawn.DefaultAgentConfig(dir)
			config.Kind, config.Interactive = row.AgentKind, true
			config.SessionUUID, config.Permission = "", ""
			if prepared, err := config.PrepareInteractive(rt); err == nil {
				cmd = prepared.ResumeInteractive(uuid)
			}
		}
		if err := rt.PasteInput("="+sess+":", cmd); err != nil {
			return res, err
		}
		res.Resumed = uuid
	}
	return res, nil
}

// resumeCommand 给出「接回原对话」要在 shell 里敲的命令（没有就返回空串）。
//
// 每一型 agent 自己说自己怎么接回（internal/agent）。从前这里硬编着
// `claude --resume`，codex 直接跳过——而 codex 早就支持 `codex resume <id>` 了，
// 那句「codex 没有对应参数」在写下时是对的，之后没人回头改。
// 现在新增一型只要实现 agent.Agent 并 Register，这条路自动认得它。
func resumeCommand(row sessmeta.Row) (cmd, uuid string) {
	if row.AgentUUID == "" {
		return "", ""
	}
	kind := row.AgentKind
	if kind == "" {
		// 老数据没记类型。**不猜**：猜错就是拿这一型的 id 去喂另一型，
		// 敲出一条跑得起来但接错对话的命令，比不敲更糟。
		return "", ""
	}
	if c := agent.ResumeCommandFor(kind, row.AgentUUID); c != "" {
		return c, row.AgentUUID
	}
	return "", ""
}
