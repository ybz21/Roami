package spawn

import (
	"os/exec"
	"strings"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal/tmux"
)

// RecordAgentSession 把这次启动的归属目录、仓库根与 agent 对话 id 落进台账。
// 都是「现在不记，以后就永远算不出来」的东西：worktree 会被删、
// transcript 会被同目录的别的会话盖过去。
func RecordAgentSession(rt runtime.Runtime, sess string, ac AgentConfig) {
	if sess == "" {
		return
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	_ = meta.SetHome(sess, ac.Workdir, repoRootOf(ac.Workdir))
	// 记下是哪种 agent：会话被机器重启带走后，恢复时靠它决定敲哪一型的命令。
	// 不记的话这一列永远是空，「按类型分派」就是一段永远走不到的代码。
	_ = meta.SetAgentKind(sess, ac.Kind)
	// 对话 id 由**这一型自己**说怎么来：能在启动时指定的（claude 的 --session-id）
	// 直接记我们指定的那个；Codex / OpenCode 等可信生命周期回报，不用同目录旧记录猜新会话。
	if a := agent.Get(ac.Kind); a != nil {
		if a.PinsConversationID() {
			_ = meta.SetAgentSession(sess, ac.SessionUUID)
		} else if got := observedConversationID(a, ac.Workdir); got != "" {
			_ = meta.SetAgentSession(sess, got)
		}
	}
}

// repoRootOf 求目录所属的 git 主仓库根（worktree 归位到主仓库）。
func repoRootOf(dir string) string {
	if dir == "" {
		return ""
	}
	out, err := exec.Command("git", "-C", dir, "rev-parse",
		"--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(string(out)), "/"), "/.git")
}

func observedConversationID(provider agent.Agent, directory string) string {
	if provider.Kind() == "codex" || provider.Kind() == "opencode" {
		return ""
	}
	return provider.DetectConversationID(directory)
}
