package swarm

import (
	"fmt"
	"strings"
)

const (
	maxIdleTickTaskLines = 8

	// SwarmSkillMarkdown is the standard built-in Swarm collaboration skill reference.
	SwarmSkillMarkdown = `# Roami Swarm 团队协作指南

你在一个 Roami Swarm 团队中与队友协作。环境变量已自动注入你的 ` + "`ROAMI_SWARM_ID`" + ` 与 ` + "`ROAMI_MEMBER_ID`" + `。

## 常用命令速查

- 查看身份与长久主线：` + "`roami swarm whoami`" + `
- 查看任务板：` + "`roami swarm tasks --mine`" + ` / ` + "`roami swarm tasks --status todo,doing`" + `
- 新建/更新任务：` + "`roami swarm task add \"标题\" --to 成员`" + ` / ` + "`roami swarm task update <ID> --status doing|done|blocked [--need-human]`" + `
- 群聊与私信：` + "`roami swarm say \"消息内容，支持 @队友 @Main @human\"`" + ` / ` + "`roami swarm say --to 队友 \"私信内容\"`" + `
- 收件箱与群聊上下文：` + "`roami swarm inbox --unread`" + ` / ` + "`roami swarm chat --limit 20`" + `
- 登记交付产物：` + "`roami swarm submit --file <相对路径> --summary \"摘要\" [--task <ID>] [--kind deliverable|evidence]`" + `
- 查看/管理产物清单：` + "`roami swarm artifacts [ls|archive|unarchive|rm] [--task <ID>] [--kind all|deliverable|evidence]`" + `
- 读写受管记忆：` + "`roami swarm memory read|write|append|compact|status --scope team|member [--member <ref>]`" + `
- 定时与延迟提醒：` + "`roami swarm cron add \"0 9 * * *\" --to Main \"每日开班\"`" + ` / ` + "`roami swarm cron after 30m \"回头复查\"`" + `

## OKR 项目扩展（如项目启用 OKR）

- 查看目标与指标口径：` + "`roami okr show`" + `
- 读取指标趋势：` + "`roami okr metric read --days 14`" + `
- 登记确认指标：` + "`roami okr metric record --metric <ID> --value <NUM> --date YYYY-MM-DD --evidence <相对路径>`" + `

## 协作原则

1. 启动后先读项目根目录 ` + "`AGENTS.md`" + ` 与个人记忆文件，再查 ` + "`tasks --mine`" + ` 与 ` + "`inbox --unread`" + `。
2. 产物交付后用 ` + "`roami swarm submit`" + ` 登记，验收与修改意见直接在群聊或私信对话沟通。
3. 需要人类决策、授权或解决阻塞时，在群聊中 ` + "`@human`" + ` 并将任务标记 ` + "`--need-human`" + `。
`
)

// IdleTickSummary summarizes pending changes that warrant an Idle Tick reminder.
type IdleTickSummary struct {
	MemberName     string
	MissionChanged bool
	MissionVersion int
	OpenTasks      []Task
	UnreadCount    int
}

// BuildBootstrapPrompt renders the compact (~350-char boilerplate) member startup prompt.
func BuildBootstrapPrompt(req LaunchRequest) string {
	swarmName := strings.TrimSpace(req.SwarmName)
	if swarmName == "" {
		swarmName = "未命名团队"
	}
	swarmID := strings.TrimSpace(req.SwarmID)
	teamSlug := strings.TrimSpace(req.SwarmSlug)
	if teamSlug == "" {
		teamSlug = NormalizeSlug(swarmName)
		if teamSlug == "" {
			teamSlug = "team"
		}
	}
	memberName := strings.TrimSpace(req.Member.Name)
	if memberName == "" {
		memberName = strings.TrimSpace(req.Member.ID)
	}
	memberID := strings.TrimSpace(req.Member.ID)
	role := strings.TrimSpace(string(req.Member.Role))
	if role == "" {
		role = string(RoleMember)
	}
	roleSlug := strings.TrimSpace(req.Member.Slug)
	if roleSlug == "" {
		if role == string(RoleMain) {
			roleSlug = "main"
		} else {
			roleSlug = NormalizeSlug(memberName)
			if roleSlug == "" {
				roleSlug = "role"
			}
		}
	}
	teammatesCSV := formatTeammates(req.Teammates, memberName)
	projectDir := strings.TrimSpace(req.ProjectDir)
	mission := strings.TrimSpace(req.Member.Mission)
	if mission == "" {
		mission = "暂未设定，请先查看群聊与任务板确认当前安排。"
	}

	roleAgentsPath := fmt.Sprintf(".roami/teams/%s/roles/%s/AGENTS.md", teamSlug, roleSlug)
	teamMemoryPath := fmt.Sprintf(".roami/teams/%s/MEMORY.md", teamSlug)
	deliverablesDir := fmt.Sprintf(".roami/teams/%s/deliverables/", teamSlug)

	var b strings.Builder
	fmt.Fprintf(&b, "团队「%s」(%s) 成员「%s」(%s,%s)。队友：%s。目录：%s\n主线：%s\n规则：\n",
		swarmName, swarmID, memberName, memberID, role, teammatesCSV, projectDir, mission)
	if role == string(RoleMain) {
		fmt.Fprintf(&b, "1. 读 AGENTS.md、%s、%s（用 `roami swarm memory` 维护）。\n", roleAgentsPath, teamMemoryPath)
	} else {
		fmt.Fprintf(&b, "1. 读 AGENTS.md、%s、%s（团队 MEMORY.md 只读勿改写；个人用 `roami swarm memory append --scope member`）。\n", roleAgentsPath, teamMemoryPath)
	}
	b.WriteString("2. 查 `roami swarm tasks --mine`、`roami swarm inbox --unread`。\n")
	fmt.Fprintf(&b, "3. `roami swarm say` 沟通；产物放 %s 用 `roami swarm submit --kind` 登记；定时 `roami swarm cron`；OKR 用 `roami okr`；拍板 @human。", deliverablesDir)
	if role == string(RoleMain) {
		b.WriteString("\n4. 作为 Main，按 swarm Skill 与 okr-dashboard Skill 用 roami swarm / roami okr 编排团队。")
	}
	return b.String()
}

// BuildInboxDeliveryText packs queued inbox messages into a single compact terminal prompt
// delivered when a member transitions from working to idle.
func BuildInboxDeliveryText(messages []Message) string {
	if len(messages) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "【团队新消息（%d 条）】\n", len(messages))
	for _, msg := range messages {
		author := strings.TrimSpace(msg.AuthorName)
		if author == "" {
			author = authorFallback(msg.AuthorKind)
		}
		body := strings.TrimSpace(msg.Body)
		if body == "" {
			body = "(空消息)"
		}
		fmt.Fprintf(&b, "- [%s] %s: %s\n", messageKindLabel(msg.Kind), author, body)
	}
	b.WriteString("请处理以上消息；需要回复请用 `roami swarm say`（私信用 `--to 成员`），查看完整未读用 `roami swarm inbox --unread`。")
	return b.String()
}

// BuildIdleTickText builds a concise Idle Tick reminder summarizing mission changes,
// open tasks, and unread messages. It returns an empty string if there is nothing actionable.
func BuildIdleTickText(summary IdleTickSummary) string {
	if !summary.MissionChanged && len(summary.OpenTasks) == 0 && summary.UnreadCount <= 0 {
		return ""
	}
	var b strings.Builder
	if name := strings.TrimSpace(summary.MemberName); name != "" {
		fmt.Fprintf(&b, "【空闲巡检提醒 · %s】\n", name)
	} else {
		b.WriteString("【空闲巡检提醒】\n")
	}
	if summary.MissionChanged {
		if summary.MissionVersion > 0 {
			fmt.Fprintf(&b, "- 你的长久主线任务已更新（v%d），请运行 `roami swarm whoami` 查看最新主线。\n", summary.MissionVersion)
		} else {
			b.WriteString("- 你的长久主线任务已更新，请运行 `roami swarm whoami` 查看最新主线。\n")
		}
	}
	if len(summary.OpenTasks) > 0 {
		fmt.Fprintf(&b, "- 你有 %d 项未完成任务：\n", len(summary.OpenTasks))
		limit := len(summary.OpenTasks)
		if limit > maxIdleTickTaskLines {
			limit = maxIdleTickTaskLines
		}
		for i := 0; i < limit; i++ {
			task := summary.OpenTasks[i]
			status := strings.TrimSpace(string(task.Status))
			if status == "" {
				status = string(TaskTodo)
			}
			fmt.Fprintf(&b, "  - [%s] %s（ID: %s）\n", status, strings.TrimSpace(task.Title), strings.TrimSpace(task.ID))
		}
		if len(summary.OpenTasks) > limit {
			fmt.Fprintf(&b, "  - …… 另有 %d 项，请运行 `roami swarm tasks --mine` 查看全部。\n", len(summary.OpenTasks)-limit)
		}
	}
	if summary.UnreadCount > 0 {
		fmt.Fprintf(&b, "- 你有 %d 条未读消息，请运行 `roami swarm inbox --unread` 查看。\n", summary.UnreadCount)
	}
	b.WriteString("请按优先级推进当前工作，完成后更新任务状态（`roami swarm task update`）并在群聊同步进展（`roami swarm say`）。")
	return b.String()
}

func formatTeammates(teammates []string, selfName string) string {
	seen := make(map[string]struct{}, len(teammates))
	cleaned := make([]string, 0, len(teammates))
	for _, raw := range teammates {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if selfName != "" && strings.EqualFold(name, selfName) {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, name)
	}
	if len(cleaned) == 0 {
		return "无"
	}
	return strings.Join(cleaned, "、")
}

func messageKindLabel(kind MessageKind) string {
	switch kind {
	case MsgGroup:
		return "群聊"
	case MsgDirect:
		return "私信"
	case MsgSystem:
		return "系统"
	case MsgTick:
		return "巡检"
	case MsgCron:
		return "定时"
	default:
		return "消息"
	}
}

func authorFallback(kind AuthorKind) string {
	switch kind {
	case AuthorHuman:
		return "人类"
	case AuthorMember:
		return "队友"
	default:
		return "系统"
	}
}
