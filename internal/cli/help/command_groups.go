package help

import (
	"os"
	"slices"
	"strings"

	"github.com/ybz21/Roami/internal/cli/command/paths"
)

var helpGroups = map[string]string{
	"":        "会话、项目与智能体的统一命令入口",
	"project": "管理项目目录与项目信息", "project okr": "管理项目目标、记录与复盘",
	"auth": "管理服务登录", "db": "查看、迁移与备份数据库", "db prune": "清理已过期的台账记录",
	"model": "查询本机网关模型与能力",
	"agent": "管理智能体、对话与任务", "agent capability": "发现与调用已安装能力",
	"agent capability market": "搜索、预览与安装能力", "agent reminder": "管理提醒",
	"agent notification-preferences": "管理通知偏好", "agent control": "管理任务资源输入",
	"agent execution": "查看与管理执行器任务", "agent gateway": "管理模型网关配置与用量",
	"agent mcp": "管理独立 MCP 服务", "speech": "使用节点语音服务",
	"chrome": "操作浏览器标签页与页面", "chrome record": "录制浏览器画面",
	"plugin": "管理插件", "connector": "跨源查询、同步与汇总连接器数据（飞书/钉钉/邮箱等）", "cron": "管理全局定时任务", "skill": "查看与安装内置 Skill 到各家 Agent",
	"okr": "读写项目 OKR 目标与数据看板指标", "okr metric": "读取与记录 OKR 数据看板指标",
	"world": "操作 Roami World 3D 城市（查看状态、地图、建筑目录、建造、铺路与蓝图提案）",
}

func GroupPage(name string) Page {
	command := strings.TrimSpace("roami " + name)
	p := Page{Command: command, Summary: helpGroups[name], Usage: []string{command + " <命令> [参数]", command + " <命令> -h"}, More: command + " <命令> --help"}
	prefix := ""
	if name != "" {
		prefix = name + " "
	}
	var rows []Entry
	for path, guide := range commandGuides {
		if rest, ok := strings.CutPrefix(path, prefix); ok && !strings.Contains(rest, " ") {
			rows = append(rows, Entry{Name: rest, Description: guide.summary})
		}
	}
	for path, summary := range helpGroups {
		if rest, ok := strings.CutPrefix(path, prefix); ok && rest != "" && !strings.Contains(rest, " ") {
			rows = append(rows, Entry{Name: rest, Description: summary})
		}
	}
	if name == "" {
		rows = append(rows, Entry{Name: "session", Description: "管理会话、终端与环境"}, Entry{Name: "swarm", Description: "团队协作、群聊与看板"}, Entry{Name: "adb", Description: "Android 设备操作（透传系统 ADB）"}, Entry{Name: "server", Description: "启动 Web 服务"}, Entry{Name: "help", Description: "查看命令帮助"})
		p.Sections = append(p.Sections, Section{Title: "全局路径选项（放在命令之前）", Entries: []Entry{{Name: "--home PATH", Description: "实例目录"}, {Name: "--data-dir PATH", Description: "数据目录"}, {Name: "--database-dir PATH", Description: "数据库目录"}, {Name: "--backup-dir PATH", Description: "备份目录"}, {Name: "--config PATH", Description: "配置文件"}}})
		p.Examples = []Entry{{Name: "roami project ls"}, {Name: "roami session ls --tree"}, {Name: "roami session fork -h"}}
	} else {
		for _, example := range []string{"project ls", "auth login", "db status", "agent status", "agent capability list", "agent reminder ls", "agent notification-preferences get", "agent control ls", "agent trace", "speech transcribe", "chrome tabs", "plugin ls", "skill install"} {
			if strings.HasPrefix(example, prefix) && commandGuides[example].example != "" {
				p.Examples = []Entry{{Name: commandGuides[example].example}}
				break
			}
		}
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
	}
	for _, path := range paths.Managed() {
		full := strings.Join(path, " ")
		rest, ok := strings.CutPrefix(full, prefix)
		if !ok || rest == "" {
			continue
		}
		child, _, _ := strings.Cut(rest, " ")
		if !seen[child] {
			rows = append(rows, Entry{Name: child, Description: "使用 Agent 上下文的已注册能力"})
			seen[child] = true
		}
	}
	slices.SortFunc(rows, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	if len(p.Examples) == 0 && len(rows) > 0 {
		p.Examples = []Entry{{Name: command + " " + rows[0].Name + " -h", Description: "查看该命令的参数与示例"}}
	}

	p.Sections = append([]Section{{Title: "命令", Entries: rows}}, p.Sections...)
	return p
}

func IsGroup(name string) bool {
	_, ok := helpGroups[name]
	return ok
}

func HasGuide(name string) bool {
	_, ok := commandGuides[name]
	return ok
}

func IndexedNames() []string {
	names := make([]string, 0, len(helpGroups)+len(commandGuides))
	for name := range helpGroups {
		names = append(names, name)
	}
	for name := range commandGuides {
		names = append(names, name)
	}
	return names
}

func PrintServerHelp() {
	_ = (Page{Command: "roami server", Summary: "启动 Web 服务", Usage: []string{"roami server [选项]"}, Sections: []Section{{Title: "参数", Entries: []Entry{
		{Name: "-config PATH", Description: "配置文件"}, {Name: "-addr HOST:PORT", Description: "监听地址"}, {Name: "-web PATH", Description: "前端构建目录"}, {Name: "-allow-no-web", Description: "允许无前端仅启 API"}, {Name: "-tls", Description: "启用 HTTPS"}, {Name: "-tls-cert PATH", Description: "TLS 证书"}, {Name: "-tls-key PATH", Description: "TLS 私钥"},
	}}}, Examples: []Entry{{Name: "roami server -addr 127.0.0.1:13579"}}, More: "roami --help"}).Render(os.Stdout)
}
