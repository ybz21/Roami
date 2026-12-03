package conversations

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// AgentProcess 一个正在跑 agent 的会话：哪种 agent、进程 cwd、进程 pid。
type AgentProcess struct {
	Kind string
	Dir  string
	Pid  int
}

type Linker struct {
	mu     sync.Mutex
	linked map[string]string // 会话 → 已写进台账的对话 id（进程内缓存，别每轮都 exec CLI）
}

func NewLinker() *Linker { return &Linker{linked: map[string]string{}} }

// projectDirFor 给出某工作目录对应的 Claude Code 对话目录（~/.claude/projects/<cwd 转义>）。变量是留给测试注入的。
var projectDirFor = func(dir string) string {
	home, err := os.UserHomeDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "projects", encodeProject(dir))
}

// 进程信息的两个读法也做成变量：测试里没有真进程。
var (
	procArgvOf  = processArgv
	procStartOf = processStart
)

// argvSessionID 命令行里明写的对话 id（--resume <id> / -r <id>）。
func argvSessionID(argv []string) string {
	for i, a := range argv {
		if (a == "--resume" || a == "-r") && i+1 < len(argv) && uuidLike.MatchString(argv[i+1]) {
			return argv[i+1]
		}
	}
	return ""
}

// Reconcile 对一轮扫描结果对账：procs 是每个会话正在跑的 agent 进程，link 把关联落台账。
func (l *Linker) Reconcile(procs map[string]AgentProcess, link func(sess, uuid, kind string)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// 同一个 cwd 里跑着几个 claude：多于一个时靠文件猜不准，只认命令行里明写的 id
	perDir := map[string]int{}
	for _, p := range procs {
		if p.Kind == "claude" && p.Dir != "" {
			perDir[p.Dir]++
		}
	}
	for sess, p := range procs {
		if p.Kind != "claude" || p.Dir == "" {
			continue
		}
		argv := procArgvOf(p.Pid)
		uuid := argvSessionID(argv)
		if uuid == "" && perDir[p.Dir] == 1 {
			if f := pickTranscript(projectDirFor(p.Dir), argv, procStartOf(p.Pid)); f != "" {
				uuid = strings.TrimSuffix(filepath.Base(f), ".jsonl")
			}
		}
		if uuid == "" || l.linked[sess] == uuid {
			continue
		}
		l.linked[sess] = uuid
		link(sess, uuid, "claude")
	}
	// 不跑 claude 了（关了 / 退出了 / 会话没了）：忘掉，下次再起从头认
	for sess := range l.linked {
		if procs[sess].Kind != "claude" {
			delete(l.linked, sess)
		}
	}
}
