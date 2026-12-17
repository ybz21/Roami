package conversations

import (
	"path/filepath"
	"strings"
	"sync"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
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
	if dir == "" {
		return ""
	}
	return filepath.Join(claudeTranscriptRoot(), encodeProject(dir))
}

// 进程信息的两个读法也做成变量：测试里没有真进程。
var (
	procArgvOf  = processArgv
	procStartOf = processStart
)

// argvSessionID 命令行里明写的对话 id（--resume <id> / -r <id>）。
func argvSessionID(argv []string) string {
	for i, a := range argv {
		if a == "--" {
			break
		}
		if (a == "--resume" || a == "-r") && i+1 < len(argv) && uuidLike.MatchString(argv[i+1]) {
			return argv[i+1]
		}
	}
	return ""
}

// Reconcile 对一轮扫描结果对账：procs 是每个会话正在跑的 agent 进程，link 把关联落台账。
func (l *Linker) Reconcile(procs map[string]AgentProcess, observe func(string) (sessionbackend.SessionState, bool), link func(sess, uuid, kind string)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	perDir := map[string]int{}
	for _, p := range procs {
		if p.Kind == "claude" && p.Dir != "" {
			perDir[p.Dir]++
		}
	}
	for sess, p := range procs {
		var uuid string
		switch p.Kind {
		case "claude":
			if p.Dir == "" {
				continue
			}
			var provider string
			var managed bool
			if observe != nil {
				if state, ok := observe(sess); ok {
					provider, managed = terminalTranscriptProvider(state, "claude")
				}
			}
			uuid = provider
			if uuid == "" {
				argv := procArgvOf(p.Pid)
				uuid = claudeProcessID(p.Pid, argv)
				if uuid == "" && !managed && perDir[p.Dir] == 1 && (observe == nil || uniqueTranscriptProcess(p, procChildren())) {
					if file := pickTranscript(projectDirFor(p.Dir), argv, procStartOf(p.Pid)); file != "" {
						uuid = strings.TrimSuffix(filepath.Base(file), ".jsonl")
					}
				}
			}
		case "antigravity":
			if observe != nil {
				if state, ok := observe(sess); ok && state.Status == sessionbackend.StatusAlive && state.PID > 0 {
					if binding, ok := ResolvePaneAntigravityConversation("", state.PID, state, true); ok {
						uuid = binding.ID
					}
				}
			}
		case "mcode":
			if observe != nil {
				if state, ok := observe(sess); ok {
					if binding, ok := mcodeConversation(state, p.Pid); ok {
						uuid = binding.Session.ID
					}
				}
			}
		case "codex":
			uuid = codexResumeID(procArgvOf(p.Pid))
		default:
			continue
		}
		key := p.Kind + ":" + uuid
		if uuid == "" || l.linked[sess] == key {
			continue
		}
		l.linked[sess] = key
		link(sess, uuid, p.Kind)
	}
	// 不跑受支持 agent 了（关了 / 退出了 / 会话没了）：忘掉，下次再起从头认
	for sess := range l.linked {
		switch procs[sess].Kind {
		case "claude", "antigravity", "mcode", "codex":
		default:
			delete(l.linked, sess)
		}
	}
}
